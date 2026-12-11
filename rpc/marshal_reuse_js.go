//go:build js

package rpc

import "github.com/nosuta/godash/v2/pb"

// appendResponse appends the encoded response to dst, reusing dst's capacity
// when it is large enough.
//
// The wasm (web) worker uses the protoc-gen-go-lite API: MarshalVT allocates a
// fresh slice per response, and on wasm that allocation churn turns into GC
// cycles that cost more than the serialization itself. SizeVT + MarshalToVT
// into a per-request scratch buffer avoids it. The caller must only reuse dst
// after the sink has consumed the bytes (copied them out).
func appendResponse(dst []byte, resp *pb.Response) ([]byte, error) {
	size := resp.SizeVT()
	if cap(dst) < size {
		dst = make([]byte, size)
	} else {
		dst = dst[:size]
	}
	// MarshalToSizedBufferVT writes backwards from len(dst), so the buffer must
	// already be exactly the size from SizeVT.
	n, err := resp.MarshalToSizedBufferVT(dst)
	return dst[:n], err
}
