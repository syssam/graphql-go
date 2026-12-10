package graphql

import (
	"encoding/json"
	"math"
	"testing"
)

// float64(math.MaxInt64) is 2^63, so a range check against it accepted 2^63
// itself and the conversion saturated (arm64) or wrapped (amd64) instead of
// refusing. The neighbours that are exact must still pass.
func TestRawInt64RefusesTwoToTheSixtyThree(t *testing.T) {
	for _, raw := range []any{
		json.Number("9223372036854775808.0"), json.Number("9.223372036854775808e18"),
		json.Number("-9.3e18"), float64(1 << 63), -0x1p64, float64(1e30), math.NaN(), math.Inf(1),
	} {
		if n, err := rawInt64(raw, "ID"); err == nil {
			t.Errorf("rawInt64(%v) = %d, want an error", raw, n)
		}
	}
	for raw, want := range map[any]int64{
		json.Number("-9223372036854775808.0"): math.MinInt64,
		-0x1p63:                               math.MinInt64,
		json.Number("4.0"):                    4,
		0x1p62:                                1 << 62,
	} {
		if n, err := rawInt64(raw, "ID"); err != nil || n != want {
			t.Errorf("rawInt64(%v) = %d, %v; want %d", raw, n, err, want)
		}
	}
}
