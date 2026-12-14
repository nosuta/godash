// Guards the shared-memory ring layout against a one-sided change.
//
// The Go worker and the Dart reader define the layout independently. Both read
// web/shared_ring_layout.json, so changing one side without the other fails a
// test (see web/ring_layout_test.go for the Go half).
library;

import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:godash/bridge/shared_ring.dart';

void main() {
  test('shared ring layout matches the Go worker', () {
    final file = File('web/shared_ring_layout.json');
    final layout = jsonDecode(file.readAsStringSync()) as Map<String, dynamic>;
    expect(layout['controlBytes'], kSharedRingControlBytes);
    expect(layout['usedOffset'], kSharedRingUsedOffset);
    expect(layout['frameHeaderBytes'], kSharedRingFrameHeader);
  });
}
