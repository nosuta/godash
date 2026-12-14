package web

import (
	"encoding/json"
	"os"
	"testing"
)

// TestSharedRingLayoutMatchesDart guards the one part of the shared-memory ring
// that is defined twice: the layout constants here and in
// lib/bridge/shared_ring.dart. Both sides read shared_ring_layout.json, so a
// change to one language alone fails a test instead of corrupting the ring at
// runtime.
func TestSharedRingLayoutMatchesDart(t *testing.T) {
	b, err := os.ReadFile("shared_ring_layout.json")
	if err != nil {
		t.Fatalf("read shared_ring_layout.json: %v", err)
	}
	var layout struct {
		ControlBytes     int `json:"controlBytes"`
		UsedOffset       int `json:"usedOffset"`
		FrameHeaderBytes int `json:"frameHeaderBytes"`
	}
	if err := json.Unmarshal(b, &layout); err != nil {
		t.Fatalf("parse shared_ring_layout.json: %v", err)
	}
	if layout.ControlBytes != sharedPayloadBase {
		t.Errorf("controlBytes = %d, want sharedPayloadBase %d", layout.ControlBytes, sharedPayloadBase)
	}
	if layout.UsedOffset != sharedUsedOffset {
		t.Errorf("usedOffset = %d, want sharedUsedOffset %d", layout.UsedOffset, sharedUsedOffset)
	}
	if layout.FrameHeaderBytes != sharedFrameHeader {
		t.Errorf("frameHeaderBytes = %d, want sharedFrameHeader %d", layout.FrameHeaderBytes, sharedFrameHeader)
	}
}
