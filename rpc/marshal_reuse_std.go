//go:build !js

package rpc

import (
	"google.golang.org/protobuf/proto"

	"github.com/nosuta/godash/v2/pb"
)

// appendResponse encodes resp into dst and returns it.
//
// MarshalAppend reuses dst's capacity when it is large enough; the generated
// marshal_std_gen.go MarshalVT always allocates.
func appendResponse(dst []byte, resp *pb.Response) ([]byte, error) {
	return proto.MarshalOptions{}.MarshalAppend(dst[:0], resp)
}
