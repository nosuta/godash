// Package web provides the Web Worker entry point for godash.

//go:build js

package web

import (
	"syscall/js"
)

// responseSink abstracts where worker responses go: the binary envelope
// (default) or a shared-memory ring when the request opted in. Each message is
// a Response whose request_port field names the call (rpc.CallSink stamps it on
// handler responses; the worker stamps the frames it builds itself).
type responseSink interface {
	setPort(port int64)
	send(message []byte)
	done()
}

// envelopeSink posts each frame as a transferable Uint8Array envelope on the
// global channel.
type envelopeSink struct{ port int64 }

func (s *envelopeSink) setPort(port int64)  { s.port = port }
func (s *envelopeSink) send(message []byte) { postMessage(message) }
func (s *envelopeSink) done()               { postDone(s.port) }

// sharedSink publishes frames into the shared ring and falls back to the
// envelope when a frame cannot be published.
type sharedSink struct {
	port int64
	ring *sharedRing
}

func (s *sharedSink) setPort(port int64) { s.port = port }

func (s *sharedSink) send(message []byte) {
	if s.ring.write(s.port, message) {
		return
	}
	postMessage(message)
}

func (s *sharedSink) done() {
	done := doneMessage(s.port)
	if !s.ring.write(s.port, done) {
		postMessage(done)
	}
}

// newResponseSink reads the optional shared-memory ring descriptor from the
// worker message. Messages without a descriptor keep the envelope path.
func newResponseSink(data js.Value) responseSink {
	sab := data.Index(1)
	if sab.Type() != js.TypeObject || sab.Get("byteLength").IsUndefined() {
		return &envelopeSink{}
	}
	slots := data.Index(2).Int()
	slotSize := data.Index(3).Int()
	if slots <= 0 || slotSize <= sharedFrameHeader || slotSize%4 != 0 {
		return &envelopeSink{}
	}
	required := sharedPayloadBase + slots*slotSize
	if sab.Get("byteLength").Int() < required {
		return &envelopeSink{}
	}
	return &sharedSink{ring: newSharedRing(sab, slots, slotSize)}
}

// sharedRing writes framed responses into a SharedArrayBuffer. Exactly one
// worker goroutine owns a ring, so the only cross-thread state is the atomic
// frame counter; the write cursor stays in Go and the read cursor in Dart.
type sharedRing struct {
	atomics  js.Value
	ctrl     js.Value // Int32Array over the frame counter
	words    js.Value // Int32Array over the whole buffer, for length headers
	view     js.Value // Uint8Array over the whole buffer, for payloads
	slots    int
	slotSize int
	cursor   int
}

func newSharedRing(sab js.Value, slots, slotSize int) *sharedRing {
	return &sharedRing{
		atomics:  js.Global().Get("Atomics"),
		ctrl:     js.Global().Get("Int32Array").New(sab, sharedUsedOffset, 1),
		words:    js.Global().Get("Int32Array").New(sab),
		view:     js.Global().Get("Uint8Array").New(sab),
		slots:    slots,
		slotSize: slotSize,
	}
}

// write attempts to publish message into the ring. It returns false when the
// frame cannot be published (too large or the ring is full), in which case the
// caller must fall back to a transferable envelope postMessage.
func (r *sharedRing) write(port int64, message []byte) bool {
	if len(message) > r.slotSize-sharedFrameHeader {
		return false
	}
	if r.atomics.Call("load", r.ctrl, sharedUsedOffset).Int() >= r.slots {
		return false
	}
	base := sharedPayloadBase + r.cursor*r.slotSize
	// The payload base is 16-byte aligned and slotSize is a multiple of 4, so
	// the length prefix is 4-byte aligned and a plain write is safe. The frame
	// counter add below publishes the write to the consumer.
	r.words.SetIndex(base/4, len(message))
	if len(message) > 0 {
		dst := r.view.Call("subarray", base+sharedFrameHeader, base+sharedFrameHeader+len(message))
		js.CopyBytesToJS(dst, message)
	}
	r.atomics.Call("add", r.ctrl, sharedUsedOffset, 1)
	r.cursor = (r.cursor + 1) % r.slots
	postSignal(port)
	return true
}

// postSignal wakes the consumer without transferring any payload bytes. The
// number is the request port, which selects the stream's ring on the Dart side.
func postSignal(port int64) {
	// js numeric messages take a float64; request ports are small integers, far
	// below the 2^53 exact-integer range of a JS number.
	js.Global().Call("postMessage", js.ValueOf(float64(port)))
}
