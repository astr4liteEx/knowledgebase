// Package term answers the two questions the CLIs ask about their streams:
// is this a terminal, and how wide is it. A character device is not enough
// to call a file a terminal (/dev/null is one), so on Unix the answer comes
// from the terminal driver itself.
package term

import (
	"io"
	"os"
	"strconv"
)

// IsTerminal reports whether r or w is an *os.File attached to a terminal.
func IsTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	if !ok || f == nil {
		return false
	}
	return isTerminal(f.Fd())
}

// Width is a terminal stream's width in columns, from the terminal driver,
// else from $COLUMNS, else 0 (unknown: nothing is cut to fit).
func Width(w io.Writer, getenv func(string) string) int {
	if f, ok := w.(*os.File); ok && f != nil && isTerminal(f.Fd()) {
		if cols := width(f.Fd()); cols > 0 {
			return cols
		}
	}
	if getenv != nil {
		if cols, err := strconv.Atoi(getenv("COLUMNS")); err == nil && cols > 0 {
			return cols
		}
	}
	return 0
}
