//go:build !js

package rpc

import (
	"encoding/binary"

	"google.golang.org/protobuf/proto"

	"github.com/nosuta/godash/v2/pb"
)

// appendResponse writes a framed response into dst and returns it.
//
// Layout: ResponseHeaderBytes of little-endian port, then the encoded
// Response. MarshalAppend reuses dst's capacity when it is large enough;
// marshal_std_gen.go's MarshalVT always allocates.
func appendResponse(dst []byte, port int64, resp *pb.Response) ([]byte, error) {
	if cap(dst) < ResponseHeaderBytes {
		dst = make([]byte, ResponseHeaderBytes)
	} else {
		dst = dst[:ResponseHeaderBytes]
	}
	b, err := proto.MarshalOptions{}.MarshalAppend(dst, resp)
	if err != nil {
		return nil, err
	}
	binary.LittleEndian.PutUint64(b[:ResponseHeaderBytes], uint64(port))
	return b, nil
}
