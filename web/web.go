// Package web provides the Web Worker entry point for godash.

//go:build js

package web

import (
	"context"
	"log/slog"
	"syscall/js"
	"time"

	"github.com/nosuta/godash/v2/pb"
	"github.com/nosuta/godash/v2/rpc"
)

// RunWebWorker installs the message handler, wires the pusher, and blocks forever.
// It is intended to be called from the main function of a Go/TinyGo WASM build.
func RunWebWorker() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("RunWebWorker recovered from panic", "message", r)
		}
	}()
	rpc.RPC().SetPusher(webPusher)
	js.Global().Set("onmessage", js.FuncOf(onMessage))
	// Port 0 marks the startup handshake; the bridge answers with Init.
	postDone(0)
	select {}
}

func webPusher(push *pb.Push, port int64) error {
	resp := &pb.Response{
		Responses: &pb.Response_Push{
			Push: push,
		},
	}
	b, err := resp.MarshalVT()
	if err != nil {
		return err
	}
	// Pushes are not tied to a request port.
	postMessage(frameResponse(0, b))
	return nil
}

func onMessage(global js.Value, args []js.Value) any {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("onMessage recovered from panic", "message", r)
		}
	}()

	me := args[0]

	if !me.InstanceOf(js.Global().Get("MessageEvent")) {
		slog.Warn("onMessage: no MessageEvent")
		return nil
	}

	data := me.Get("data")
	b := data.Index(0)
	message := make([]byte, b.Length())
	js.CopyBytesToGo(message, b)
	sink := newResponseSink(data)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
		defer cancel()
		req := pb.Request{}
		if err := req.UnmarshalVT(message); err != nil {
			// The bridge is waiting on this request's port. Attribute the
			// failure to that call when the port is still readable, so one
			// corrupt frame does not fail every in-flight request through the
			// bridge's global (fatal) error path.
			if port, ok := peekPort(message); ok {
				slog.Warn("web worker request failed to decode", "port", port, "error", err)
				postError(port, err)
				// Close the call as well: dispatch (and its sink.done()) is
				// skipped here, so a stream would otherwise wait forever for a
				// Done that never arrives.
				postDone(port)
				return
			}
			// Port 0 tells the bridge this is a global/fatal error.
			postError(0, err)
			return
		}
		sink.setPort(req.Port)
		// CallSink reuses one marshal buffer across the responses of this
		// request and frames each one with the request port. sink.send copies
		// the bytes (ring write or transferable envelope) before returning, so
		// the buffer is safe to overwrite on the next frame.
		if err := rpc.RPC().CallSink(ctx, &req, func(b []byte) error {
			sink.send(b)
			return nil
		}); err != nil {
			slog.Warn("web worker request failed", "port", req.Port, "error", err)
		}
		sink.done()
	}()
	return nil
}

// postMessage posts a binary envelope on the worker's single global channel.
func postMessage(message []byte) {
	buf := js.Global().Get("ArrayBuffer").New(len(message))
	out := js.Global().Get("Uint8Array").New(buf)
	if len(message) > 0 {
		js.CopyBytesToJS(out, message)
	}
	js.Global().Call("postMessage", out, []any{buf})
}

func postError(port int64, err error) {
	resp := &pb.Response{
		Responses: &pb.Response_Error{
			Error: &pb.Error{
				Message: err.Error(),
			},
		},
	}
	errmsg, merr := resp.MarshalVT()
	if merr != nil {
		panic(merr)
	}
	postMessage(frameResponse(port, errmsg))
}

func postDone(port int64) {
	postMessage(frameResponse(port, doneMessage()))
}
