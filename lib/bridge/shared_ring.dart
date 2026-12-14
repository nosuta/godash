// Code as template. DO NOT EDIT.

import 'dart:typed_data';

/// Bytes reserved for the shared ring control region. Must match
/// `sharedPayloadBase` in `web/shared.go`; `test/bridge/ring_layout_test.dart`
/// checks both against `web/shared_ring_layout.json`.
const int kSharedRingControlBytes = 16;

/// Offset of the atomic unread-frame counter inside the control region. Must
/// match `sharedUsedOffset` in `web/shared.go`.
const int kSharedRingUsedOffset = 0;

/// Bytes of length prefix in front of every frame. Must match
/// `sharedFrameHeader` in `web/shared.go`.
const int kSharedRingFrameHeader = 4;

/// Backing storage for a [SharedRingReader]: an atomically-managed frame
/// counter plus byte-addressable shared memory.
///
/// The web implementation wraps a `SharedArrayBuffer`; tests use an in-memory
/// fake, which keeps the ring arithmetic unit-testable without a browser.
abstract interface class SharedRingMemory {
  /// Atomically loads the number of frames the consumer has not read yet.
  int loadUsed();

  /// Atomically decrements the unread frame count by one.
  void consume();

  /// Reads the little-endian int32 frame length at [byteOffset].
  int readInt32(int byteOffset);

  /// Returns [length] bytes starting at [byteOffset].
  ///
  /// The result may be a view that aliases shared memory: it is only valid
  /// until the frame's slot is released with [consume]. Copy it if it must
  /// outlive that point.
  Uint8List readBytes(int byteOffset, int length);
}

/// Reads messages published by the Go worker into a
/// single-producer/single-consumer shared ring.
///
/// A slot holds an encoded `pb.Response` (the request port is its
/// `request_port` field, see `rpc.CallSink`). The producer (Go) owns the write
/// cursor and the consumer (Dart) owns the read cursor, so the only shared
/// state is the atomic frame count. Frames too large for a slot, and frames
/// published while the ring is full, fall back to the binary envelope on the
/// same channel; the worker emits exactly one message per frame, in order, so
/// draining only on numeric signals preserves ordering with those fallbacks.
class SharedRingReader {
  SharedRingReader({
    required this.memory,
    required this.slots,
    required this.slotBytes,
    this.payloadBase = kSharedRingControlBytes,
  })  : assert(slots > 0),
        assert(slotBytes > kSharedRingFrameHeader),
        assert(payloadBase % 4 == 0);

  final SharedRingMemory memory;
  final int slots;
  final int slotBytes;
  final int payloadBase;

  int _readCursor = 0;

  /// Drains all frames currently published, delivering each frame to [onFrame]
  /// before its slot is released back to the producer.
  ///
  /// This is the hot path: [onFrame] must consume (parse or copy) the frame
  /// because the returned bytes may be a view over shared memory, and
  /// [memory.consume] allows the worker to overwrite the slot immediately
  /// afterwards. Parsing a protobuf response inside [onFrame] is safe because
  /// the generated parser copies byte fields into Dart-owned memory.
  void drainEach(void Function(Uint8List frame) onFrame) {
    final pending = memory.loadUsed();
    for (var i = 0; i < pending; i++) {
      final base = payloadBase + _readCursor * slotBytes;
      final length = memory.readInt32(base);
      try {
        onFrame(memory.readBytes(base + kSharedRingFrameHeader, length));
      } finally {
        _readCursor = (_readCursor + 1) % slots;
        memory.consume();
      }
    }
  }
}
