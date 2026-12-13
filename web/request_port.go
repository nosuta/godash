package web

import (
	"encoding/binary"
	"math"
)

// requestPortField is the protobuf field number of Request.port
// (proto/core.proto). It is duplicated here because peekPort has to read the
// port straight from bytes that failed to decode.
const requestPortField = 5

// peekPort recovers Request.port from raw request bytes without decoding the
// rest of the message.
//
// It exists for the UnmarshalVT failure path: the bridge mints a small positive
// port for every request and waits on that port, so a frame it cannot decode
// should still fail just that call. Reporting on port 0 instead would reach the
// bridge's global error path, which treats it as worker death and fails every
// in-flight request.
//
// The scan walks top-level fields and skips the ones it does not know, so a
// corrupt body after the port does not hide it. It is deliberately forgiving: a
// truncated or misaligned field only costs the attribution (ok=false, which
// keeps the global report for a genuinely unattributable frame), never a panic.
func peekPort(message []byte) (port int64, ok bool) {
	for len(message) > 0 {
		tag, n := binary.Uvarint(message)
		if n <= 0 {
			return 0, false
		}
		message = message[n:]
		field := tag >> 3
		if field == 0 {
			return 0, false
		}
		switch tag & 7 {
		case 0: // varint
			v, n := binary.Uvarint(message)
			if n <= 0 {
				return 0, false
			}
			if field == requestPortField {
				return int64(v), v > 0 && v <= math.MaxInt64
			}
			message = message[n:]
		case 1: // fixed64
			if len(message) < 8 {
				return 0, false
			}
			message = message[8:]
		case 2: // length-delimited
			l, n := binary.Uvarint(message)
			if n <= 0 || l > uint64(len(message)-n) {
				return 0, false
			}
			message = message[n+int(l):]
		case 5: // fixed32
			if len(message) < 4 {
				return 0, false
			}
			message = message[4:]
		default:
			// Groups (3/4) are not used by this schema; anything else is
			// malformed beyond what a best-effort scan should accept.
			return 0, false
		}
	}
	return 0, false
}
