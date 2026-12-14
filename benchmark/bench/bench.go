// Package bench provides the shared EchoService-style handlers used by the
// latency benchmark harness (benchmark/).
//
// The echo semantics mirror the template EchoServer.Echo at the envelope
// level: the RpcRequest payload is returned unchanged as an RpcResponse.
package bench

import (
	"context"
	"log/slog"

	"github.com/nosuta/godash/v2/pb"
	"github.com/nosuta/godash/v2/rpc"
)

// EchoPath is the unary echo RPC path handled by the benchmark.
const EchoPath = "/bench.EchoService/Echo"

// StreamPath is a streaming RPC used by the web latency harness. The request
// payload is a single byte: the number of items to emit.
const StreamPath = "/bench.EchoService/Stream"

// Install wires the benchmark entry point and RPC dispatch into the rpc
// package. Call it before the first request arrives (package init). It also
// silences per-request info logging so it does not distort the numbers.
func Install() {
	slog.SetLogLoggerLevel(slog.LevelError)
	rpc.SetEntryPoint(func(databasePath, appEncryptionKey string) error {
		_ = databasePath
		_ = appEncryptionKey
		return nil
	})
	rpc.SetHandleRPC(handleRPC)
}

func handleRPC(_ context.Context, req *pb.RpcRequest, ch chan<- *pb.Response) {
	switch req.GetPath() {
	case EchoPath:
		ch <- &pb.Response{
			Responses: &pb.Response_RpcResponse{
				RpcResponse: &pb.RpcResponse{Payload: req.GetPayload()},
			},
		}
	case StreamPath:
		count := 0
		if len(req.GetPayload()) > 0 {
			count = int(req.GetPayload()[0])
		}
		for i := 0; i < count; i++ {
			ch <- &pb.Response{
				Responses: &pb.Response_RpcResponse{
					RpcResponse: &pb.RpcResponse{Payload: []byte{byte(i)}},
				},
			}
		}
	default:
		ch <- &pb.Response{
			Responses: &pb.Response_Error{
				Error: &pb.Error{Code: 404, Message: "RPC path not found"},
			},
		}
	}
}
