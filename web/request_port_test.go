package web

import (
	"testing"

	"github.com/nosuta/godash/v2/pb"
)

// The request-port scan is the only part of package web that is not JS-only, so
// it is testable natively (the rest of the package is behind `//go:build js`).

func TestPeekPortFromValidRequest(t *testing.T) {
	req := &pb.Request{
		Port: 300,
		Requests: &pb.Request_RpcRequest{
			RpcRequest: &pb.RpcRequest{Path: "/concord.Concord/GetState"},
		},
	}
	b, err := req.MarshalVT()
	if err != nil {
		t.Fatal(err)
	}
	port, ok := peekPort(b)
	if !ok || port != 300 {
		t.Fatalf("peekPort = (%d, %v), want (300, true)", port, ok)
	}
}

func TestPeekPortAfterCorruptBody(t *testing.T) {
	// field 5 (port) varint 301, then field 2 length-delimited claiming 8 bytes
	// with no payload: UnmarshalVT fails, the port is still readable.
	raw := []byte{0x28, 0xAD, 0x02, 0x12, 0x08}
	var req pb.Request
	if err := req.UnmarshalVT(raw); err == nil {
		t.Fatal("UnmarshalVT accepted a truncated request; test premise is wrong")
	}
	port, ok := peekPort(raw)
	if !ok || port != 301 {
		t.Fatalf("peekPort = (%d, %v), want (301, true)", port, ok)
	}
}

func TestPeekPortRejectsUnattributableFrames(t *testing.T) {
	cases := map[string][]byte{
		"empty":              nil,
		"garbage":            {0xFF, 0xFF, 0xFF},
		"port zero":          {0x28, 0x00},
		"truncated port":     {0x28, 0xAC},
		"field zero":         {0x00},
		"port overflow":      {0x28, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x01},
		"truncated fixed64":  {0x09, 0x01, 0x02},
		"truncated fixed32":  {0x0D, 0x01},
		"truncated body len": {0x12, 0xFF},
	}
	for name, raw := range cases {
		if port, ok := peekPort(raw); ok {
			t.Errorf("%s: peekPort = (%d, true), want ok=false", name, port)
		}
	}
}

func TestPeekPortSkipsUnknownFields(t *testing.T) {
	// A fixed64 (field 1, wire 1), a length-delimited (field 3, wire 2) and a
	// fixed32 (field 6, wire 5) before the port, to prove the skip logic.
	raw := []byte{
		0x09, 1, 2, 3, 4, 5, 6, 7, 8, // field 1 fixed64
		0x1A, 0x03, 0xAA, 0xBB, 0xCC, // field 3 length-delimited
		0x35, 1, 2, 3, 4, // field 6 fixed32
		0x28, 0x2A, // field 5 (port) varint 42
	}
	port, ok := peekPort(raw)
	if !ok || port != 42 {
		t.Fatalf("peekPort = (%d, %v), want (42, true)", port, ok)
	}
}
