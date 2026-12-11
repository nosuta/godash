//go:build !js

package rpc

import (
	"google.golang.org/protobuf/proto"

	"github.com/nosuta/godash/v2/pb"
)

// appendResponse appends the encoded response to dst, reusing dst's capacity
// when it is large enough.
//
// The envelope types' MarshalVT (marshal_std_gen.go) calls proto.Marshal, which
// always allocates. MarshalAppend reuses the caller's buffer instead.
func appendResponse(dst []byte, resp *pb.Response) ([]byte, error) {
	return proto.MarshalOptions{}.MarshalAppend(dst, resp)
}
