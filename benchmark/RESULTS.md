# Benchmark results — bridge latency baseline

Latency of one unary echo round trip (`RpcRequest(path, payload)` →
`RpcResponse(same payload)`) through the envelope bridge, measured **before**
any zero-copy / sync-path optimization work (PLAN.md P1+). The echo semantics
mirror the template `EchoServer.Echo` at the envelope level
(`benchmark/bench/bench.go`).

Baseline recorded: 2026-08-28, commit at P0 completion.
Machine: macOS (darwin/arm64, Apple Silicon), Go 1.27, Dart 3.14 dev / Flutter 3.48 master.
Payload: 64 bytes. Native driver uses a fresh `ReceivePort` per call and the
same allocation/free pattern as `lib/bridge/bridge_native.dart`.

> **Note (2.4.3):** the synchronous unary fast path (`CallSync` / `Bridge.rpcSync`
> / `--sync`) was **removed** — it ran handlers on the platform (UI) thread and
> froze the UI on slow handlers. Rows and reproduce commands below that mention
> `sync`/`CallSync` are historical. Unary now always uses the async envelope; the
> packed hot path (`--hot`) is unchanged.

## Native (FFI, c-shared libbench → Go)

Unit: microseconds per round trip (n=5000 after 200 warmup).

| metric | value |
|---|---|
| min | 21 µs |
| p50 | 39 µs |
| p90 | 64 µs |
| p99 | 129 µs |
| max | 1070 µs |
| mean | 45.9 µs |

## Web (Go wasm worker, Chrome, postMessage envelope)

Unit: milliseconds per round trip (n=2000 after 200 warmup). Standard Go
wasm, which the release worker also uses, so these are representative absolute
numbers.

| metric | value |
|---|---|
| min | 0.00 ms |
| p50 | 0.10 ms |
| p90 | 0.20 ms |
| p99 | 0.50 ms |
| max | 14.3 ms |
| mean | 0.124 ms |

## How to reproduce

Native:

```sh
go build -buildmode=c-shared -o benchmark/native/libbench.dylib ./benchmark/native
dart run benchmark/native/bench.dart --n 5000
# flags: --n, --warmup, --payload (bytes), --lib (path to libbench)
```

Web:

```sh
GOOS=js GOARCH=wasm go build -o benchmark/web/worker.wasm ./benchmark/web/worker
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" benchmark/web/
go run ./benchmark/web/driver --dir benchmark/web --n 2000
# flags: --n, --warmup, --payload (bytes), --mode unary|stream|sab,
#        --count (frames per stream), --dir (page assets dir), --timeout
```

The web page (`benchmark/web/index.html` + `bench.js` + `worker.js`) drives
the real worker protocol: global Done handshake, Init exchange, then requests on
the worker's single global channel (responses are framed with the request port),
timing each round trip with `performance.now()`. The driver serves every response
with COOP/COEP so the page is cross-origin isolated and `SharedArrayBuffer` is
available for `--mode sab`.

## P1 — Response zero-copy + allocator contract

Re-measured after P1 (2026-08-29): response parsing now reads the C-heap
`asTypedList` view directly (defensive `Uint8List.fromList` removed, B4) and
response containers are freed through the Go-exported `FreeBytesContainer`
symbol instead of Dart's `malloc.free` (B7 contract fixed). Same machine and
harness as the baseline; A/B against the pre-P1 code stashed and re-run in the
same session to cancel machine-load drift (baseline table above was recorded
on a quieter machine and is not directly comparable).

| payload | pre-P1 (same session) | P1 | delta |
|---|---|---|---|
| 64 B | p50 46.0 µs, mean 52.8 µs | p50 47.0 µs, mean 54.3 µs | ~noise |
| 64 KiB | p50 86.0 µs, mean 101.7 µs | p50 84.0 µs, mean 114.7 µs | p50 −2 µs, tail noisy |

Notes:

- The round trip is dominated by the fixed goroutine + `ReceivePort` overhead
  (B5, ~40–50 µs here), so removing one 64-byte memcpy barely moves the needle
  on small payloads; the copy saving grows with payload size (p50 improved at
  64 KiB). Tail percentiles on this loaded machine are noisy (max 2–3 ms
  outliers in both runs).
- P1 intentionally trades one cgo hop per response (the `FreeBytesContainer`
  export, ~1 µs) for the removed memcpy — the win is the allocator-contract
  correctness plus the zero-copy parse; bigger latency wins land in P2 (sync
  unary path).

## P2 — Sync FFI unary path

> **Removed.** The sync unary path was dropped: running handlers on the platform
> thread froze the UI for slow handlers. These numbers are kept as history; the
> `--sync` mode and `CallSync` no longer exist.

Re-measured after P2 (2026-08-29): unary RPCs now use the `CallSync` export
(`Response* CallSync(BytesContainer*)`, no goroutine, no `ReceivePort`, no port
round trip) via `Bridge.rpcSync` / `Bridge.rpcUnary` / `Transport.unary`. The
benchmark gained a `--sync` mode (`benchmark/native/bench.dart`). Same machine
and session as the P1 run.

| payload | async p50 / mean | sync p50 / mean | speedup |
|---|---|---|---|
| 64 B | 40.0 / 46.5 µs | 14.0 / 16.9 µs | 2.9× p50 |
| 64 KiB | 77.0 / 100.0 µs | 36.0 / 50.9 µs | 2.1× p50 |

Sync 64 B (5000 iters): min 6 µs, p50 14 µs, p90 23 µs, p99 ~80 µs, mean
~17 µs.

Notes:

- The sub-10 µs p50 target is not met (p50 14 µs, min 6 µs). The remaining
  cost is the protobuf serialize/parse pair, two malloc/free pairs and two cgo
  transitions (`CallSync` in, `FreeBytesContainer` out). P3 (packed structs,
  bypassing protobuf) is what would push p50 under 10 µs.
- Streaming, Reverse-RPC and cancel stay on the async envelope path; only
  unary calls take the sync fast path.

Reproduce: n/a — the `--sync` mode was removed with P2; unary now uses the
default async mode above.

## P3 — Typed hot-path C exports (packed struct)

Measured after P3 (2026-08-29): a method marked `option (godash.hot) = true;`
with fixed-layout scalar messages bypasses protobuf, the envelope, the
goroutine/port machinery and `FreeBytesContainer` entirely. The Dart wrapper
packs the fields into a `calloc`'d buffer, calls the `//export <Service>_<Method>`
symbol through `DynamicLibrary.lookupFunction`, and unpacks the response.

Benchmark: `--hot` mode (`BenchHotAdd`, packed int64 in/out, 20000 iters).

| mode | min | p50 | p90 | p99 | mean |
|---|---|---|---|---|---|
| hot (packed int64) | 0 µs | 0 µs | 1 µs | 1 µs | ~0.5 µs |
| sync (envelope, 64 B) | 10 µs | 18 µs | 25 µs | 95 µs | ~22 µs |
| async (envelope, 64 B) | 27 µs | 48 µs | 74 µs | 200 µs | ~57 µs |

Notes:

- The <2 µs acceptance target is met with a wide margin (mean ~0.5 µs, p99 1 µs).
  The measurement includes the Dart `ByteData` pack/unpack, two `malloc`/`calloc`
  calls, the cached symbol lookup and the FFI round trip.
- `p50 0 µs` means below `Stopwatch`'s reported microsecond resolution for many
  iterations; the mean is the reliable figure here.
- Hot methods are native-only by construction: web uses the identical generated
  API but `Transport.supportsHotPath == false`, so it serializes to the protobuf
  envelope. Ineligible (`hot`-marked but string/nested/repeated) methods also stay
  on the envelope.

Reproduce: `dart run benchmark/native/bench.dart --n 20000 --hot`.

## P4 — Request ownership transfer

Re-measured after P4 (2026-08-29): the `RPC` and `CallSync` exports no longer
copy the request through `C.GoBytes`; they parse zero-copy from the Dart-owned
buffer with `unsafe.Slice` (`UnmarshalVT` copies the fields into Go memory).
Dart still frees the request container right after the export returns, so
cancel/timeout cannot leak it.

| payload | path | before P4 (p50/mean) | after P4 (p50/mean) |
|---|---|---|---|
| 64 B | async | 40 / ~47 µs | 40 / ~47 µs |
| 64 B | sync | 14 / ~17 µs | 14 / ~17 µs |
| 64 KiB | async | 77 / ~100 µs | 76 / ~95 µs |
| 64 KiB | sync | 36 / ~51 µs | 34 / ~47 µs |
| hot (int64) | hot | 0–1 / ~0.5 µs | 0–1 / ~0.47 µs |

Notes:

- The removed copy is one `memcpy` of the request payload. It is invisible at
  64 B (the round trip is dominated by the transport) and visible as a few µs at
  64 KiB, where the copy is 64 KiB.
- The main deliverable is correctness: zero copies between serialize and
  unmarshal on native, and no request-buffer lifetime bookkeeping (Dart frees
  unconditionally right after the synchronous export).
- Web keeps the defensive re-copy into a JS-owned `ArrayBuffer` (B6): a
  transferred buffer must already be JS-owned. Evaluated and documented in
  `lib/bridge/bridge_web.dart`.

Reproduce: `dart run benchmark/native/bench.dart --n 5000 [--hot]`.

## P6 — SharedArrayBuffer on web (opt-in)

Measured after P6 (2026-09-12): with the page cross-origin isolated and
`Bridge.configure(useSharedMemory: true)` (or `--mode sab` in the harness), a
streaming call publishes its frames into a per-stream `SharedArrayBuffer` ring
and the worker only signals with a bare numeric postMessage. Frames too large
for a slot, or frames written while the ring is full, fall back to the
transferable envelope on the same port, so ordering is preserved without any
wire-format change. The Go worker's write path is covered by
`web/web_sab_test.go`.

Machine: macOS (darwin/arm64, Apple Silicon), Go 1.27, Chrome headless;
Go wasm worker. 4 frames per stream, 64 B payload, n=1000 after
100 warmup. Same session A/B.

| path | min | p50 | p90 | p99 | mean |
|---|---|---|---|---|---|
| streaming envelope (`--mode stream`) | 0.10 ms | 0.17 ms | 0.215 ms | 0.37 ms | 0.174 ms |
| streaming shared ring (`--mode sab`) | 0.09 ms | 0.14 ms | 0.18 ms | 0.36 ms | 0.150 ms |

Notes:

- ~18% lower p50 / ~14% lower mean per 4-frame stream. No frame fell back to
  the envelope (`sab_fallback_frames: 0`), so the measured path is the ring.
- The remaining cost is the unavoidable Go↔JS copy (`syscall/js.CopyBytesToJS`
  cannot alias Go memory) plus the per-frame protobuf marshal on the Go side.
  SAB removes the per-frame JS `ArrayBuffer` allocation and the transfer
  bookkeeping; on Dart/Flutter the consumer still copies each frame out of the
  shared view before parsing.
- Opt-in by design: without `crossOriginIsolated` (COOP/COEP) the bridge logs a
  warning and keeps the envelope, and a `hot`-free unary call never allocates a
  ring. A per-stream SAB is `control (16 B) + slots * slotBytes`.

Reproduce:

```sh
go run ./benchmark/web/driver --dir benchmark/web --n 1000 --mode stream --count 4
go run ./benchmark/web/driver --dir benchmark/web --n 1000 --mode sab --count 4
```

Historical: earlier release workers were built with TinyGo
(`GOOS=js GOARCH=wasm tinygo build -no-debug -panic=trap -opt=2`), and the ring
worked there too: zero fallbacks and ~12% faster 4-frame streams than the
envelope in the same session (p50 3.24 ms stream → 2.83 ms sab). Absolute TinyGo
numbers are not comparable to the Go-wasm table above; only the relative delta
is meaningful. TinyGo support was removed, so this result is not reproducible
from the current tree.

## P7 — Web worker response hot path (follow-up)

Re-measured after the P7 changes (2026-12-11): the web worker now marshals each
response into one reused buffer and hands it to the sink through
`rpc.CallSink` (no per-frame `[]byte` allocation, one fewer channel/goroutine),
the handler-to-relay channel is buffered by 8, and `SharedRingReader` parses
frames before releasing their slot. Same machine/session A/B against the pre-P7
worker (commit `10defa4`), standard Go wasm, headless Chrome, n=800 after 80
warmup, 64 B payload, 4 frames per stream. Three alternating pairs; medians:

| mode | pre-P7 p50 / mean | P7 p50 / mean | delta (p50 / mean) |
|---|---|---|---|
| unary (envelope) | 125 / 142.5 µs | 120 / 140.9 µs | ~flat |
| stream (envelope) | 185 / 202.1 µs | 165 / 176.6 µs | −10.8% / −12.6% |
| stream (SAB) | 150 / 175.0 µs | 120 / 143.8 µs | −20.0% / −17.8% |

Notes:

- The stream wins come from removing the per-frame marshal allocation and the
  relay hop. The isolated Go-wasm measurement is much larger for big frames:
  `Response.MarshalVT` took ~2.5 µs for 64 B and ~30 µs for 4 KiB under GC,
  while `MarshalToVT` into a reused buffer took ~0.13 µs and ~0.2 µs
  respectively (with GC off, `MarshalVT` is ~0.2 µs / ~1.5 µs, i.e. the
  allocation churn itself caused the difference). A 4 KiB × 8 frame stream
  measured mean ~242 µs before buffer reuse and ~155 µs after in the
  investigation harness.
- Unary is dominated by the worker round trip and per-call `MessageChannel`;
  buffer reuse does not move it. The global response channel below removes the
  per-call channel.
- `Backpressure.block` (removed after P7) previously sent one full unary credit
  RPC per drained item (a new `MessageChannel` on web). The P7 change coalesced
  them into one grant per event-loop turn; the whole strategy and its credit
  path were later deleted as unused.
- The SAB reader fix is a correctness change, not a speed change: `readBytes`
  returns a view over shared memory on both web compilers, so the old `drain()`
  could let the producer overwrite a frame between `consume()` and the parse.
  `drainEach` parses before releasing the slot. The test-only `drain()` was
  later removed.
- Rejected micro-optimization: caching `Atomics.load/add` and lazily caching a
  `Uint8Array` per ring slot reduced an isolated ring write from ~4.5 µs to
  ~2.0 µs, but a 200-frame SAB stream did **not** improve end-to-end (~1.16 ms
  pre vs ~1.25 ms post, 3 pairs): faster writes filled the ring sooner and
  increased the slower envelope fallbacks. It was reverted.
- Startup: `build_scripts.go` used to split the worker wasm and remove the
  unsplit file even when the build fit in one part, so the page fetched a part
  and copied it into a new buffer before `WebAssembly.instantiate`. A
  single-part build now keeps `web/worker.wasm` and `worker.js` stream-compiles
  it with `instantiateStreaming`; multi-part builds are unchanged.

Reproduce the long-stream slot-reuse case with the new harness flag:

```sh
go run ./benchmark/web/driver --dir benchmark/web --n 300 --mode sab --count 200 --slots 64
```

### P7b — Global response channel

Re-measured after routing every worker response over the worker's single global
channel: a request no longer transfers a `MessageChannel`, every response
carries the request port, and a bare number is a shared-ring signal carrying
the port. Same harness and same-session A/B against the P7 worker
(commit `bf8abad`, per-port protocol), standard Go wasm, headless Chrome, n=800
after 80 warmup, 64 B payload, 4 frames per stream. Three alternating pairs;
medians:

| mode | per-port p50 / mean | global p50 / mean | delta (p50 / mean) |
|---|---|---|---|
| unary (envelope) | 120 / 135.0 µs | 110 / 127.0 µs | −8.3% / −5.9% |
| stream (envelope) | 165 / 175.5 µs | 155 / 166.1 µs | −6.1% / −5.4% |
| stream (SAB) | 120 / 145.9 µs | 115 / 129.6 µs | −4.2% / −11.2% |

Notes:

- The unary win is the removed per-call `MessageChannel` creation + port
  transfer + teardown (a JS-only echo measured ~10 µs). Streams save one
  channel per stream.
- Port 0 is global (startup Done, pushes, parse errors); request ports start
  at 1. A completed unary's trailing Done is dropped by port.
- Follow-up: the original `[int64 LE port][Response]` header was replaced by
  the `Response.request_port` protobuf field. The port is now part of the
  shared ring/envelope payload itself, so `rpc.ResponseHeaderBytes`,
  `web/frame.go`'s framing and `response_frame.dart` are gone; the
  measurements above are unchanged for the port-routing benefit.
- The request/response protocol is internal to a bridge+worker release; the
  worker URL is versioned, so a new bridge loads the matching worker.
- Cross-checked on the then-current TinyGo release worker (`-panic=trap -opt=2
  -gc=precise`): unary p50 0.135 ms, SAB 4-frame stream p50 0.16 ms, zero ring
  fallbacks. TinyGo support was later removed; the standard-Go numbers above
  are current.

## Notes

- The measured path includes protobuf `Request.writeToBuffer()` /
  `Response.fromBuffer()` on the Dart side and `MarshalVT`/`UnmarshalVT` on
  the Go side, the zero-copy request view (`unsafe.Slice`, P4), the goroutine
  spawn and the `ReceivePort` round trip — i.e. everything P1 (response
  zero-copy) and P2 (sync FFI unary path) target.
- Native per-call cost breakdown of interest for later phases: the fixed
  goroutine + port overhead (~10 µs, B5) plus serialize/memcpy (B1–B4).
  Re-run this harness after each phase and append a row here.
