"use strict";

// Fatal reporting channel. A release worker builds with TinyGo -panic=trap,
// whose wasm target cannot recover a panic or a syscall/js exception (see
// WEB_WASM_NOTES.md §2). When that happens the Go main goroutine stops and no
// RPC is ever answered again: the frontend would otherwise hang silently until
// the user reloads. The reportFatal() calls below post a plain string on a
// reserved prefix so the bridge can turn the death into a normal error, fail
// every in-flight RPC, and surface a reload prompt instead of a frozen UI.
const GODASH_FATAL_PREFIX = "__godash_worker_fatal__ ";

function reportFatal(kind, detail) {
    const text = GODASH_FATAL_PREFIX + kind + (detail ? ": " + detail : "");
    try {
        console.error(text);
    } catch (_) { /* ignore */ }
    try {
        postMessage(text);
    } catch (_) { /* ignore */ }
}

// NOTE: self.onerror / self.onunhandledrejection are deliberately NOT hooked
// here. They fire for non-fatal conditions in normal operation (for example a
// relay fetch promise the Go side settles on its own), and treating those as
// worker death would fail unrelated RPCs and stall loading. The two terminal
// signals below are the definitive ones: the Go main goroutine stopping
// (go.run resolves) and an unrecovered exception/trap (go.run rejects).

// Workaround for a WASM crash and a worker-wide deadlock.
//
// The browser rejects WebSocket.close() codes other than 1000 and 3000-4999
// with an InvalidAccessError, but Go WebSocket clients do close with 1006
// (abnormal closure), 1011 (internal error) and others. A syscall/js call that
// throws traps and kills a TinyGo -panic=trap release worker, so close() must
// never throw.
//
// We cannot simply drop such a call either. coder/websocket calls Close() from
// inside its own "error" event listener and then waits, still in that listener,
// for the resulting "close" event. Blocking inside a syscall/js callback freezes
// the worker's event loop, so the "close" event can never be delivered and the
// waiter never returns: one failed relay hangs the whole worker, and no other
// relay or RPC can make progress. Deliver the close event synchronously to
// unblock the Go side, then close for real with an accepted code.
(function () {
    if (typeof WebSocket === "undefined" || !WebSocket.prototype) return;
    const originalClose = WebSocket.prototype.close;
    WebSocket.prototype.close = function (code, reason) {
        if (typeof reason === "string" && reason.length > 123) {
            reason = reason.slice(0, 123);
        }
        if (code === undefined || code === null ||
            code === 1000 || (code >= 3000 && code <= 4999)) {
            return originalClose.call(this, code, reason);
        }
        try {
            this.dispatchEvent(new CloseEvent("close", {
                code: 1006,
                reason: typeof reason === "string" ? reason : "",
                wasClean: false,
            }));
        } catch (e) { /* ignore */ }
        try {
            return originalClose.call(this, 1000, reason);
        } catch (e) {
            return undefined;
        }
    };
})();

// NOTE: WebSocket.prototype.send is deliberately NOT wrapped. Wrapping every
// relay frame on the hot path is not needed to detect a dead worker (the
// go.run signals below cover it) and risks perturbing relay throughput.

const baseUrl = self.location.href.substring(0, self.location.href.lastIndexOf('/') + 1);

// sqlite3.js is only needed once the app opens a database. Install a one-shot
// loader as sqlite3InitModule so go-wasmsqlite's first call imports it on
// demand; sqlite3.js then replaces the loader with the real function. Keeping
// the import out of worker startup avoids parsing ~420 KB of JS (and fetching
// sqlite3.wasm) for apps that never open a DB. A failed load surfaces as a
// normal Go error instead of killing the worker.
(function installLazySqlite3() {
    if (typeof globalThis.sqlite3InitModule === "function") {
        return;
    }
    let loaded = false;
    globalThis.sqlite3InitModule = function lazySqlite3InitModule(...args) {
        if (!loaded) {
            loaded = true;
            globalThis.sqlite3InitModuleState = { sqlite3Dir: baseUrl };
            try {
                importScripts(baseUrl + "sqlite3.js" + self.location.search);
            } catch (e) {
                loaded = false;
                console.error("Failed to load sqlite3.js:", e);
                throw new Error(
                    "sqlite3.js load failed: " + (e && e.message ? e.message : e)
                );
            }
            console.log("sqlite3.js loaded on demand");
        }
        const init = globalThis.sqlite3InitModule;
        if (typeof init !== "function" || init === lazySqlite3InitModule) {
            throw new Error("sqlite3InitModule is unavailable after loading sqlite3.js");
        }
        return init.apply(this, args);
    };
})();

try {
    importScripts(baseUrl + "wasm_exec.js" + self.location.search);
    console.log("wasm_exec.js loaded");
} catch (e) {
    console.error("Failed to load wasm_exec.js:", e);
    reportFatal("wasm_exec.js", e && e.message);
    postMessage(undefined);
}

console.log("worker.js loaded");

if (WebAssembly == null || WebAssembly == undefined) {
    console.error("WebAssembly is not supported");
    reportFatal("no-webassembly");
    postMessage(undefined);
}

if (!WebAssembly.instantiateStreaming) {
    WebAssembly.instantiateStreaming = async (resp, importObject) => {
        const source = await (await resp).arrayBuffer().catch((e) => {
            console.error(e);
            reportFatal("arrayBuffer", e && e.message);
            postMessage(undefined);
        });
        return await WebAssembly.instantiate(source, importObject).catch((e) => {
            console.error(e);
            reportFatal("instantiate", e && e.message);
            postMessage(undefined);
        });
    };
}

// fetchWasm loads the worker bytes. The build splits worker.wasm into parts
// below Cloudflare Pages' 25 MiB limit and writes worker.wasm.parts (the part
// count); the unsplit file remains as a fallback for a source checkout.
async function fetchWasm(go) {
    const search = self.location.search;
    try {
        const manifest = await fetch("worker.wasm.parts" + search);
        if (manifest.ok) {
            const count = Number.parseInt((await manifest.text()).trim(), 10);
            if (Number.isInteger(count) && count > 0) {
                if (count === 1) {
                    // A single part fits below the Pages limit; the build kept
                    // the unsplit worker.wasm, so compile it while downloading
                    // instead of fetching and concatenating a copy.
                    return WebAssembly.instantiateStreaming(
                        fetch("worker.wasm" + search),
                        go.importObject,
                    );
                }
                const parts = await Promise.all(
                    Array.from({ length: count }, (_, i) =>
                        fetch("worker.wasm.part." + i + search).then((r) => {
                            if (!r.ok) throw new Error("worker.wasm.part." + i + ": HTTP " + r.status);
                            return r.arrayBuffer();
                        })
                    )
                );
                const size = parts.reduce((n, part) => n + part.byteLength, 0);
                const bytes = new Uint8Array(size);
                let offset = 0;
                for (const part of parts) {
                    bytes.set(new Uint8Array(part), offset);
                    offset += part.byteLength;
                }
                return WebAssembly.instantiate(bytes.buffer, go.importObject);
            }
        }
    } catch (e) {
        console.warn("chunked wasm load failed, falling back:", e);
    }
    return WebAssembly.instantiateStreaming(fetch("worker.wasm" + search), go.importObject);
}

(async () => {
    const go = new self.Go();
    // Reuse this worker's own ?v= cache-buster (main.dart loads worker.js with
    // ?v=<build version>), so the wasm fetch follows the same version without
    // the build rewriting this file.
    const { instance } = await fetchWasm(go).catch((e) => {
        console.error(e);
        reportFatal("instantiateStreaming", e && e.message);
        postMessage(undefined);
    });
    await go.run(instance).catch((e) => {
        console.error(e);
        reportFatal("go.run threw", e && e.message);
        postMessage(undefined);
    });
    // The Go program only resolves go.run when its main goroutine stops, which
    // here means an unrecovered panic triggered runtime.wasmExit (standard Go)
    // or the wasm trapped (TinyGo -panic=trap). The worker can no longer serve
    // RPCs, so make the death loud instead of silent.
    reportFatal("go-exited", "Go main stopped; see the panic/fatal stack above");
})();
