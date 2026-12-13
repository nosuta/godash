package rpc

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nosuta/godash/v2/pb"
	"github.com/nosuta/godash/v2/pusher"
)

// slowRPCWarnAfter is how long a request may be in flight before the watchdog
// reports it. A frontend awaiting such a request appears frozen, so surfacing
// the port/path is what lets a live hang be identified without a profiler.
const slowRPCWarnAfter = 10 * time.Second

// slowRPCWarnInterval is the watchdog's scan period.
const slowRPCWarnInterval = 5 * time.Second

// inflightRequest records one in-flight request so it can be timed and reported.
type inflightRequest struct {
	kind  string
	path  string
	start time.Time
}

var instance *rpc

type rpc struct {
	mu             sync.Mutex
	nativePushPort int64
	pusher         pusher.Pusher
	cancels        map[int64]context.CancelFunc
	// reversePending holds pending Go->Dart->Go ReverseService calls keyed by reverse_port.
	reversePending map[int64]chan []byte
	reverseMu      sync.Mutex
	reverseID      int64
	// flowGates holds per-stream credit gates keyed by the stream port.
	flowGates map[int64]*FlowGate
	// pendingFlowCredits holds credit grants that arrived before the stream's
	// gate was registered, keyed by stream port.
	pendingFlowCredits map[int64]int
	flowMu             sync.Mutex
	// inflight tracks in-flight requests (keyed by port) for the completion
	// timing log and the slow-RPC watchdog. Guarded by mu.
	inflight map[int64]inflightRequest
	// warnedSlow marks ports the watchdog already reported, so a stalled request
	// is logged once rather than every tick. Guarded by mu.
	warnedSlow map[int64]bool
}

func RPC() *rpc {
	if instance != nil {
		return instance
	}
	instance = &rpc{
		cancels:            make(map[int64]context.CancelFunc, 0),
		reversePending:     make(map[int64]chan []byte),
		flowGates:          make(map[int64]*FlowGate),
		pendingFlowCredits: make(map[int64]int),
		inflight:           make(map[int64]inflightRequest),
		warnedSlow:         make(map[int64]bool),
	}
	pb.SetReverseCallFn(instance.ReverseCall)
	pb.SetPushFn(instance.Push)
	go instance.watchSlowRPCs()
	return instance
}

// watchSlowRPCs reports requests that stay in flight past slowRPCWarnAfter. A
// frontend that awaits such a request cannot recover on its own, so a WARN
// naming the port, kind and path is the diagnostic that identifies the hang.
// It runs at WARN level, so it stays visible in release builds.
func (r *rpc) watchSlowRPCs() {
	ticker := time.NewTicker(slowRPCWarnInterval)
	defer ticker.Stop()
	for range ticker.C {
		now := time.Now()
		type slow struct {
			port int64
			info inflightRequest
		}
		var report []slow
		r.mu.Lock()
		for port, info := range r.inflight {
			if now.Sub(info.start) < slowRPCWarnAfter || r.warnedSlow[port] {
				continue
			}
			// A streaming RPC is long-lived by design (Call drops its unary
			// deadline), so it is expected to stay in flight forever and is
			// never "slow". Only unary requests that should have completed are
			// reported, so a real hang is not buried under live subscriptions.
			if IsStreamingPath(info.path) {
				continue
			}
			r.warnedSlow[port] = true
			report = append(report, slow{port: port, info: info})
		}
		r.mu.Unlock()
		for _, s := range report {
			slog.Warn("RPC slow",
				"port", s.port,
				"kind", s.info.kind,
				"path", s.info.path,
				"elapsed", now.Sub(s.info.start).Round(time.Second).String(),
			)
		}
	}
}

// entryPoint is called during the Init request to initialize the application layer.
// It is set by the application via SetEntryPoint.
var entryPoint func(string, string) error

// SetEntryPoint registers the application initialization function.
// It receives the database path and the app encryption key.
func SetEntryPoint(fn func(string, string) error) {
	entryPoint = fn
}

// handleRPC dispatches RPC requests to the application service handlers.
// It is set by the application via SetHandleRPC.
var handleRPC func(context.Context, *pb.RpcRequest, chan<- *pb.Response)

// SetHandleRPC registers the application RPC dispatcher.
func SetHandleRPC(fn func(context.Context, *pb.RpcRequest, chan<- *pb.Response)) {
	handleRPC = fn
}

// Pusher returns the global RPC pusher, which sends pb.Push to the bridge.
// It is safe to call after Init has set the underlying pusher via SetPusher.
func Pusher() pusher.Pusher {
	return RPC().Push
}

// streamingPaths holds the RPC paths whose handlers are long-lived server
// streams. A stream must not inherit the caller's short unary deadline, or it
// is cancelled mid-stream (GUI-34). Applications register their streaming
// method paths via RegisterStreamingPath.
var streamingPaths sync.Map // path string -> struct{}

// RegisterStreamingPath marks an RPC path as a long-lived server stream. Call it
// during application initialisation, before the stream is requested.
func RegisterStreamingPath(path string) {
	streamingPaths.Store(path, struct{}{})
}

// IsStreamingPath reports whether path was registered as a long-lived stream.
func IsStreamingPath(path string) bool {
	_, ok := streamingPaths.Load(path)
	return ok
}

func (r *rpc) SetPusher(p func(*pb.Push, int64) error) {
	r.mu.Lock()
	r.pusher = func(push *pb.Push) error {
		return p(push, r.nativePushPort)
	}
	r.mu.Unlock()
}

// Push, [pusher.Pusher] compatible
func (r *rpc) Push(push *pb.Push) error {
	if r.pusher == nil {
		return fmt.Errorf("pusher is nil")
	}
	return r.pusher(push)
}

func (r *rpc) Call(ctx context.Context, req *pb.Request) chan []byte {
	ch := make(chan []byte)

	select {
	case <-ctx.Done():
		close(ch)
		return ch
	default:
	}

	go func() {
		_ = r.dispatch(ctx, req, func(resp *pb.Response) error {
			b, err := resp.MarshalVT()
			if err != nil {
				// Skip a response that cannot be encoded instead of ending the
				// whole stream, matching the pre-CallSink behaviour.
				slog.Error("failed to marshal RPC response", "error", err.Error())
				return nil
			}
			ch <- b
			return nil
		})
		close(ch)
	}()

	return ch
}

// CallSink is the synchronous-sink variant of Call. It runs the request on the
// calling goroutine, invokes sink for each encoded response, and returns when
// the handler finishes (or the sink reports an error).
//
// Each buffer begins with ResponseHeaderBytes of little-endian port followed by
// the encoded Response (see frame.go). sink must consume the bytes before
// returning: CallSink reuses one marshal buffer across the responses of a
// request, which avoids the per-response allocation and the GC pressure it
// causes on wasm. Copying the bytes (a ring write or postMessage) is enough.
func (r *rpc) CallSink(ctx context.Context, req *pb.Request, sink func([]byte) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	port := req.Port
	var scratch []byte
	return r.dispatch(ctx, req, func(resp *pb.Response) error {
		var err error
		scratch, err = appendResponse(scratch[:0], port, resp)
		if err != nil {
			// Skip an unencodable response; the next one can still reuse the
			// scratch buffer.
			slog.Error("failed to marshal RPC response", "error", err.Error())
			return nil
		}
		return sink(scratch)
	})
}

func (r *rpc) dispatch(ctx context.Context, req *pb.Request, emit func(*pb.Response) error) error {
	// Streams are long-lived by design: drop the caller's unary deadline so
	// the 10s timeout used by the async envelope cannot kill a subscription
	// mid-stream. Cancellation still works through Cancel/ctx.
	base := ctx
	if rr := req.GetRpcRequest(); rr != nil && IsStreamingPath(rr.Path) {
		base = context.WithoutCancel(ctx)
	}
	kind, path := requestMeta(req)
	// Long-lived streams would pin the label on their own path, so only
	// request/response work is attributed.
	if !IsStreamingPath(path) {
		observeRequest(kind, path)
	}
	info := inflightRequest{kind: kind, path: path, start: time.Now()}
	r.mu.Lock()
	ctx, r.cancels[req.Port] = context.WithCancel(base)
	r.inflight[req.Port] = info
	r.mu.Unlock()
	defer func() {
		var remained []int64
		r.mu.Lock()
		if cancel, ok := r.cancels[req.Port]; ok {
			cancel()
			delete(r.cancels, req.Port)
		}
		delete(r.inflight, req.Port)
		delete(r.warnedSlow, req.Port)
		for k := range r.cancels {
			remained = append(remained, k)
		}
		r.mu.Unlock()
		slog.Debug("remained ports in cancels", "list", remained)
		slog.Debug("RPC done",
			"port", req.Port,
			"kind", info.kind,
			"path", info.path,
			"ms", time.Since(info.start).Milliseconds(),
		)
	}()

	slog.Debug("RPC handle request", "port", req.Port)

	sendErr := func(err error, code int32) {
		_ = emit(errorResponse(err, code))
	}

	switch v := req.Requests.(type) {
	case *pb.Request_Cancel:
		slog.Debug("request: cancel")
		targetPort := req.GetCancel().Port
		r.mu.Lock()
		if cancel, ok := r.cancels[targetPort]; ok {
			cancel()
			delete(r.cancels, targetPort)
		}
		r.mu.Unlock()
	case *pb.Request_Init:
		slog.Debug("request: init")
		r.nativePushPort = v.Init.GetPushPort()
		aek := v.Init.GetAppEncryptionKey()
		databasePath := "/database.db"
		supportDir := v.Init.GetSupportDir()
		if supportDir != "" {
			databasePath = supportDir + databasePath
		}
		slog.Debug("databasePath", "path", databasePath)
		if entryPoint == nil {
			sendErr(fmt.Errorf("entry point not set"), 500)
			break
		}
		if err := entryPoint(databasePath, aek); err != nil {
			sendErr(err, 500)
		}
	case *pb.Request_RpcRequest:
		slog.Debug("request: rpc", "path", v.RpcRequest.Path)
		// Reserved control path: the Dart block-backpressure strategy
		// grants producer credits here. Never reaches the dispatcher.
		if v.RpcRequest.Path == FlowCreditPath {
			r.receiveFlowCredit(v.RpcRequest.Payload)
			break
		}
		if handleRPC == nil {
			sendErr(fmt.Errorf("RPC handler not set"), 500)
			break
		}
		gate := newFlowGate()
		r.registerFlowGate(req.Port, gate)
		rpcCtx := withFlowGate(ctx, gate)
		// A small buffer lets the handler produce the next frame while the
		// relay marshals and hands the previous one to the sink. The measured
		// win is ~6-18% on short web streams; it is bounded so a stalled
		// consumer cannot let the handler run arbitrarily far ahead.
		rpcCh := make(chan *pb.Response, 8)
		go func() {
			handleRPC(rpcCtx, v.RpcRequest, rpcCh)
			close(rpcCh)
		}()
		var emitErr error
		for resp := range rpcCh {
			if err := emit(resp); err != nil {
				slog.Error("failed to emit RPC response", "port", req.Port, "error", err.Error())
				emitErr = err
				// The handler may still be producing; drain it so it cannot
				// block forever now that dispatch is returning.
				go func() {
					for range rpcCh {
					}
				}()
				break
			}
		}
		r.unregisterFlowGate(req.Port, gate)
		if emitErr != nil {
			return emitErr
		}
	case *pb.Request_ReverseResponse:
		slog.Debug("request: reverse_response", "port", v.ReverseResponse.ReversePort)
		r.receiveReverseResponse(v.ReverseResponse.ReversePort, v.ReverseResponse.Payload)
	default:
		err := fmt.Errorf("unsupported request: %T", v)
		sendErr(err, 500)
	}
	return nil
}

// requestObserver is an optional hook a frontend installs to attribute work to
// the request being dispatched. Web heap diagnostics use it to label a memory
// peak with the RPC path that was active. It must never block.
var requestObserver atomic.Pointer[func(kind, path string)]

// SetRequestObserver installs a callback run at the start of dispatch for every
// request. Passing nil removes it.
func SetRequestObserver(fn func(kind, path string)) {
	if fn == nil {
		requestObserver.Store(nil)
		return
	}
	requestObserver.Store(&fn)
}

func observeRequest(kind, path string) {
	if fn := requestObserver.Load(); fn != nil {
		(*fn)(kind, path)
	}
}

// requestMeta labels a request for the completion timing log and the slow-RPC
// watchdog: the RPC path when there is one, else the envelope kind.
func requestMeta(req *pb.Request) (kind, path string) {
	switch v := req.Requests.(type) {
	case *pb.Request_RpcRequest:
		return "rpc", v.RpcRequest.Path
	case *pb.Request_Init:
		return "init", ""
	case *pb.Request_Cancel:
		return "cancel", ""
	case *pb.Request_ReverseResponse:
		return "reverse_response", ""
	default:
		return "unknown", ""
	}
}

// errorResponse builds an error response message. Error responses are not on
// the hot path, so the caller may allocate normally.
func errorResponse(err error, code int32) *pb.Response {
	message := ""
	if err != nil {
		message = err.Error()
	}
	return &pb.Response{
		Responses: &pb.Response_Error{
			Error: &pb.Error{
				Code:    code,
				Message: message,
			},
		},
	}
}

// ReverseCall sends a Push to Dart with a reverse_port set, then blocks until
// Dart replies via a ReverseResponse request or ctx is cancelled.
// Used by generated ReverseService client code.
func (r *rpc) ReverseCall(ctx context.Context, push *pb.Push) ([]byte, error) {
	r.reverseMu.Lock()
	r.reverseID++
	reversePort := r.reverseID
	ch := make(chan []byte, 1)
	r.reversePending[reversePort] = ch
	r.reverseMu.Unlock()

	push.ReversePort = reversePort
	if err := r.Push(push); err != nil {
		r.reverseMu.Lock()
		delete(r.reversePending, reversePort)
		r.reverseMu.Unlock()
		return nil, fmt.Errorf("ReverseCall: push failed: %w", err)
	}

	select {
	case <-ctx.Done():
		r.reverseMu.Lock()
		delete(r.reversePending, reversePort)
		r.reverseMu.Unlock()
		return nil, ctx.Err()
	case payload := <-ch:
		return payload, nil
	}
}

// receiveReverseResponse is called when Dart sends a ReverseResponse back to Go.
func (r *rpc) receiveReverseResponse(port int64, payload []byte) {
	r.reverseMu.Lock()
	ch, ok := r.reversePending[port]
	if ok {
		delete(r.reversePending, port)
	}
	r.reverseMu.Unlock()

	if !ok {
		slog.Warn("receiveReverseResponse: unknown port", "port", port)
		return
	}
	ch <- payload
}
