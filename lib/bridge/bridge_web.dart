// Code as template. DO NOT EDIT.

import 'dart:async';

import 'dart:js_interop';
import 'dart:js_interop_unsafe';
import 'package:fixnum/fixnum.dart';
import 'package:flutter/foundation.dart';
import 'package:web/web.dart' as web;
import 'package:logging/logging.dart';

import 'package:godash/pb/core.pb.dart';
import 'package:godash/bridge/backpressure.dart';
import 'package:godash/bridge/response_frame.dart';
import 'package:godash/bridge/shared_ring.dart';
import 'package:godash/bridge/shared_ring_web.dart';

/// Prefix the web worker's bootstrap (worker.js) uses to report a fatal worker
/// condition on the global postMessage channel. A release worker builds with
/// TinyGo -panic=trap, whose wasm target cannot recover a panic or a
/// syscall/js exception, so the Go program can stop without answering another
/// RPC. The report turns that silent death into [Bridge.fatal] plus failed
/// in-flight requests, so the frontend can prompt a reload instead of hanging.
const _kWorkerFatalPrefix = '__godash_worker_fatal__ ';

/// Configuration for the web [Bridge].
/// Must be set via [Bridge.configure] before the first [Bridge] access.
class _BridgeConfig {
  final Future<String> Function() appEncryptionKey;
  final String workerUrl;
  final bool useSharedMemory;
  final int sharedMemorySlots;
  final int sharedMemorySlotBytes;

  _BridgeConfig({
    required this.appEncryptionKey,
    required this.workerUrl,
    required this.useSharedMemory,
    required this.sharedMemorySlots,
    required this.sharedMemorySlotBytes,
  });
}

class Bridge extends ChangeNotifier {
  static Bridge? _instance;
  static _BridgeConfig? _config;

  /// Configures the singleton bridge. Call once before using [Bridge].
  ///
  /// [useSharedMemory] opts streaming RPCs into a `SharedArrayBuffer` ring
  /// (P6, PLAN.md). It only takes effect when the page is cross-origin isolated
  /// (`SharedArrayBuffer` available); otherwise the bridge logs a warning and
  /// keeps the transferable envelope. [sharedMemorySlots] and
  /// [sharedMemorySlotBytes] size the per-stream ring; frames that do not fit
  /// fall back to the envelope automatically.
  static void configure({
    required Future<String> Function() appEncryptionKey,
    required String workerUrl,
    bool useSharedMemory = false,
    int sharedMemorySlots = 4,
    int sharedMemorySlotBytes = 16 * 1024,
  }) {
    _config = _BridgeConfig(
      appEncryptionKey: appEncryptionKey,
      workerUrl: workerUrl,
      useSharedMemory: useSharedMemory,
      sharedMemorySlots: sharedMemorySlots,
      sharedMemorySlotBytes: sharedMemorySlotBytes,
    );
  }

  Bridge._() {
    try {
      if (_config == null) {
        throw StateError(
          'Bridge not configured. Call Bridge.configure(...) before using Bridge().',
        );
      }
      final config = _config!;
      _log.info('web bridge instantiate');
      final workerUrl = config.workerUrl;
      _log.info('creating worker: $workerUrl');
      final options = {'type': 'classic'.toJS}.jsify() as web.WorkerOptions;
      final w = web.Worker(workerUrl.toJS, options);
      if (!w.isDefinedAndNotNull) {
        _log.severe('worker is not defined or null');
      }
      w.onmessage = _onGlobalMessage.toJS;
      w.onerror = ((web.Event event) {
        var detail = event.type;
        try {
          final jsEvent = event as JSObject;
          Object? prop(String name) =>
              jsEvent.getProperty<JSAny?>(name.toJS)?.dartify();
          detail = '${prop('message')} @ ${prop('filename')}:'
              '${prop('lineno')}:${prop('colno')}';
        } catch (_) {
          // Not readable; keep the type.
        }
        // A worker load failure hides its reason in the (opaque) error event, so
        // fetch the script ourselves and report the status / failure.
        final url = _config?.workerUrl ?? '';
        web.window.fetch(url.toJS).toDart.then((web.Response resp) {
          _markFatal(
            'worker error: $detail; fetch $url -> ${resp.status} '
            '${resp.headers.get('content-type')}',
          );
        }).catchError((Object error) {
          _markFatal('worker error: $detail; fetch $url failed: $error');
        });
      }).toJS;

      _worker = w;
      _pushController = StreamController<Push>.broadcast();

      _sharedMemorySlots = config.sharedMemorySlots;
      _sharedMemorySlotBytes = config.sharedMemorySlotBytes;
      _sharedMemoryEnabled =
          config.useSharedMemory &&
          sharedMemorySupported &&
          config.sharedMemorySlots > 0 &&
          config.sharedMemorySlotBytes > kSharedRingFrameHeader &&
          config.sharedMemorySlotBytes % 4 == 0;
      if (config.useSharedMemory && !sharedMemorySupported) {
        _log.warning(
          'shared memory requested but SharedArrayBuffer is unavailable '
          '(page is not cross-origin isolated); using the envelope',
        );
      }
    } catch (error, stack) {
      _lastError ??= error;
      _lastErrorStack ??= stack;
      rethrow;
    }
  }
  factory Bridge() {
    _instance ??= Bridge._();
    return _instance!;
  }

  bool get ready => _ready;
  Stream<Push> get push => _pushController.stream;

  /// True once the worker has died unrecoverably: a Go panic/exited main
  /// goroutine, a syscall/js trap, or a worker `error` event. Once fatal, every
  /// RPC fails immediately and in-flight requests are completed with an error,
  /// so callers never wait forever on a dead worker.
  bool get fatal => _fatal;

  /// Human-readable reason for [fatal], when the worker reported one.
  String? get fatalReason => _fatalReason;

  /// The first error caught while booting or handling worker messages, if any.
  /// Diagnostics only: a wasm-only boot failure otherwise surfaces as an opaque
  /// `FlutterErrorDetails` with no message.
  Object? get lastError => _lastError;
  StackTrace? get lastErrorStack => _lastErrorStack;

  final _log = Logger('Bridge Web');
  late final web.Worker _worker;
  late final StreamController<Push> _pushController;

  Int64 _port = Int64(1);
  bool _ready = false;
  bool _fatal = false;
  String? _fatalReason;
  bool _sharedMemoryEnabled = false;
  int _sharedMemorySlots = 0;
  int _sharedMemorySlotBytes = 0;
  bool _initStarted = false;
  Object? _lastError;
  StackTrace? _lastErrorStack;

  /// Completes when the worker becomes ready (or fatal). Waiters polled every
  /// 100 ms before, which delayed the first RPC issued during startup by up to
  /// 100 ms. Fatal also completes it so waiters wake up and observe [_fatal].
  final Completer<void> _readySignal = Completer<void>();

  /// In-flight unary completers, keyed by the request port. All worker
  /// responses arrive on one global channel and are routed by port.
  final Map<int, Completer<Response>> _pendingUnary = {};

  /// Ports whose unary response is complete (awaiting a trailing Done) or
  /// whose stream was cancelled. Frames for these are dropped instead of being
  /// treated as unknown.
  final Set<int> _closedPorts = {};

  /// Live streaming requests, keyed by port, with their optional ring reader.
  final Map<int, _StreamState> _streams = {};

  /// True when streaming RPCs use the shared-memory ring (P6). Requires the
  /// page to be cross-origin isolated and the caller to opt in.
  bool get usesSharedMemory => _sharedMemoryEnabled;

  @override
  void dispose() {
    _pushController.close();
    _worker.terminate();
    super.dispose();
  }

  /// Transitions the bridge to its fatal state: logs the reason, completes
  /// every in-flight unary request and stream with an error, and notifies
  /// listeners so the app can surface a reload prompt. Idempotent: the first
  /// reason wins, so a later generic report does not mask the specific one.
  void _markFatal(String reason) {
    if (_fatal) {
      return;
    }
    _fatal = true;
    _fatalReason = reason;
    _log.shout('worker fatal: $reason');
    if (!_readySignal.isCompleted) {
      // Complete normally: waiters check _fatal after waking. Completing with
      // an error here would be unhandled when nobody is waiting.
      _readySignal.complete();
    }
    final pending = List<Completer<Response>>.of(_pendingUnary.values);
    _pendingUnary.clear();
    _closedPorts.clear();
    for (final comp in pending) {
      if (!comp.isCompleted) {
        comp.completeError(StateError('worker fatal: $reason'));
      }
    }
    final streams = List<_StreamState>.of(_streams.values);
    _streams.clear();
    for (final state in streams) {
      final controller = state.controller;
      if (!controller.isClosed) {
        controller.addError(StateError('worker fatal: $reason'));
        controller.close();
      }
    }
    notifyListeners();
  }

  Int64 _nextPort() {
    // Port 0 is reserved for global messages (startup Done, pushes, parse
    // errors), so the first request gets port 1.
    return _port++;
  }

  /// Copies [bytes] into a fresh JS-owned ArrayBuffer so it can be transferred
  /// (zero-copy ownership transfer) to the Worker via postMessage.
  ///
  /// P4 evaluation (PLAN.md): this defensive copy is **kept**. Transferring a
  /// buffer hands ownership to the Worker, and the Dart GC is unaware of the
  /// transfer, so transferring a Dart-owned buffer can leave it retained. There
  /// is no way to prove the source is already JS-owned (`bytes.toJS` on a
  /// Dart-instantiated list is a cast whose backing ArrayBuffer is managed by
  /// the Dart/Flutter runtime), and the request side is not a measured
  /// bottleneck. The copy is deliberate, not a bug.
  ///
  /// Using [Uint8List.toJS] on a Dart-instantiated list returns a JSUint8Array
  /// whose backing ArrayBuffer is managed by the Dart/Flutter runtime.
  /// Transferring that buffer hands ownership to the Worker but the Dart GC
  /// is unaware of the transfer, which can leave the buffer retained.
  /// By allocating a new [JSArrayBuffer] explicitly and copying the bytes into
  /// it we get a purely JS-owned buffer that the browser can freely reclaim
  /// once the Worker consumes it.
  (JSUint8Array view, JSArrayBuffer ab) _toTransferableBuffer(List<int> bytes) {
    final ab = JSArrayBuffer(bytes.length);
    final view = JSUint8Array(ab);
    // Uint8Array.set(src) bulk-copies src into view in one JS call.
    // bytes.toJS on a Dart-instantiated Uint8List is a cast on JS targets,
    // but the data is copied into the new JS-owned `ab` here, so `ab` is
    // fully independent of Dart's heap and safe to transfer.
    final src = (bytes is Uint8List ? bytes : Uint8List.fromList(bytes)).toJS;
    view.callMethod('set'.toJS, src);
    return (view, ab);
  }

  /// Builds the worker message and its transferable list. The request buffer is
  /// transferred (ownership moves to the Worker); an optional [sharedBuffer] is
  /// referenced, never transferred, so both sides keep their views.
  ///
  /// Responses come back on the worker's single global channel, framed with the
  /// request port, so no MessagePort is sent with the request.
  (JSArray<JSAny?> message, JSArray<JSAny?> transfer) _buildWorkerMessage(
    JSUint8Array view,
    JSArrayBuffer buffer, {
    JSObject? sharedBuffer,
    int slots = 0,
    int slotBytes = 0,
  }) {
    final message = JSArray<JSAny?>()..add(view);
    if (sharedBuffer != null) {
      message
        ..add(sharedBuffer)
        ..add(slots.toJS)
        ..add(slotBytes.toJS);
    }
    final transfer = JSArray<JSAny?>()..add(buffer);
    return (message, transfer);
  }

  void _onGlobalMessage(web.MessageEvent message) {
    try {
      _handleGlobalMessage(message);
    } catch (error, stack) {
      _lastError ??= error;
      _lastErrorStack ??= stack;
      rethrow;
    }
  }

  void _handleGlobalMessage(web.MessageEvent message) {
    // Never log message.data here: a Go->Dart reverse call (for example a
    // NIP-07 Nip44Decrypt payload) can be several KB, and stringifying both it
    // and its transferable buffer on every push flooded the release main thread
    // and starved the UI. Diagnostic only, so it lives at config (shown in
    // debug builds, suppressed at the INFO release level).
    _log.config('_onGlobalMessage');
    if (message.isUndefinedOrNull || message.data.isUndefinedOrNull) {
      _markFatal('unsupported system (see browser logs)');
      return;
    }
    final data = message.data;
    // The worker's JS bootstrap reports a death (panic, trap, unhandled
    // rejection, failed import) as a plain prefixed string on this channel.
    if (data.isA<JSString>()) {
      final text = (data as JSString).toDart;
      if (text.startsWith(_kWorkerFatalPrefix)) {
        _markFatal(text.substring(_kWorkerFatalPrefix.length));
      } else {
        _markFatal('unexpected worker message: $text');
      }
      return;
    }
    // A bare number selects a stream's shared-memory ring to drain.
    if (data.typeofEquals('number')) {
      _drainStream((data as JSNumber).toDartInt);
      return;
    }
    if (!data.isA<JSUint8Array>()) {
      _markFatal('missing message');
      return;
    }
    final view = (data as JSUint8Array).toDart;
    try {
      final (port, response) = decodeResponseFrame(view);
      _handleResponse(port, response);
    } catch (error) {
      // Malformed framing or protobuf: fail loudly so a broken worker does not
      // leave callers waiting.
      _markFatal('bad response frame: $error');
    }
  }

  /// Routes one framed response by request port. Port 0 carries global
  /// messages: the startup Done, pushes, and parse errors.
  void _handleResponse(int port, Response resp) {
    if (port == 0) {
      if (resp.hasPush()) {
        _pushController.sink.add(resp.push);
        return;
      }
      if (resp.hasError()) {
        _markFatal('bridge global error: ${resp.error.message}');
        return;
      }
      if (resp.hasDone()) {
        _startInit();
        return;
      }
      _markFatal('unknown fatal situation');
      return;
    }

    final unary = _pendingUnary.remove(port);
    if (unary != null) {
      if (!unary.isCompleted) {
        if (resp.hasError()) {
          // Match the per-port implementation: an error response fails the
          // unary future instead of being returned as a value.
          unary.completeError(
            'response error (${resp.error.code}): ${resp.error.message}',
          );
        } else {
          unary.complete(resp);
        }
      }
      // A request emits its response(s) and then Done. The Done after a
      // completed unary response has no waiter left, so remember the port and
      // drop it when it arrives. When the first (only) response is Done (Init
      // and Cancel emit nothing else), there is no trailing Done.
      if (!resp.hasDone()) {
        _rememberClosedPort(port);
      }
      return;
    }
    if (_closedPorts.contains(port)) {
      // Late frame for a completed unary or a cancelled stream.
      if (resp.hasDone()) {
        _closedPorts.remove(port);
      }
      return;
    }
    final state = _streams[port];
    if (state != null) {
      _handleStreamResponse(port, state, resp);
      return;
    }
    _log.warning('response for unknown port $port');
  }

  void _rememberClosedPort(int port) {
    _closedPorts.add(port);
    // Bound the set: ports are monotonic, so a long session with many
    // cancelled streams must not retain them forever. 1024 is far more than
    // the number of ports that can still have frames in flight.
    if (_closedPorts.length > 1024) {
      _closedPorts.remove(_closedPorts.first);
    }
  }

  void _handleStreamResponse(int port, _StreamState state, Response resp) {
    if (resp.hasError()) {
      _log.severe(resp.error.message, null, StackTrace.current);
      return;
    }
    if (resp.hasDone()) {
      _streams.remove(port);
      if (!state.controller.isClosed) {
        state.controller.close();
      }
      _log.config('rpc stream: done $port');
      return;
    }
    state.controller.sink.add(resp);
  }

  void _drainStream(int port) {
    final state = _streams[port];
    if (state == null) {
      return;
    }
    final ring = state.ring;
    if (ring == null) {
      return;
    }
    // The ring carries the same framed bytes as the envelope
    // (`[int64 LE port][Response]`, see rpc.CallSink), so the header must be
    // stripped before decoding. The frame is a view over the
    // SharedArrayBuffer, so parse it before the reader releases its slot (see
    // SharedRingReader.drainEach).
    ring.drainEach((frame) {
      try {
        final (_, response) = decodeResponseFrame(frame);
        _handleStreamResponse(port, state, response);
      } catch (error) {
        // Malformed framing or protobuf: fail loudly like the envelope path,
        // so a broken worker does not leave the stream silently open.
        _markFatal('bad response frame: $error');
      }
    });
  }

  void _startInit() {
    if (_initStarted) {
      return;
    }
    _initStarted = true;
    _config!
        .appEncryptionKey()
        .then((key) {
          _log.info('app encryption key: $key');
          final req = Request(init: Init(appEncryptionKey: key));
          rpcUnsafe(req).then((resp) {
            _log.info('bridge global init response');
            if (resp.hasError()) {
              _markFatal('bridge global error: ${resp.error.message}');
              return;
            }
            if (resp.hasDone()) {
              _log.info('worker is ready');
              _ready = true;
              if (!_readySignal.isCompleted) {
                _readySignal.complete();
              }
              notifyListeners();
              return;
            }
            _markFatal('unknown fatal situation');
          }).catchError((Object error, StackTrace stack) {
            _lastError ??= error;
            _lastErrorStack ??= stack;
            _markFatal('init failed: $error');
          });
        })
        .catchError((Object error, StackTrace stack) {
          _lastError ??= error;
          _lastErrorStack ??= stack;
          _markFatal('init failed: $error');
        });
  }

  Future<void> _waitReady() {
    if (_ready) {
      return Future<void>.value();
    }
    if (_fatal) {
      return Future<void>.error(
        StateError('worker fatal: ${_fatalReason ?? 'unknown'}'),
      );
    }
    return _readySignal.future
        .timeout(
          const Duration(seconds: 10),
          onTimeout: () => throw Exception('worker timeout: 10.0s'),
        )
        .then((_) {
          if (_fatal) {
            throw StateError('worker fatal: ${_fatalReason ?? 'unknown'}');
          }
        });
  }

  Future<Response> rpcUnsafe(Request req) {
    if (_fatal) {
      return Future<Response>.error(
        StateError('worker fatal: ${_fatalReason ?? 'unknown'}'),
      );
    }
    final port = _nextPort();
    req.port = port;
    final comp = Completer<Response>();
    _pendingUnary[port.toInt()] = comp;

    final (view, ab) = _toTransferableBuffer(req.writeToBuffer());
    final (m, t) = _buildWorkerMessage(view, ab);
    _log.config('rpc post message');
    try {
      _worker.postMessage(m, t);
    } catch (error, stack) {
      _pendingUnary.remove(port.toInt());
      comp.completeError(error, stack);
    }
    return comp.future;
  }

  Future<Response> rpc(Request req) {
    if (_ready) {
      // Hot path: no extra future/microtask when the worker is already up.
      return rpcUnsafe(req);
    }
    return _waitReady().then((_) => rpcUnsafe(req));
  }

  /// Unary RPC entry point used by [Transport.unary]. The synchronous FFI fast
  /// path does not exist on the web (everything is postMessage-based), so this
  /// is equivalent to [rpc]; the method keeps the Bridge interface shared
  /// between native and web.
  Future<Response> rpcUnary(Request req) => rpc(req);

  /// False on web: generated hot wrappers fall back to the protobuf envelope.
  bool get supportsHotPath => false;

  /// The packed-struct hot path is native-only.
  Uint8List hotRaw(String symbol, Uint8List request, int responseSize) {
    throw UnsupportedError('hot path is native-only ($symbol)');
  }

  /// Sends a ReverseResponse back to Go for a Go->Dart->Go ReverseService call.
  /// [reversePort] must match [Push.reversePort] from the incoming push.
  Future<void> sendReverseResponse(Int64 reversePort, List<int> payload) async {
    if (!_ready) {
      await _waitReady();
    }
    final req = Request(
      reverseResponse: ReverseResponse(
        reversePort: reversePort,
        payload: payload,
      ),
    );
    final resp = await rpcUnsafe(req);
    if (resp.hasError()) {
      _log.severe('sendReverseResponse error: ${resp.error.message}');
    }
  }

  Future<Stream<Response>> rpcStream(
    Request req, {
    BackpressurePolicy? backpressure,
  }) async {
    if (!_ready) {
      await _waitReady();
    }

    final controller = StreamController<Response>();
    final port = _nextPort();
    final key = port.toInt();
    _log.config('rpc stream: $port');
    req.port = port;

    // P6: when opted in and cross-origin isolated, the worker publishes
    // streaming frames into a shared ring and only signals with a bare number.
    SharedRingReader? ring;
    JSObject? sharedBuffer;
    if (_sharedMemoryEnabled) {
      sharedBuffer = createSharedRingBuffer(
        slots: _sharedMemorySlots,
        slotBytes: _sharedMemorySlotBytes,
      );
      ring = createSharedRingReader(
        sharedBuffer,
        slots: _sharedMemorySlots,
        slotBytes: _sharedMemorySlotBytes,
      );
    }
    _streams[key] = _StreamState(controller, ring);

    controller.onListen = () {
      _log.config('rpc stream: on listen to $port');
    };

    controller.onCancel = () async {
      _log.config('rpc stream: on cancel $port');
      _streams.remove(key);
      // Ignore frames that were already in flight when the cancel was sent.
      _rememberClosedPort(key);
      final cancelReq = Request(cancel: Cancel(port: port));
      final resp = await rpcUnsafe(cancelReq);
      if (resp.hasError()) {
        _log.severe('rpc stream error on cancel: ${resp.error.message}');
      }
    };

    final (view, ab) = _toTransferableBuffer(req.writeToBuffer());
    final (m, t) = _buildWorkerMessage(
      view,
      ab,
      sharedBuffer: sharedBuffer,
      slots: _sharedMemorySlots,
      slotBytes: _sharedMemorySlotBytes,
    );
    _log.config('rpc stream: post message to $port');
    _worker.postMessage(m, t);

    final policy = backpressure;
    if (policy == null || policy.strategy == Backpressure.none) {
      return controller.stream;
    }
    if (policy.strategy == Backpressure.block) {
      // The web worker runs the same Go dispatcher, so the credit control
      // request travels over the same envelope.
      unawaited(_sendFlowCredit(port, policy.bufferSize));
    }
    return applyBackpressure(
      controller.stream,
      policy,
      onDemand: policy.strategy == Backpressure.block
          ? (credits) => unawaited(_sendFlowCredit(port, credits))
          : null,
    );
  }

  /// Sends a block-strategy credit grant to the Go worker producer over the
  /// existing envelope (reserved [kFlowCreditPath]).
  Future<void> _sendFlowCredit(Int64 port, int credits) async {
    if (credits <= 0) {
      return;
    }
    final payload = Uint8List(12);
    final view = ByteData.sublistView(payload);
    // dart2js has no setInt64; the wire layout is a little-endian int64 port
    // followed by an int32 credit count, so write the two 32-bit halves.
    final portValue = port.toInt();
    view.setUint32(0, portValue & 0xFFFFFFFF, Endian.little);
    view.setUint32(4, portValue ~/ 0x100000000, Endian.little);
    view.setInt32(8, credits, Endian.little);
    try {
      await rpcUnsafe(
        Request(
          rpcRequest: RpcRequest(path: kFlowCreditPath, payload: payload),
        ),
      );
    } catch (e) {
      _log.warning('flow credit failed: $e');
    }
  }
}

/// Per-stream state kept by the bridge so the single global message handler can
/// route responses and drain the optional shared-memory ring.
class _StreamState {
  _StreamState(this.controller, this.ring);

  final StreamController<Response> controller;
  final SharedRingReader? ring;
}
