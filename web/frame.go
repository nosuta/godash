//go:build js

package web

import (
	"github.com/nosuta/godash/v2/pb"
)

// doneMessage encodes a Done response carrying port.
//
// rpc.CallSink stamps Response.request_port on every handler response; the
// worker stamps it on the frames it builds itself (Done and errors) so the
// bridge can route each message from its single global channel.
func doneMessage(port int64) []byte {
	b, err := (&pb.Response{
		RequestPort: port,
		Responses:   &pb.Response_Done{Done: &pb.Done{}},
	}).MarshalVT()
	if err != nil {
		panic(err)
	}
	return b
}
