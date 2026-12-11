// Tests for the web worker's framed response decoder.
library;

import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:godash/bridge/response_frame.dart';
import 'package:godash/pb/core.pb.dart';

Uint8List frame(int port, Response response) {
  final body = response.writeToBuffer();
  final out = Uint8List(kResponseHeaderBytes + body.length);
  final view = ByteData.sublistView(out, 0, kResponseHeaderBytes);
  // Mirror the worker's int64 header without setInt64, which dart2js lacks.
  view.setUint32(0, port & 0xFFFFFFFF, Endian.little);
  view.setUint32(4, port ~/ 0x100000000, Endian.little);
  out.setRange(kResponseHeaderBytes, out.length, body);
  return out;
}

void main() {
  test('decodes the port and the response', () {
    final (port, response) = decodeResponseFrame(
      frame(
        42,
        Response(
          rpcResponse: RpcResponse(payload: Uint8List.fromList([1, 2, 3])),
        ),
      ),
    );
    expect(port, 42);
    expect(response.rpcResponse.payload, [1, 2, 3]);
  });

  test('port 0 is the global channel', () {
    final (port, response) = decodeResponseFrame(
      frame(0, Response(push: Push(type: 'tick'))),
    );
    expect(port, 0);
    expect(response.push.type, 'tick');
  });

  test('rejects a frame shorter than the header', () {
    expect(
      () => decodeResponseFrame(Uint8List(kResponseHeaderBytes - 1)),
      throwsArgumentError,
    );
  });
}
