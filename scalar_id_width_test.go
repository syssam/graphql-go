package graphql

import (
	"encoding/json"
	"testing"
)

// An ID decoded into a Go integer narrower than int64 is refused when it does
// not fit, rather than wrapped: on GOARCH=386 or arm, int is 32 bits, and
// 4294967297 silently became int(1) -- a different record. int32 stands in for
// that int here so the check runs on every architecture.
func TestDecodeIDIntRefusesWhatDoesNotFit(t *testing.T) {
	for _, raw := range []any{"4294967297", json.Number("4294967297"), int64(4294967297), "-2147483649"} {
		if n, err := decodeIDInt[int32](raw); err == nil {
			t.Errorf("decodeIDInt[int32](%#v) = %d, nil; want an error", raw, n)
		}
	}
	for _, raw := range []any{"2147483647", json.Number("-2147483648"), int64(7)} {
		if _, err := decodeIDInt[int32](raw); err != nil {
			t.Errorf("decodeIDInt[int32](%#v): %v; want it accepted", raw, err)
		}
	}
}
