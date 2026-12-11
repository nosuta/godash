//go:build js

package rpc

import (
	"encoding/binary"

	"github.com/nosuta/godash/v2/pb"
)

// appendResponse writes a framed response into dst and returns it.
//
// Layout: ResponseHeaderBytes of little-endian port, then the encoded
// Response. Reusing dst avoids the per-response allocation and the GC pressure
// it causes on wasm. The caller must only reuse dst after the sink has consumed
// the bytes (copied them out).
func appendResponse(dst []byte, port int64, resp *pb.Response) ([]byte, error) {
	size := resp.SizeVT()
	total := ResponseHeaderBytes + size
	if cap(dst) < total {
		dst = make([]byte, total)
	} else {
		dst = dst[:total]
	}
	binary.LittleEndian.PutUint64(dst[:ResponseHeaderBytes], uint64(port))
	// MarshalToSizedBufferVT writes backwards from len(dst), so the response
	// region must already be exactly the size from SizeVT.
	n, err := resp.MarshalToSizedBufferVT(dst[ResponseHeaderBytes:])
	return dst[:ResponseHeaderBytes+n], err
}
