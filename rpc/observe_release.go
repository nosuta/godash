//go:build !debug

package rpc

// SetRequestObserver is a no-op outside debug builds.
//
// The observer labels dispatched requests for web heap diagnostics. Keeping the
// API in release builds means a frontend does not need a build guard, but the
// callback is never stored or invoked, so release RPC dispatch pays nothing for
// it.
func SetRequestObserver(fn func(kind, path string)) {}

func observeRequest(kind, path string) {}
