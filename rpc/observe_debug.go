//go:build debug

package rpc

import "sync/atomic"

// requestObserver is an optional hook a frontend installs to attribute work to
// the request being dispatched. Web heap diagnostics use it to label a memory
// peak with the RPC path that was active. It must never block.
//
// The hook exists only in `debug` builds (`godash web run` passes -tags debug):
// release workers must not pay for, or carry, diagnostic instrumentation.
var requestObserver atomic.Pointer[func(kind, path string)]

// SetRequestObserver installs a callback run at the start of dispatch for every
// request. Passing nil removes it. It has no effect in release builds, where
// the same API is a no-op.
func SetRequestObserver(fn func(kind, path string)) {
	if fn == nil {
		requestObserver.Store(nil)
		return
	}
	requestObserver.Store(&fn)
}

func observeRequest(kind, path string) {
	if fn := requestObserver.Load(); fn != nil {
		(*fn)(kind, path)
	}
}
