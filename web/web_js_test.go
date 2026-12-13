//go:build js

// Web worker protocol tests. These run the real worker message handling
// (web.onMessage) inside a browser via the wasmbrowsertest harness:
//
//	(cd cmd/go_js_wasm_exec && go build -o /tmp/go_js_wasm_exec .)
//	GOOS=js GOARCH=wasm go test -exec /tmp/go_js_wasm_exec ./web
//
// The Dart side sends a request as [Uint8Array] (plus an optional shared-memory
// descriptor) and every response comes back on the worker's single global
// channel, prefixed with the little-endian request port. A bare number on that
// channel is a shared-ring signal carrying the port.
package web

import (
	"context"
	"encoding/binary"
	"log/slog"
	"os"
	"testing"
	"time"

	"syscall/js"

	"github.com/nosuta/godash/v2/pb"
	"github.com/nosuta/godash/v2/rpc"
)

const jsTestTimeout = 10 * time.Second

// testResponseHeader mirrors rpc.ResponseHeaderBytes.
const testResponseHeader = 8

func TestMain(m *testing.M) {
	slog.SetLogLoggerLevel(slog.LevelError)
	os.Exit(m.Run())
}

// capturePostMessage replaces the worker's global postMessage so tests can see
// the frames the worker posts. Binary frames go to frames; numeric ring signals
// go to signals when it is non-nil.
func capturePostMessage(frames chan []byte, signals chan int64) (release func()) {
	fn := js.FuncOf(func(this js.Value, args []js.Value) any {
		out := args[0]
		if out.Type() == js.TypeNumber {
			if signals != nil {
				signals <- int64(out.Int())
			}
			return nil
		}
		b := make([]byte, out.Get("length").Int())
		js.CopyBytesToGo(b, out)
		frames <- b
		return nil
	})
	orig := js.Global().Get("postMessage")
	js.Global().Set("postMessage", fn)
	return func() {
		js.Global().Set("postMessage", orig)
		fn.Release()
	}
}

// decodeFramed splits a worker frame into its request port and Response.
func decodeFramed(t *testing.T, b []byte) (int64, *pb.Response) {
	t.Helper()
	if len(b) < testResponseHeader {
		t.Fatalf("frame is %d bytes, want at least %d", len(b), testResponseHeader)
	}
	port := int64(binary.LittleEndian.Uint64(b[:testResponseHeader]))
	resp := &pb.Response{}
	if err := resp.UnmarshalVT(b[testResponseHeader:]); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	return port, resp
}

func recvFramed(t *testing.T, ch chan []byte) (int64, *pb.Response) {
	t.Helper()
	select {
	case b := <-ch:
		return decodeFramed(t, b)
	case <-time.After(jsTestTimeout):
		t.Fatal("timed out waiting for worker response")
		return 0, nil
	}
}

func recvResponse(t *testing.T, ch chan []byte) *pb.Response {
	t.Helper()
	_, resp := recvFramed(t, ch)
	return resp
}

// postRequest drives one request through the worker's onMessage handler the
// same way the Dart bridge would: a MessageEvent whose data is [bytes].
func postRequest(t *testing.T, b []byte) {
	t.Helper()
	u8 := js.Global().Get("Uint8Array").New(len(b))
	if len(b) > 0 {
		js.CopyBytesToJS(u8, b)
	}
	data := js.ValueOf([]any{u8})
	ev := js.Global().Get("MessageEvent").New("message", js.ValueOf(map[string]any{"data": data}))
	onMessage(js.Global(), []js.Value{ev})
}

func resetWebHandlers(t *testing.T) {
	t.Helper()
	rpc.SetEntryPoint(nil)
	rpc.SetHandleRPC(nil)
	t.Cleanup(func() {
		rpc.SetEntryPoint(nil)
		rpc.SetHandleRPC(nil)
	})
}

func TestOnMessageBadProtobuf(t *testing.T) {
	resetWebHandlers(t)
	ch := make(chan []byte, 16)
	defer capturePostMessage(ch, nil)()

	postRequest(t, []byte{0xFF, 0xFF, 0xFF})

	port, resp := recvFramed(t, ch)
	if port != 0 {
		t.Fatalf("parse error frame has port %d, want 0", port)
	}
	if resp.GetError() == nil {
		t.Fatalf("expected error response, got %+v", resp)
	}
	if resp.GetError().GetMessage() == "" {
		t.Fatal("error message must not be empty")
	}
}

// A request whose port is readable but whose body is corrupt must fail only
// that call: port 0 would reach the bridge's global (fatal) error path and fail
// every in-flight request.
func TestOnMessageCorruptRequestKeepsPort(t *testing.T) {
	resetWebHandlers(t)
	ch := make(chan []byte, 16)
	defer capturePostMessage(ch, nil)()

	// field 5 (port) varint 301, then field 2 length-delimited claiming 8 bytes
	// with no payload.
	postRequest(t, []byte{0x28, 0xAD, 0x02, 0x12, 0x08})

	port, resp := recvFramed(t, ch)
	if port != 301 {
		t.Fatalf("parse error frame has port %d, want 301", port)
	}
	if resp.GetError() == nil {
		t.Fatalf("expected error response, got %+v", resp)
	}

	// The call must also be closed: dispatch (and its sink.done()) was skipped.
	port, done := recvFramed(t, ch)
	if port != 301 {
		t.Fatalf("done frame has port %d, want 301", port)
	}
	if done.GetDone() == nil {
		t.Fatalf("expected done after the error, got %+v", done)
	}
}

func TestOnMessageRPCEcho(t *testing.T) {
	resetWebHandlers(t)
	rpc.SetHandleRPC(func(ctx context.Context, req *pb.RpcRequest, ch chan<- *pb.Response) {
		if req.GetPath() != "/echo" {
			t.Errorf("unexpected path: %q", req.GetPath())
		}
		ch <- &pb.Response{
			Responses: &pb.Response_RpcResponse{
				RpcResponse: &pb.RpcResponse{Payload: req.GetPayload()},
			},
		}
	})

	ch := make(chan []byte, 16)
	defer capturePostMessage(ch, nil)()

	req := &pb.Request{
		Port:     100,
		Requests: &pb.Request_RpcRequest{RpcRequest: &pb.RpcRequest{Path: "/echo", Payload: []byte("hello web")}},
	}
	b, err := req.MarshalVT()
	if err != nil {
		t.Fatal(err)
	}
	postRequest(t, b)

	port, resp := recvFramed(t, ch)
	if port != 100 {
		t.Fatalf("response port = %d, want 100", port)
	}
	if resp.GetRpcResponse() == nil {
		t.Fatalf("expected rpc_response, got %+v", resp)
	}
	if string(resp.GetRpcResponse().GetPayload()) != "hello web" {
		t.Fatalf("unexpected payload: %q", resp.GetRpcResponse().GetPayload())
	}

	port, done := recvFramed(t, ch)
	if port != 100 {
		t.Fatalf("done port = %d, want 100", port)
	}
	if done.GetDone() == nil {
		t.Fatalf("expected done response after rpc, got %+v", done)
	}
}

func TestOnMessageStreamThenDone(t *testing.T) {
	resetWebHandlers(t)
	const n = 3
	rpc.SetHandleRPC(func(ctx context.Context, req *pb.RpcRequest, ch chan<- *pb.Response) {
		for i := 0; i < n; i++ {
			ch <- &pb.Response{
				Responses: &pb.Response_RpcResponse{
					RpcResponse: &pb.RpcResponse{Payload: []byte{byte(i)}},
				},
			}
		}
	})

	ch := make(chan []byte, 16)
	defer capturePostMessage(ch, nil)()

	req := &pb.Request{
		Port:     101,
		Requests: &pb.Request_RpcRequest{RpcRequest: &pb.RpcRequest{Path: "/stream"}},
	}
	b, err := req.MarshalVT()
	if err != nil {
		t.Fatal(err)
	}
	postRequest(t, b)

	for i := 0; i < n; i++ {
		port, resp := recvFramed(t, ch)
		if port != 101 {
			t.Fatalf("response %d: port = %d, want 101", i, port)
		}
		if resp.GetRpcResponse() == nil {
			t.Fatalf("response %d: expected rpc_response, got %+v", i, resp)
		}
		if got := resp.GetRpcResponse().GetPayload(); len(got) != 1 || got[0] != byte(i) {
			t.Fatalf("response %d out of order: %v", i, got)
		}
	}
	port, done := recvFramed(t, ch)
	if port != 101 {
		t.Fatalf("done port = %d, want 101", port)
	}
	if done.GetDone() == nil {
		t.Fatalf("expected done response after stream, got %+v", done)
	}
}

func TestOnMessageInit(t *testing.T) {
	resetWebHandlers(t)

	var (
		dbPath string
		aek    string
	)
	rpc.SetEntryPoint(func(databasePath, appEncryptionKey string) error {
		dbPath = databasePath
		aek = appEncryptionKey
		return nil
	})

	ch := make(chan []byte, 16)
	defer capturePostMessage(ch, nil)()

	req := &pb.Request{
		Port: 102,
		Requests: &pb.Request_Init{Init: &pb.Init{
			PushPort:         1234,
			SupportDir:       "/support",
			AppEncryptionKey: "web-key",
		}},
	}
	b, err := req.MarshalVT()
	if err != nil {
		t.Fatal(err)
	}
	postRequest(t, b)

	// A successful init produces no responses other than the final Done.
	port, done := recvFramed(t, ch)
	if port != 102 {
		t.Fatalf("done port = %d, want 102", port)
	}
	if done.GetDone() == nil {
		t.Fatalf("expected done response after init, got %+v", done)
	}
	if dbPath != "/support/database.db" {
		t.Fatalf("unexpected databasePath: %q", dbPath)
	}
	if aek != "web-key" {
		t.Fatalf("unexpected appEncryptionKey: %q", aek)
	}
}

func TestOnMessageNonMessageEvent(t *testing.T) {
	resetWebHandlers(t)
	ch := make(chan []byte, 16)
	defer capturePostMessage(ch, nil)()

	// A plain object (not a MessageEvent) must be ignored: no panic, no
	// responses.
	notEvent := js.Global().Get("Object").New()
	onMessage(js.Global(), []js.Value{notEvent})

	select {
	case b := <-ch:
		t.Fatalf("expected no response, got %x", b)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestWebPusherPostsResponseEnvelope(t *testing.T) {
	posted := make(chan []byte, 16)
	defer capturePostMessage(posted, nil)()

	err := webPusher(&pb.Push{Type: "tick", Payload: []byte("p")}, 7)
	if err != nil {
		t.Fatalf("webPusher failed: %v", err)
	}
	select {
	case b := <-posted:
		port, resp := decodeFramed(t, b)
		if port != 0 {
			t.Fatalf("push frame has port %d, want 0", port)
		}
		if resp.GetPush() == nil {
			t.Fatalf("expected push response, got %+v", resp)
		}
		if resp.GetPush().GetType() != "tick" || string(resp.GetPush().GetPayload()) != "p" {
			t.Fatalf("unexpected push: %+v", resp.GetPush())
		}
	case <-time.After(jsTestTimeout):
		t.Fatal("webPusher did not post")
	}
}
