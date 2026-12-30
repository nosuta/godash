## 2.9.12

* The scaffold template no longer declares a redundant direct `ffi`
  dependency: scaffolded apps never import `package:ffi`, and the godash
  package already declares it for its own bridge code.
* CI now detects a Dart API major-version bump in new stable SDKs:
  `dart_api/check_sdk_major.sh` compares `DART_API_DL_MAJOR_VERSION`
  between the vendored headers and the installed SDK (minor drift stays
  tolerated), the Dart job runs it against the latest stable Flutter, and
  the test workflow also runs weekly so bumps surface without a push.

## 2.9.11

* The CLI can select the Go toolchain every godash script runs with `--go`
  (or the `GODASH_GO` environment variable); `doctor` checks the same
  binary. `GODASH_GOWASM=stackswitch` opts the web worker builds into
  `GOWASM` (Go 1.28+, off by default).
* Web builds now download the SQLite Wasm 3.55.0 bundle (was 3.53.3), so
  the current SQLite runtime is served next to the worker; the OPFS quota
  workaround patch applied to the async proxy is unchanged.
* Updated Go dependencies.

## 2.9.10

* Remove the unused lossless `Backpressure.block` strategy, the reserved
  `/godash.flow/Credit` RPC path and `rpc.FlowGate`. It had no consumer, and
  every RPC (including unary calls) allocated a gate and a context value for
  it. The strategies are now `dropLatest`, `bufferDrop` and `batch` (plus
  `none`); the benchmark's gated stream is a plain stream.
* Web worker responses carry their request port in `Response.request_port`
  instead of an 8-byte `[int64 LE port]` prefix. This removes the duplicated
  framing constants, the dart2js 64-bit `ByteData` workaround and the
  hand-written `peekPort` protobuf scan; a request the worker cannot decode is
  reported on port 0 (global) again. `proto/core.proto` gains a field, which is
  backward compatible.
* `rpc.SetRequestObserver` is active only in `debug` builds (`godash web run`).
  Release builds keep a no-op so callers compile, and the web worker no longer
  runs a heap sampler in production.
* `SharedRingReader.drain()` (test-only) is removed; use `drainEach`, which
  parses each frame before releasing its slot.
* The web bridge no longer logs the app encryption key at INFO.
* `gen_go_build_version` only reads a top-level pubspec `version:`; an indented
  nested value can no longer be mistaken for it.
* The shared-memory ring layout has a language-neutral fixture
  (`web/shared_ring_layout.json`) checked by both the Go and Dart tests.
* RPC dispatch no longer builds the debug `remained ports` list unless debug
  logging is enabled.

## 2.9.9

* Web memory: `rpc.SetRequestObserver` lets a frontend label dispatch by RPC
  path, so a worker heap high-water mark can be attributed to the operation
  that caused it.
* `fetch.FetchLimit` preallocates from `Content-Length` instead of growing with
  `io.ReadAll`, and the new `fetch.FetchStream` forwards body chunks to a
  callback so a large download can be written to a sink (such as a Web Blob)
  with a fixed-size buffer.
* Web SQLite uses go-wasmsqlite v0.5.2, whose rows stream one at a time instead
  of materializing the whole result set, halving a query's peak memory.

## 2.9.8

* Fix: deployments showed `latest` instead of the app version.
  `cmd/gen_go_build_version` derived `AppVersion` only from
  `git describe --tags`, which fails in a checkout without tags (CI and
  Cloudflare Pages clone shallow), so the app displayed the `latest` fallback.
  The generator now falls back to the `version:` in the project's
  `pubspec.yaml` (without the `+build` suffix), which every checkout carries;
  `latest` is reserved for a build with neither tags nor a pubspec version.

## 2.9.7

* Web builds no longer support TinyGo. Standard Go has been the release worker
  compiler since 2.9.0 and works, so the TinyGo path is removed: the
  `GODASH_WEB_TINYGO=1` switch and its build scripts, the `tinygo` requirement
  in `godash doctor`, and the TinyGo-only `fetch` implementation
  (`fetch_tinygo.go`, selected by the `tinygo` build tag). `fetch` now always
  uses `net/http`, whose js/wasm transport the release worker already used.
* CI drops the TinyGo job and builds the release web worker with the standard
  Go toolchain instead.

## 2.9.6

* Fix: the SharedArrayBuffer ring delivered its frames undecoded. Since the
  global response channel, a ring slot holds the same `[int64 LE port][Response]`
  frame the envelope carries, but the bridge still parsed the slot as a bare
  `Response`, so the 8-byte header decoded as an invalid protobuf tag and every
  streamed frame was dropped (streams stalled and reloads followed). The ring
  path now strips the header with `decodeResponseFrame`, like the envelope path.

* Fix: a request the worker cannot decode no longer fails every in-flight
  call. Since the global response channel, such a request reported on port 0,
  which the bridge treats as worker death. The worker now recovers the request
  port from the raw bytes (`peekPort`), answers that port with the error plus a
  Done (so a stream also closes), and keeps the port 0 report for a frame it
  cannot attribute at all.

## 2.9.5

* `godash web run --wasm` no longer adds godash's COOP/COEP `--web-header`
  flags: Flutter's dart2wasm dev server already sets them, and the duplicated
  value (`credentialless, require-corp`) made the browser reject the Go worker
  script with `net::ERR_BLOCKED_BY_RESPONSE`
  (`coep-frame-resource-needs-coep-header`). DDC runs still get godash's
  headers. The `--wasm` detection strips the shell quotes `forwardArgs` adds.
* The web bridge decodes the framed response port with two 32-bit reads instead
  of `ByteData.getInt64`, which dart2js (the DDC `godash web run` server) does
  not support ("Int64 accessor not supported by dart2js"). Flow-credit grants
  likewise write the port as two little-endian 32-bit halves. dart2wasm
  release builds were unaffected.
* `worker.js` now lazy-loads `sqlite3.js` on the first database open instead of
  importing it at worker startup. Apps that never open a database skip parsing
  the ~420 KB script (and the `sqlite3.wasm` fetch); a load failure is returned
  as a normal Go error instead of killing the worker.
* The web bridge now routes every worker response over the worker's single
  global channel instead of creating a `MessageChannel` per request. A binary
  frame is `[int64 little-endian port][Response]`; a bare number is a
  shared-ring signal carrying the port; port 0 is global (startup Done, pushes,
  parse errors) and request ports start at 1. Unary round trips improved ~8%
  p50 and SAB streams ~11% mean in the benchmark. The request/response framing
  is internal to a bridge+worker release (the worker URL is versioned).
* A worker build that fits in one 20 MiB part now keeps the unsplit
  `web/worker.wasm`, and `worker.js` stream-compiles it
  (`WebAssembly.instantiateStreaming`). Previously every build was split and
  the loader fetched the single part and concatenated it into a new buffer
  before instantiating. Builds above the Pages limit still split as before.
* The web bridge's readiness wait is now a `Completer` instead of a 100 ms poll,
  and unary calls skip it entirely once the worker is ready. The first RPC
  issued during startup could previously wait up to 100 ms after the worker
  became ready.
* The web worker's response path now uses `rpc.CallSink`: every request marshals
  into one reused buffer and hands it straight to the ring/envelope sink,
  instead of allocating a fresh `[]byte` per frame. On wasm the per-frame
  allocation churn was the dominant cost of a large-frame stream (a 4 KiB
  marshal measured ~30 µs under GC versus ~0.2 µs into a reused buffer). The
  handler-to-relay channel is also buffered by 8, so marshaling overlaps the
  next handler frame.
* `Backpressure.block` now coalesces the credits it grants to the Go producer
  into one control RPC per event-loop turn. It previously sent a full unary
  request (including a new `MessageChannel` on web) for every drained item,
  which added a bridge round trip per streamed frame.
* The opt-in SharedArrayBuffer stream reader now parses each frame before
  releasing its ring slot (`SharedRingReader.drainEach`). `readBytes` returns a
  view over shared memory on both web compilers, so the previous `drain()` could
  let the worker overwrite a frame between `consume()` and
  `Response.fromBuffer` under load. `drain()` still exists and now copies the
  frames it returns.

## 2.9.4

* `fetch.FetchLimit` bounds a GET while reading: the native path checks
  `Content-Length` and uses a limited reader, and the TinyGo/browser path checks
  the header and the ArrayBuffer length before copying into Go memory. This
  keeps an oversized media response from permanently growing the worker's wasm
  heap. The upload response body is likewise capped at 1 MiB.

## 2.9.3

* `GODASH_WEB_NO_WASM=1 godash web build` builds Dart2JS + CanvasKit instead
  of dart2wasm + Skwasm, for comparing the two Web renderers' memory use. The
  default remains `--wasm --release`.

## 2.9.2

* `worker.js` imports `wasm_exec.js` and `sqlite3.js` with the worker's own
  `?v=` cache-buster. A browser could keep the previous TinyGo glue after a
  standard-Go worker was deployed, failing with
  `Import #0 "gojs" "runtime.scheduleTimeoutEvent": function import requires a
  callable`. The standard-Go build also asserts that `wasm_exec.js` contains
  that standard import before Flutter copies it.

## 2.9.1

* `godash web build` now splits the worker wasm into 20 MiB parts and writes a
  `worker.wasm.parts` manifest; `worker.js` fetches and concatenates them.
  Cloudflare Pages rejects individual assets above 25 MiB, which the 36 MiB
  standard-Go worker exceeded.

## 2.9.0

* `godash web build` now compiles its worker with the **standard Go**
  toolchain by default instead of TinyGo. TinyGo's wasm heap doubles when free
  space falls below half and never shrinks, so a long-lived worker could jump
  from 768 MiB to 1.5 GiB with a few hundred MiB live. Standard Go follows a GC
  goal and honours `runtime/debug.SetMemoryLimit`; the worker binary grows from
  about 18 MB to 34 MB. Set `GODASH_WEB_TINYGO=1` to keep the smaller TinyGo
  worker (which still uses `-gc=precise`).

## 2.8.3

* `godash web build` compiles the release worker with TinyGo's `-gc=precise`
  collector instead of the default conservative one. Conservative stack
  scanning can keep unreachable objects alive, and a wasm linear heap never
  shrinks: a long-lived worker could double its heap to 1.5 GiB while its live
  set was only a few hundred MiB. Precise GC keeps the Web heap bounded.

## 2.8.2

* `godash web build` now copies `wasm_exec.js` from the TinyGo toolchain that
  compiles the worker (`$(tinygo env TINYGOROOT)/targets/wasm_exec.js`) instead
  of a vendored snapshot. TinyGo 0.45's runtime imports `gojs.runtime.walltime`,
  which the snapshot did not provide, so release workers failed to instantiate
  with `Import #4 "gojs" "runtime.walltime": function import requires a
  callable`. `godash prepare` no longer writes a stale `web/wasm_exec.js`, and a
  regression test guards the toolchain-sourced glue.

## 2.8.1

* Bumped `github.com/nosuta/go-wasmsqlite` to v0.5.0. SQLite failures (missing
  table, constraint violation, failed `ROLLBACK`) are now returned as Go errors
  instead of being caught with `recover()`. The old path only worked on the
  standard Go toolchain: the TinyGo release worker builds with `-panic=trap`, so
  a single failed statement trapped the whole wasm module and every in-flight
  RPC hung. The driver now catches the JavaScript exception with a small
  `Function`-based helper; godash's web output sends no CSP, but a custom
  `web/_headers` must allow `'unsafe-eval'` (or omit `script-src`) for it to work.
  Added regression coverage: `sqlite/webtest/sqlite_js_test.go` checks in the
  browser harness that failed statements return errors and leave the connection
  usable, and `sqlite/sqlite_dep_test.go` guards against downgrading below
  v0.5.0. CI's web job now runs `./sqlite` and `./sqlite/webtest` alongside
  `./web` (`sqlite3InitModule` allows only one `sql.Open` per worker, hence the
  separate package).

## 2.8.0

* `godash web build` / `godash web run` forward every argument after the mode
  to Flutter (shell-quoted), so flags such as `--web-port`, `--web-hostname`,
  `--target` and `--dart-define` pass through. A literal `--` separates godash
  flags from Flutter flags. `godash web run` rejects `-d`/`--device-id` because
  the web flow always uses `-d web-server`.

## 2.7.0

* `godash web build` / `godash web run` patch the downloaded SQLite
  `sqlite3-opfs-async-proxy.js` to truncate each OPFS file to zero before
  `removeEntry()`. This works around Chromium issue 401692415, where writes
  through `FileSystemSyncAccessHandle` do not update the persisted File
  System `.usage` file but `removeEntry()` still subtracts the file size.
  Repeated SQLite journal deletes could otherwise drive the saved usage
  negative and make DevTools report roughly 2^32 bytes after restart.

## 2.6.0

* `godash android apk` accepts `--split-per-abi` and `--target-platform <abis>`
  and forwards them to `flutter build apk`. Splitting defaults to
  `android-arm64,android-x64`, the ABIs godash can build a Go shared library
  for; `android-arm` is rejected with an explicit error, and only the requested
  ABIs' libraries are compiled.
* Android, iOS and macOS release builds regenerate `lib/version/version.dart`
  from `git describe` before building, so the in-app version and the MCP
  handshake report the tag being released. Previously only the web build ran
  the generator, which left those releases reporting the previous tag.

## 2.5.0

* Web host files a project customises are no longer clobbered by `godash
  prepare`. `web/index.html`, `web/_headers`, `web/flutter_bootstrap.js` and
  `web/scroll_worker.js` are **managed files**: the first line records a
  `godash:template sha256:<hash>` stamp, so an untouched file is upgraded with
  the embedded template while an edited file is preserved and the current
  template is written next to it as `<file>.godash` for a manual merge (copy it
  over the file to adopt it and resume automatic upgrades). `godash prepare`
  prints a note when that happens. `web/scroll_worker.js` used to be
  overwritten on every prepare even though its own text invites apps to replace
  it.
* `web/worker.js` is no longer rewritten after a web build. The worker appends
  its own `?v=` query to the `worker.wasm` fetch (`self.location.search`, which
  comes from the `worker.js?v=...` URL the app loads), so the file stays
  byte-identical between builds and can be gitignored — the project template's
  `.gitignore` now ignores `web/worker.js` and `web/*.godash`.

## 2.4.10

* `fetch.Put(ctx, url, contentType, body, headers)` uploads a binary body with
  request headers on both platforms: `net/http` on native and the browser Fetch
  API on Web/TinyGo. It is the upload counterpart to `fetch.Fetch`, so a project
  can PUT a blob (for example to a Blossom server) from the worker without
  pulling in a transport that does not exist on js/wasm.

## 2.4.9

* `godash web build` / `godash web run` now forward `--dart-define=...` and
  `--dart-define-from-file=...` to the underlying `flutter build` / `flutter
  run`, so a project can pass build-time constants through the CLI, e.g.
  `godash web build --dart-define=CONCORD_SAB_RING=true`. Previously the flags
  were silently ignored (the define never reached the app).
* The slow-RPC watchdog now skips registered streaming paths: a long-lived
  server stream (e.g. `EventService.Subscribe`) is expected to stay in flight,
  so it is no longer reported as `RPC slow` and a real unary hang is not buried.
* `Bridge.configure` accepts `useSharedMemory` / `sharedMemorySlots` /
  `sharedMemorySlotBytes` on native too (ignored), for parity with the web
  bridge.
* Web stream frames are dispatched by `typeof` (`message.data.typeofEquals(
  'number')`) for the SharedArrayBuffer ring signal, with the transferable-
  envelope cast guarded by `isA<JSUint8Array>()`. This fixes a dart2wasm
  (`flutter build web --wasm`) release bug: an unguarded `as JSUint8Array?` on
  the bare-number signal throws instead of returning null, so every ring frame
  threw an uncaught exception and was dropped.

## 2.4.8

* Web worker death is now detected and surfaced instead of hanging the app.
  Release workers build with TinyGo `-panic=trap`, whose wasm target cannot
  recover a panic or a `syscall/js` exception, so a Go panic or a trapped JS
  call stops every RPC with no reply and the frontend waits forever. The
  embedded `web/worker.js` now reports the two definitive terminal signals —
  `go.run` resolving (the Go main goroutine stopped) and `go.run` rejecting
  (an unrecovered exception/trap) — plus start-up failures, on a reserved
  `postMessage` prefix. `bridge_web.dart` turns that report into `Bridge.fatal`
  / `Bridge.fatalReason`, fails in-flight unary requests and streams with a
  `StateError`, and notifies listeners so the app can show a reload prompt.
  * The `self.onerror` / `self.onunhandledrejection` hooks and a
    `WebSocket.prototype.send` wrapper were prototyped but **removed**: they run
    on benign, non-fatal conditions and on the relay hot path, and are not
    needed for detection.
* The RPC layer now times requests and reports a stuck one. Every request logs
  a `Debug` completion line (port, kind, path, ms), and a watchdog logs a WARN
  (`RPC slow`) for any request in flight longer than 10s — the diagnostic that
  names the RPC a frozen frontend is waiting on. The hot per-request INFO logs
  (`RPC handle request`, `remained ports in cancels`,
  `request: cancel/init/reverse_response`) are now `Debug`, so a release build
  stays quiet. `godash web run` builds with `-tags debug` (`wasmFullScript`), so
  the dev worker selects the Debug slog level and keeps them.
* The web bridge no longer stringifies every global message on the hot path.
  `_onGlobalMessage` logged the full message payload at INFO, so a multi-KB
  Go->Dart reverse call (for example a NIP-07 Nip44Decrypt payload) turned into
  a tens-of-KB console string on every push; with DevTools open this flooded the
  release main thread and starved the UI. `_onGlobalMessage` and the per-RPC /
  per-stream lifecycle logs are now `config` (shown in debug builds, suppressed
  at the INFO release level); only the once-per-startup lines stay at INFO.

## 2.4.7

* bumped `github.com/nosuta/go-wasmsqlite` to v0.4.0

## 2.4.6

* Fixed binary response bodies being corrupted on the TinyGo Web build. The
  `fetch` package's TinyGo path (used by `godash web build`; the standard-Go
  `godash web run` build uses the fetch-backed `net/http` Transport) read the
  body with `Response.text()`, which decodes the payload as UTF-8. Any
  non-text body — images, video, or AES-GCM ciphertext fetched as bytes by a
  handler — came back mangled (`0x89` became `ef bf bd`), so Blossom/community
  media silently failed to render on a deployed worker while it worked
  locally. The body is now read as an `ArrayBuffer` and copied with
  `js.CopyBytesToGo`, matching the standard-Go path, and the
  `marwan.io/wasm-fetch` dependency is gone.

## 2.4.5

* `godash web run` (and `godash macos run`) again honour Flutter's interactive
  key commands (`r`, `R`, `h`, `d`, `c`, `q`). The long-running child helper
  streamed stdout/stderr to the parent but left `cmd.Stdin` nil, which handed
  the child (`flutter run -d web-server`) `/dev/null` on fd 0. Flutter only
  enables its key commands when stdin is a terminal, so they were silently
  disabled. Stdin is now inherited from the parent process.

## 2.4.4

* `web/worker.js` no longer deadlocks the worker when a WebSocket fails to
  connect. The shim that guards TinyGo `-panic=trap` against the browser
  rejecting an invalid `WebSocket.close` code now delivers the close event
  synchronously (`dispatchEvent(new CloseEvent("close", …))`) and then closes
  for real with 1000, instead of swallowing or clamping the call. Swallowing
  (2.3.7) or clamping (2.3.6) made `close()` return normally, so
  `coder/websocket` blocked on its `closed` channel *inside its own `error`
  listener*; blocking a `syscall/js` callback blocks the worker's event loop,
  so the `close` event that would release it could never be dispatched. A
  single unreachable relay then froze the whole worker — RPCs stopped
  responding even though the other relays were reachable. This corrects the
  2.3.6/2.3.7 behaviour and restores relay failover on Web.

## 2.4.3

* Removed the synchronous FFI unary path. `CallSync` / `Bridge.rpcSync` ran unary
  handlers on the Dart platform (UI) thread, so a slow handler (network fetch,
  media decrypt, roster fold) froze the UI. Unary calls now always use the async
  envelope (`RPC` export → goroutine → native port), so the platform thread
  never blocks. `Transport.unary` waits for readiness (`Bridge.rpcUnary`) and
  delegates to `Bridge.rpc`. The `CallSync` export, `rpc.CallSync`,
  `Bridge.rpcSync`, the `_CallSync` native binding and the `--sync` benchmark
  mode are gone. Streaming, reverse calls and cancel were already async.

## 2.4.2

* RPC server streams are no longer killed by the caller's unary deadline.
  `rpc.Call` applied the async envelope's 10s `context.WithTimeout` to every
  request, so a long-lived stream (for example an engine event subscription) was
  cancelled after 10 seconds with `context deadline exceeded`; a frontend that
  did not re-subscribe then stopped receiving events. Applications now register
  their streaming method paths with `rpc.RegisterStreamingPath` (and can check
  with `rpc.IsStreamingPath`); `Call` dispatches a registered path with the
  deadline removed while keeping cancellation through `Cancel` / ctx.

## 2.4.1

* Reverted the 2.4.0 web bridge worker auto-restart. Live Web testing showed the
  terminate-and-respawn approach does not recover: the death cause recurs on the
  fresh worker (so it loops to fatal), and re-opening the OPFS SQLite database
  in a new worker is fragile. The repeated re-Initialize also disrupted NIP-07
  login. Worker death is fatal again until a manual reload. This removes the
  2.4.0 `generation`/`onRestart`/`fatal`/`isConfigured` API.

## 2.4.0

* Web bridge auto-restarts a dead worker. A TinyGo release worker builds with
  `-panic=trap`, so a JS exception from a `syscall/js` call traps the wasm
  instance and kills the worker; previously the bridge set a fatal flag and
  every later RPC hung. `Bridge` now terminates the dead worker and spawns a
  fresh one, re-runs the global Init handshake, and fails in-flight unary RPCs
  and open server streams so callers do not wait on dead ports. It exposes
  `generation`, `onRestart`, and `fatal`; a frontend that keeps engine state in
  Dart should re-run its own Initialize on `onRestart` (the new Go process
  starts empty but the persistent store survives). `Bridge.isConfigured` lets a
  frontend check before touching the bridge. Restarts are capped
  (`_maxRestartAttempts`) so a worker that cannot start ends as `fatal`.
  *Note: reverted in 2.4.1.*

## 2.3.7

* `web/worker.js` no longer rewrites an invalid `WebSocket.close` code to 1000.
  The 2.3.6 workaround clamped a code the browser rejects (a Go client may close
  a broken connection with 1006) so the call would not throw under TinyGo's
  `-panic=trap`, but clamping actually *closed* the socket. A client that meant
  to leave a broken connection to the browser's own error/close teardown now
  tore it down itself, which broke relay reconnection: on Web no relay events
  were delivered at all (communities, channels and messages never loaded). An
  invalid-code close is now swallowed instead, which matches the behaviour when
  the exception propagates on a non-trapping build while still avoiding the
  `-panic=trap` crash.

## 2.3.6

* The web host assets are re-extracted into a project on every `godash prepare`
  / `godash web build`, so fixes must live in the embedded templates rather
  than a project's `web/`.
  * `web/index.html` no longer constrains `<body>` (`height: 95vh` + flex
    centering). That made the Flutter view shorter than the visual viewport and
    fed a stale `physicalSize` into the engine's keyboard-inset math, which made
    `WebSocket`/keyboard handling flaky on mobile web. The loading spinner is
    now centered with fixed positioning instead, and the page suppresses the
    upstream Flutter debug assertion `ViewInsets cannot be negative` so it no
    longer spams the console.
  * `web/worker.js` wraps `WebSocket.prototype.close` to clamp close codes the
    browser rejects (a Go client may close a broken connection with 1006) to
    1000 and to truncate the reason. Release workers build with TinyGo
    `-panic=trap`, which cannot recover the JS exception, so an invalid-code
    close previously trapped and killed the whole worker
    (`failed to launch root worker`).

## 2.3.5

* Bump `go-wasmsqlite` to v0.3.2. The web (OPFS) SQLite driver no longer
  prints per-query debug output (`First row: …`, `Query returned …`, `🔍 …`) to
  the browser console in release builds, and is slimmed down to the OO direct
  route that godash uses: the golang-migrate integration, embedded-asset API,
  VFS detection, dump/load helpers and the demo app are removed. This also drops
  the `golang-migrate` and `go-multierror` transitive dependencies.

## 2.3.4

* Fix generated wiring for projects whose Go module path has several path
  segments (e.g. `github.com/acme/app`). The `pb` import alias was built from
  the whole module path (`github.com/acme/apppb`), an invalid Go identifier
  that broke `godash prepare`; the alias is now derived from the last path
  segment (`apppb`).
* `godash prepare` runs the generated `main*.go`, `go/rpc/rpc_handler.go` and
  `go/rpc/hot_handler.go` through `go/format`, so project wiring is gofmt-clean.
* Bump `go-wasmsqlite` to v0.3.1. Parameterless multi-statement `Exec` now goes
  through SQLite's `exec()`, so DDL such as `CREATE TABLE ...; CREATE INDEX ...`
  is no longer silently truncated to its first statement in the web (OPFS)
  driver.

## 2.3.3

* Fix `godash web run`/`godash web build` to use the shared web shell. 2.3.2
  added the cross-origin isolation headers to `buildScriptWebRun`, but `godash
  web run` composed its shell inline, so `flutter run` never received
  `--web-header` and web SQLite still failed with
  `failed to open database: OPFS is not supported`. The real command now sends
  `Cross-Origin-Opener-Policy: same-origin` and
  `Cross-Origin-Embedder-Policy: require-corp` (verified on the served page).
* `godash web build` also ensures the sqlite3 web assets are downloaded.

## 2.3.2

* Fix the SQLite demo on web: `godash web run` now starts the dev server with
  the cross-origin isolation headers (`Cross-Origin-Opener-Policy: same-origin`,
  `Cross-Origin-Embedder-Policy: require-corp`) via `--web-header`, so OPFS is
  available and the web database no longer fails with
  `failed to open database: OPFS is not supported`. Production hosting already
  got these from `web/_headers`.

## 2.3.1

* `godash new` now scaffolds a working SQLite demo: a `CounterService`
  (`proto/counter.proto`) persisted through the database opened in
  `go/rpc/entrypoint.go`, with an Increment button in `lib/main.dart`.
* Protobuf generation compiles every `proto/*.proto`, not just `echo.proto`, so
  a project can add services without editing godash-owned scripts.
* `godash web run` / `godash web build` download the sqlite3 web assets
  (`web/sqlite3.js`, `web/sqlite3.wasm`) when missing, so the SQLite demo works
  on web after `godash clean`.
* Fix `godash new` from a dirty dev checkout writing an unresolvable
  `godash: ^X.Y.Z+dirty` pub constraint (build metadata is now stripped).
* Docs: document the SQLite demo in the template README.

## 2.3.0

* Rename the remaining old project-name identifiers to `godash` (breaking for
  existing projects): generated code is now `*.godash.go` / `*.godash.dart`
  (was `*.flap.*`), and the native library is `libgodash` (was `libflap`). The
  `FLAP_TEMPLATE` alias is removed; use `GODASH_TEMPLATE`.
* Parameterise the scaffolded app identity. `godash new` now rewrites the
  template app placeholder to the project's package name in `pubspec.yaml`,
  `go/go.mod`, `go_package` and the Dart/Go imports (the fixed template name
  could not become `godash` without colliding with the dependency).
* Proto generation resolves the module name from `go/go.mod` (`$GO_MODULE`)
  instead of a hardcoded value.

Existing projects: after `godash prepare`, update the generated-client imports
under `lib/`:
`rg -l '\.flap\.dart' lib | xargs sed -i '' 's/\.flap\.dart/.godash.dart/g'`.

## 2.2.11

* Show the real CLI version in `godash -h`: the installed Go module tag
  (`go install ...@vX.Y.Z`) or the `-ldflags` value, instead of always
  `latest`.
* Add `godash --version` (also `-v` and `godash version`) to print the version.

## 2.2.10

* Remove the obsolete `godash dart-api` command. The Dart C API headers are
  vendored inside the godash module (cgo resolves them from there), so nothing
  needs to clone the Dart SDK into the project.
* Document the release procedure in `RELEASING.md` and add tool-neutral agent
  skills under `.agents/skills/`.
* README cleanups: drop `dart-api` and the unused `go/dart_api/` entry, and bump
  the example godash constraint to `^2.2.7`.

## 2.2.9

* `godash upgrade` now reports the resolved godash version (e.g. `2.2.8`)
  instead of the pubspec constraint (e.g. `^2.2.0`), and records that version
  in `.godash-template` and the commit message.
* `godash upgrade` no longer runs protobuf generation twice.

## 2.2.8

* Pin newly scaffolded projects to the CLI's own godash version in both
  `pubspec.yaml` and `go/go.mod`. The Go module supplies
  `.godash/native_internal`, so a new project now gets the matching native
  plugin fixes (e.g. the iOS force-link flags) instead of staying pinned to an
  old template version.

## 2.2.7

* Fix iOS/macOS calls failing with `Failed to lookup symbol
  'FreeBytesContainer'`: the `native_internal` SPM manifests now force-link
  every Go export the Dart bridge resolves (`InitializeDartAPI`, `RPC`,
  `CallSync`, `FreeBytesContainer`), so the Apple linker no longer
  dead-strips them.
* Force-link per-project hot-path exports too: the CLI injects a `-u` flag for
  each discovered hot method into the materialised `Package.swift`.

## 2.2.6

* Fix Android scaffolding: `applyConfig` now renames and moves the generated
  `MainActivity` Kotlin package when the bundle id changes the gradle
  namespace/applicationId. Previously the app crashed on launch with
  `ClassNotFoundException: <bundleId>.MainActivity`.

## 2.2.5

* Fix the macOS starter app keychain failure (`errSecMissingEntitlement`,
  code -34018): `app_encryption_key.dart` now uses the file-based keychain
  (`MacOsOptions(usesDataProtectionKeychain: false)`), so the app encryption
  key can be stored with ad-hoc debug signing and no development team.

## 2.2.4

* Fix the starter app on native platforms: `lib/main.dart` no longer evaluates
  `Uri.base.origin` (a web-only expression) unconditionally, which threw
  `Bad state: Origin is only applicable schemes http and https` on
  macOS/iOS/Android. The worker URL is now only computed on web (`kIsWeb`).

## 2.2.3

* Fix `godash web run`: the generated `main_js_release.go` referenced an
  undefined `rpc.Close()`; it now calls the project entrypoint's `Close()`.
* Fix native debug runs (e.g. `godash macos run`): stop injecting the empty
  `keychain-access-groups` entitlement. It is a restricted entitlement that
  forced a development certificate and broke ad-hoc debug signing, and the
  darwin secure-storage plugin ignores access groups on macOS.

## 2.2.2

* Fix `godash web run`: a plain standard-Go wasm build had no `func main`
  (the release variant was tagged `js && tinygo`). The js variants are now
  complementary (`js && debug` / `js && !debug`), so `-tags`-less builds and
  TinyGo each get exactly one `main`.
* Fix native builds (e.g. `godash macos run`): the materialised
  `.godash/native_internal` is now made writable. `cp -R` had preserved the
  read-only directory modes of the Go module cache, so `mkdir`/`cp` inside
  the plugin failed.

## 2.2.1

* Fix native build output for path-replace projects: resolve the
  `native_internal` plugin directory from `pubspec.yaml` so path-replace
  projects keep building into the checkout, while version-pinned projects use
  the project-local `.godash/native_internal`.

## 2.2.0

* Publish godash to pub.dev so projects consume it as `godash: ^2.2.0` instead
  of a local `path: ../godash` checkout.
* Resolve the godash code-generation tools and `godash/options.proto` from the
  project's own Go module graph (`$GODASH_MODULE_DIR`); the Go module is now
  consumed from the module cache with no `replace` directive.
* Materialise the `native_internal` Flutter plugin into the project-local
  `.godash/native_internal` directory on prepare/build.
* `godash upgrade` for version-pinned projects runs `flutter pub upgrade
  godash native_internal` and `go get -u github.com/nosuta/godash/v2`.
* Keep auto-provisioning of a godash checkout for path-replace projects.
