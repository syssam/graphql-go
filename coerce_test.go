package graphql

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// describeJSON truncates on a rune boundary; cut by bytes it split a
// two-byte rune and put invalid UTF-8 into the error message.
func TestDescribeJSONTruncatesOnARuneBoundary(t *testing.T) {
	got := describeJSON(strings.Repeat("é", 200))
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "...") {
		t.Errorf("describeJSON = %q, want valid UTF-8 ending in ...", got)
	}
}
