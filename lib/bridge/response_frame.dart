// Code as template. DO NOT EDIT.

import 'dart:typed_data';

import 'package:godash/pb/core.pb.dart';

/// Size of the little-endian int64 request-port prefix on every binary
/// worker->Dart message. Must match `rpc.ResponseHeaderBytes` and
/// `web/frame.go`'s `responseFrameHeader`.
const int kResponseHeaderBytes = 8;

/// Splits one framed worker response into its request port and [Response].
///
/// The web worker posts every response on a single global channel. Each binary
/// frame is `[int64 LE port][Response]`, so the bridge can route unary
/// completions and stream frames by port instead of creating a `MessageChannel`
/// per call. A port of 0 denotes a global message (startup Done, push, or a
/// parse error).
///
/// Throws [ArgumentError] when the frame is shorter than the header.
(int port, Response response) decodeResponseFrame(Uint8List frame) {
  if (frame.length < kResponseHeaderBytes) {
    throw ArgumentError.value(
      frame.length,
      'frame.length',
      'shorter than the $kResponseHeaderBytes-byte response header',
    );
  }
  final header = ByteData.sublistView(frame, 0, kResponseHeaderBytes);
  // dart2js has no 64-bit ByteData accessor ("Int64 accessor not supported by
  // dart2js"), so reassemble the little-endian int64 port from its two 32-bit
  // halves. Request ports are small and stay well inside the 2^53 safe-integer
  // range of a JS number.
  final lo = header.getUint32(0, Endian.little);
  final hi = header.getUint32(4, Endian.little);
  final port = hi * 0x100000000 + lo;
  final payload = Uint8List.sublistView(frame, kResponseHeaderBytes);
  return (port, Response.fromBuffer(payload));
}
