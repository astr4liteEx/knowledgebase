package check

import (
	"strings"
	"testing"
)

func TestCapBufferTruncates(t *testing.T) {
	buf := &capBuffer{max: 5}
	_, _ = buf.Write([]byte("0123456789"))
	if buf.buf.String() != "01234" || !buf.truncated {
		t.Fatalf("buffer = %q truncated=%v", buf.buf.String(), buf.truncated)
	}
	if !strings.Contains(buf.String(), "truncated at 5 bytes") {
		t.Fatalf("marker missing: %q", buf.String())
	}
}
