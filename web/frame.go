//go:build js

package web

import (
	"encoding/binary"

	"github.com/nosuta/godash/v2/pb"
	"github.com/nosuta/godash/v2/rpc"
)

// responseFrameHeader is the little-endian int64 port prefix on every binary
// worker->Dart message. It must match the Dart bridge's kResponseHeaderBytes.
const responseFrameHeader = rpc.ResponseHeaderBytes

// frameResponse prefixes message with port. CallSink already produces framed
// responses, so this is used for the frames the worker builds itself (Done and
// errors) and for pushes (port 0).
func frameResponse(port int64, message []byte) []byte {
	out := make([]byte, responseFrameHeader+len(message))
	binary.LittleEndian.PutUint64(out[:responseFrameHeader], uint64(port))
	copy(out[responseFrameHeader:], message)
	return out
}

// doneMessage encodes an unframed Done response.
func doneMessage() []byte {
	b, err := (&pb.Response{
		Responses: &pb.Response_Done{Done: &pb.Done{}},
	}).MarshalVT()
	if err != nil {
		panic(err)
	}
	return b
}
