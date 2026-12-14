package web

// Shared-memory ring layout (mirrored by lib/bridge/shared_ring.dart):
//
//	offset 0             int32  atomically-managed count of unread frames
//	offset 16 + i*slot   int32  little-endian frame length, then payload
//
// A frame written to the ring is signalled with a bare numeric postMessage on
// the worker's global channel, carrying the request port. Frames that do not
// fit (or a full ring) fall back to the binary envelope, so the consumer never
// observes reordering: the worker emits exactly one message per frame, in
// order, and the consumer only drains a ring on numeric signals.
//
// The values are also recorded in web/shared_ring_layout.json, which
// web/ring_layout_test.go and test/bridge/ring_layout_test.dart both read.
// Keeping them in one language-neutral file is what catches a one-sided change
// (the Go writer and the Dart reader are separate test harnesses otherwise).
const (
	sharedUsedOffset  = 0
	sharedPayloadBase = 16
	sharedFrameHeader = 4
)
