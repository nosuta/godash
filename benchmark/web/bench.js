// Web latency benchmark page script.
//
// Drives the godash web worker exactly like lib/bridge/bridge_web.dart:
// - the worker posts a global Done once it is up,
// - each call posts [view] (plus an optional ring descriptor) and transfers
//   only the request ArrayBuffer,
// - responses arrive on the worker's single global channel; each Response
//   carries its request port in the request_port field (12), and a bare number
//   is a shared-ring signal for that port, ending with a Done response.
//
// `mode` selects the measured path:
// - unary  (default): one request/one response per iteration (envelope),
// - stream          : one streaming request emitting `count` frames (envelope),
// - sab             : one streaming request emitting `count` frames over a
//                     SharedArrayBuffer ring (PLAN.md P6). Requires the page to
//                     be cross-origin isolated; the driver sets COOP/COEP.
//
// Results are exposed as window.__benchResults (JSON) and rendered into
// #results; the chromedp driver (benchmark/web/driver) reads them.
const params = new URLSearchParams(location.search);
const N = Number(params.get('n') ?? 2000);
const WARMUP = Number(params.get('warmup') ?? 200);
const PAYLOAD_SIZE = Number(params.get('payload') ?? 64);
const MODE = params.get('mode') ?? 'unary';
const COUNT = Number(params.get('count') ?? 4);
// Ring slots for --mode sab. Default: one slot per frame (no slot reuse).
// Pass --slots <n> with a larger --count to exercise slot reuse on long
// streams.
const SLOTS = Number(params.get('slots') ?? (COUNT + 1));
const ECHO_PATH = '/bench.EchoService/Echo';
const STREAM_PATH = '/bench.EchoService/Stream';

function makePayload(size) {
  const b = new Uint8Array(size);
  for (let i = 0; i < size; i++) {
    b[i] = i & 0x7F;
  }
  return b;
}

// Envelope request marshaling: this harness hand-encodes the two fields of
// RpcRequest (path=1 string, payload=2 bytes) and Request (rpc_request=10
// message, port=5 varint) to stay dependency-free. Field order follows the
// proto definitions in proto/core.proto.
function encodeVarint(value) {
  const out = [];
  let v = value;
  while (v > 0x7F) {
    out.push((v & 0x7F) | 0x80);
    v = Math.floor(v / 128);
  }
  out.push(v & 0x7F);
  return out;
}

function encodeString(fieldNumber, s) {
  const bytes = Array.from(new TextEncoder().encode(s));
  return [...encodeVarint((fieldNumber << 3) | 2), ...encodeVarint(bytes.length), ...bytes];
}

function encodeBytes(fieldNumber, bytes) {
  return [...encodeVarint((fieldNumber << 3) | 2), ...encodeVarint(bytes.length), ...bytes];
}

function encodeRpcRequest(port, path, payload) {
  const rpcRequest = [...encodeString(1, path), ...encodeBytes(2, payload)];
  return new Uint8Array([
    ...encodeVarint((10 << 3) | 2), ...encodeVarint(rpcRequest.length), ...rpcRequest,
    ...encodeVarint((5 << 3) | 0), ...encodeVarint(port),
  ]);
}

function encodeEchoRequest(port, payload) {
  return encodeRpcRequest(port, ECHO_PATH, payload);
}

// The worker posts every response on its single global channel: a binary
// message is an encoded Response with the call's port in request_port (field
// 12, a varint), and a bare number is a shared-ring signal carrying the port.
// Route both to the handler registered for that port.
const pending = new Map();

// responsePort finds request_port in an encoded Response. It mirrors the
// minimal protobuf decoding used elsewhere in this dependency-free harness
// (field 12, wire type 0). It returns 0 when the field is absent.
function responsePort(bytes) {
  let i = 0;
  while (i < bytes.length) {
    let tag = 0;
    let shift = 0;
    let b;
    do {
      b = bytes[i++];
      tag += (b & 0x7f) * Math.pow(2, shift);
      shift += 7;
    } while (b & 0x80);
    const field = Math.floor(tag / 8);
    const wire = tag & 7;
    if (wire === 0) {
      let value = 0;
      shift = 0;
      do {
        b = bytes[i++];
        value += (b & 0x7f) * Math.pow(2, shift);
        shift += 7;
      } while (b & 0x80);
      if (field === 12) return value;
    } else if (wire === 1) {
      i += 8;
    } else if (wire === 2) {
      let length = 0;
      shift = 0;
      do {
        b = bytes[i++];
        length += (b & 0x7f) * Math.pow(2, shift);
        shift += 7;
      } while (b & 0x80);
      i += length;
    } else if (wire === 5) {
      i += 4;
    } else {
      return 0;
    }
  }
  return 0;
}

function installRouter(worker) {
  worker.onmessage = (event) => {
    const data = event.data;
    let port;
    if (typeof data === 'number') {
      port = data;
    } else if (data instanceof Uint8Array) {
      if (data.byteLength === 0) return;
      port = responsePort(data);
    } else {
      return;
    }
    const handler = pending.get(port);
    if (handler) handler(data);
  };
}

// rpcOnce sends one unary request and resolves on its first response. The
// request's trailing Done arrives after the handler is removed and is ignored.
function rpcOnce(worker, port, requestBytes) {
  return new Promise((resolve, reject) => {
    pending.set(port, (data) => {
      if (typeof data === 'number') return;
      pending.delete(port);
      if (!data) {
        reject(new Error('rpc response data is null'));
        return;
      }
      resolve(data);
    });
    const ab = new ArrayBuffer(requestBytes.length);
    const view = new Uint8Array(ab);
    view.set(requestBytes);
    worker.postMessage([view], [ab]);
  });
}

// streamOnce sends one streaming request and resolves when `count` frames have
// arrived. Frames are binary envelopes (or a shared-ring signal, if the caller
// configured a ring).
function streamOnce(worker, port, requestBytes, count) {
  return new Promise((resolve, reject) => {
    let frames = 0;
    pending.set(port, (data) => {
      if (typeof data === 'number') return;
      if (!data) {
        reject(new Error('stream response data is null'));
        return;
      }
      if (++frames >= count) {
        pending.delete(port);
        resolve(frames);
      }
    });
    const ab = new ArrayBuffer(requestBytes.length);
    const view = new Uint8Array(ab);
    view.set(requestBytes);
    worker.postMessage([view], [ab]);
  });
}

// streamOnceSab mirrors the opt-in shared-memory path of bridge_web.dart: the
// worker writes each frame into a shared ring and signals with a bare number,
// falling back to an envelope when a frame does not fit. We resolve once
// `count` frames arrived.
let sabRingFrames = 0;
let sabFallbackFrames = 0;

function streamOnceSab(worker, port, requestBytes, count, slots, slotBytes) {
  const sab = new SharedArrayBuffer(16 + slots * slotBytes);
  const ctrl = new Int32Array(sab, 0, 1);
  const words = new Int32Array(sab);
  const bytes = new Uint8Array(sab);
  let read = 0;
  return new Promise((resolve, reject) => {
    let frames = 0;
    const done = () => {
      pending.delete(port);
      resolve(frames);
    };
    const drain = () => {
      const pendingFrames = Atomics.load(ctrl, 0);
      for (let i = 0; i < pendingFrames; i++) {
        const base = 16 + read * slotBytes;
        const length = words[base / 4];
        if (length > 0 && base + 4 + length <= bytes.length) {
          frames++;
          sabRingFrames++;
        }
        read = (read + 1) % slots;
        Atomics.sub(ctrl, 0, 1);
      }
      if (frames >= count) {
        done();
      }
    };
    pending.set(port, (data) => {
      if (typeof data === 'number') {
        drain();
        return;
      }
      if (!data) {
        reject(new Error('stream response data is null'));
        return;
      }
      frames++;
      sabFallbackFrames++;
      if (frames >= count) {
        done();
      }
    });
    const ab = new ArrayBuffer(requestBytes.length);
    const view = new Uint8Array(ab);
    view.set(requestBytes);
    worker.postMessage([view, sab, slots, slotBytes], [ab]);
  });
}

function percentile(sorted, p) {
  const idx = Math.round(p * (sorted.length - 1));
  return sorted[Math.min(Math.max(idx, 0), sorted.length - 1)];
}

async function main() {
  if (MODE === 'sab' && typeof SharedArrayBuffer === 'undefined') {
    throw new Error('SharedArrayBuffer unavailable; serve with COOP/COEP headers');
  }
  const payload = makePayload(PAYLOAD_SIZE);
  const streamPayload = new Uint8Array([COUNT]);
  let nextPort = 1;
  const worker = new Worker('worker.js');
  await new Promise((resolve, reject) => {
    worker.onerror = (e) => reject(new Error('worker error: ' + e.message));
    const timer = setTimeout(() => reject(new Error('worker startup timeout')), 30000);
    worker.onmessage = (e) => {
      clearTimeout(timer);
      resolve(e.data);
    };
  });
  installRouter(worker);

  const runOnce = () => {
    const port = nextPort++;
    switch (MODE) {
      case 'stream':
        return streamOnce(worker, port, encodeRpcRequest(port, STREAM_PATH, streamPayload), COUNT);
      case 'sab':
        return streamOnceSab(worker, port, encodeRpcRequest(port, STREAM_PATH, streamPayload), COUNT, SLOTS, 64);
      default:
        return rpcOnce(worker, port, encodeEchoRequest(port, payload));
    }
  };

  // Warmup.
  for (let i = 0; i < WARMUP; i++) {
    await runOnce();
  }

  const times = [];
  for (let i = 0; i < N; i++) {
    const t0 = performance.now();
    await runOnce();
    const t1 = performance.now();
    times.push(t1 - t0);
  }

  times.sort((a, b) => a - b);
  const mean = times.reduce((a, b) => a + b, 0) / times.length;
  const stats = {
    transport: 'web',
    mode: MODE,
    frames: MODE === 'unary' ? 1 : COUNT,
    iterations: N,
    warmup: WARMUP,
    payload_bytes: PAYLOAD_SIZE,
    unit: 'ms',
    min: times[0],
    p50: percentile(times, 0.50),
    p90: percentile(times, 0.90),
    p99: percentile(times, 0.99),
    max: times[times.length - 1],
    mean: mean,
  };
  if (MODE === 'sab') {
    stats.sab_ring_frames = sabRingFrames;
    stats.sab_fallback_frames = sabFallbackFrames;
  }
  window.__benchResults = stats;
  document.getElementById('results').textContent = JSON.stringify(stats, null, 2);
  document.getElementById('doneButton').style.display = 'block';
}

main().catch((e) => {
  document.getElementById('results').textContent = 'ERROR: ' + (e && e.message ? e.message : e);
  window.__benchResults = { error: String(e && e.message ? e.message : e) };
  document.getElementById('doneButton').style.display = 'block';
});
