//go:build js

package rpc

import (
	"github.com/nosuta/godash/v2/pb"
)

// appendResponse encodes resp into dst and returns it.
//
// Reusing dst avoids the per-response allocation and the GC pressure it causes
// on wasm. The caller must only reuse dst after the sink has consumed the
// bytes (copied them out).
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
