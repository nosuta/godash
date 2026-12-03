//go:build tinygo

package fetch

import (
	"context"
	"fmt"
	"strconv"
	"syscall/js"
)

// maxPutResponseBytes bounds the response body an upload reads back (see the
// standard-Go variant).
const maxPutResponseBytes = 1 << 20

// uint8Array is the Uint8Array constructor. Wrapping the fetched ArrayBuffer in
// one lets js.CopyBytesToGo copy raw bytes into Go memory.
var uint8Array = js.Global().Get("Uint8Array")

// Fetch performs a GET with the browser Fetch API and returns the response body
// as raw bytes. It is unbounded; callers that handle untrusted or user-supplied
// URLs should use FetchLimit.
func Fetch(ctx context.Context, url string) ([]byte, error) {
	return FetchLimit(ctx, url, 0)
}

// FetchLimit performs a GET with the browser Fetch API and returns at most
// maxBytes of the response body. The Content-Length header is checked before
// the body is read, and the ArrayBuffer's byte length is checked before it is
// copied into the Go heap, so an oversized response does not grow the worker's
// wasm memory (which never shrinks). maxBytes <= 0 keeps the unbounded
// behavior.
//
// The TinyGo release build has no fetch-backed net/http Transport, so this is
// the worker's network primitive. The body must be read as an ArrayBuffer, not
// with Response.text(): text() decodes the payload as UTF-8 and corrupts binary
// blobs (images, video, AES-GCM ciphertext), so every media fetch returned
// mangled bytes on the release build even though the standard-Go dev build
// (net/http) was correct.
func FetchLimit(ctx context.Context, url string, maxBytes int64) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	opts := js.Global().Get("Object").New()
	opts.Set("method", "GET")
	// Explicit and matching the standard-Go transport: a cross-origin media
	// request is a CORS request (mode defaults to "cors"), which the page's
	// COEP require-corp permits as long as the host answers with CORS headers.
	opts.Set("credentials", "same-origin")
	abort := js.Global().Get("AbortController")
	if !abort.IsUndefined() {
		abort = abort.New()
		opts.Set("signal", abort.Get("signal"))
	}

	bodyCh := make(chan []byte, 1)
	errCh := make(chan error, 1)

	var (
		success, failure         js.Func
		bodySuccess, bodyFailure js.Func
	)

	success = js.FuncOf(func(this js.Value, args []js.Value) any {
		success.Release()
		failure.Release()

		resp := args[0]
		status := resp.Get("status").Int()
		// Most servers send a length, so reject an oversized download before
		// its ArrayBuffer is even allocated.
		if maxBytes > 0 {
			cl := resp.Get("headers").Call("get", "content-length")
			if !cl.IsUndefined() && !cl.IsNull() {
				if n, err := strconv.ParseInt(cl.String(), 10, 64); err == nil && n > maxBytes {
					errCh <- fmt.Errorf("fetch: body is %d bytes, limit %d", n, maxBytes)
					return nil
				}
			}
		}
		bodySuccess = js.FuncOf(func(this js.Value, args []js.Value) any {
			bodySuccess.Release()
			bodyFailure.Release()

			view := uint8Array.New(args[0])
			length := view.Get("byteLength").Int()
			// Check before make: wasm linear memory grows but never shrinks,
			// so copying an oversized body would permanently raise the floor.
			if maxBytes > 0 && int64(length) > maxBytes {
				errCh <- fmt.Errorf("fetch: body exceeds %d bytes", maxBytes)
				return nil
			}
			body := make([]byte, length)
			js.CopyBytesToGo(body, view)
			if status != 200 && status != 204 {
				errCh <- fmt.Errorf("fetch failed: %d", status)
				return nil
			}
			bodyCh <- body
			return nil
		})
		bodyFailure = js.FuncOf(func(this js.Value, args []js.Value) any {
			bodySuccess.Release()
			bodyFailure.Release()
			errCh <- fmt.Errorf("fetch body: %s", jsError(args[0]))
			return nil
		})
		resp.Call("arrayBuffer").Call("then", bodySuccess, bodyFailure)
		return nil
	})
	failure = js.FuncOf(func(this js.Value, args []js.Value) any {
		success.Release()
		failure.Release()
		errCh <- fmt.Errorf("fetch: %s", jsError(args[0]))
		return nil
	})
	js.Global().Call("fetch", url, opts).Call("then", success, failure)

	select {
	case body := <-bodyCh:
		return body, nil
	case err := <-errCh:
		return nil, err
	case <-ctx.Done():
		if !abort.IsUndefined() {
			abort.Call("abort")
		}
		return nil, ctx.Err()
	}
}

// Put performs a PUT with a binary body using the browser Fetch API and returns
// the response body as raw bytes. It is the upload counterpart to Fetch: the
// TinyGo release build has no net/http Transport, so a Blossom upload must go
// through the browser too. headers are added verbatim (for the Blossom
// Authorization token).
func Put(ctx context.Context, url, contentType string, body []byte, headers map[string]string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	opts := js.Global().Get("Object").New()
	opts.Set("method", "PUT")
	opts.Set("credentials", "same-origin")
	hdr := js.Global().Get("Object").New()
	if contentType != "" {
		hdr.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		hdr.Set(k, v)
	}
	opts.Set("headers", hdr)
	// Wrap the bytes in a Uint8Array over a fresh ArrayBuffer: passing the Go
	// slice directly is not accepted by fetch.
	view := uint8Array.New(len(body))
	js.CopyBytesToJS(view, body)
	opts.Set("body", view)

	abort := js.Global().Get("AbortController")
	if !abort.IsUndefined() {
		abort = abort.New()
		opts.Set("signal", abort.Get("signal"))
	}

	bodyCh := make(chan []byte, 1)
	errCh := make(chan error, 1)

	var (
		success, failure         js.Func
		bodySuccess, bodyFailure js.Func
	)

	success = js.FuncOf(func(this js.Value, args []js.Value) any {
		success.Release()
		failure.Release()

		resp := args[0]
		status := resp.Get("status").Int()
		bodySuccess = js.FuncOf(func(this js.Value, args []js.Value) any {
			bodySuccess.Release()
			bodyFailure.Release()

			res := uint8Array.New(args[0])
			length := res.Get("byteLength").Int()
			if length > maxPutResponseBytes {
				errCh <- fmt.Errorf("put: response exceeds %d bytes", maxPutResponseBytes)
				return nil
			}
			out := make([]byte, length)
			js.CopyBytesToGo(out, res)
			if status < 200 || status >= 300 {
				errCh <- fmt.Errorf("put failed: %d %s", status, string(out))
				return nil
			}
			bodyCh <- out
			return nil
		})
		bodyFailure = js.FuncOf(func(this js.Value, args []js.Value) any {
			bodySuccess.Release()
			bodyFailure.Release()
			errCh <- fmt.Errorf("put body: %s", jsError(args[0]))
			return nil
		})
		resp.Call("arrayBuffer").Call("then", bodySuccess, bodyFailure)
		return nil
	})
	failure = js.FuncOf(func(this js.Value, args []js.Value) any {
		success.Release()
		failure.Release()
		errCh <- fmt.Errorf("put: %s", jsError(args[0]))
		return nil
	})
	js.Global().Call("fetch", url, opts).Call("then", success, failure)

	select {
	case out := <-bodyCh:
		return out, nil
	case err := <-errCh:
		return nil, err
	case <-ctx.Done():
		if !abort.IsUndefined() {
			abort.Call("abort")
		}
		return nil, ctx.Err()
	}
}

// jsError renders a thrown JS value (usually an Error) as a message, appending
// its cause when present.
func jsError(v js.Value) string {
	if v.Get("toString").IsUndefined() {
		return v.String()
	}
	msg := v.Call("toString").String()
	if cause := v.Get("cause"); !cause.IsUndefined() && !cause.Get("toString").IsUndefined() {
		msg += ": " + cause.Call("toString").String()
	}
	return msg
}
