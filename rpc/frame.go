package rpc

// ResponseHeaderBytes is the size of the little-endian int64 port prefix that
// CallSink writes in front of every encoded Response.
//
// CallSink is the web worker's response path: the worker posts every response
// on one global channel and the bridge routes it by port, so the port travels
// with the frame. Keeping the header in the same buffer avoids an extra
// allocation/copy on the worker. Call (the channel API) does not add it.
//
// The Dart bridge's kResponseHeaderBytes and web/shared.go's
// responseFrameHeader must match this value.
const ResponseHeaderBytes = 8
