package term

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestNothingHereIsATerminal(t *testing.T) {
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	// /dev/null is a character device but not a terminal.
	if IsTerminal(devnull) {
		t.Fatal("/dev/null is not a terminal")
	}
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	defer wr.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, stream := range []any{rd, wr, file, &bytes.Buffer{}, nil, (*os.File)(nil)} {
		if IsTerminal(stream) {
			t.Fatalf("%T is not a terminal", stream)
		}
	}
}

func TestWidthFallsBackToColumns(t *testing.T) {
	env := map[string]string{"COLUMNS": "132"}
	if w := Width(&bytes.Buffer{}, func(k string) string { return env[k] }); w != 132 {
		t.Fatalf("width = %d", w)
	}
	env["COLUMNS"] = "wide"
	if w := Width(&bytes.Buffer{}, func(k string) string { return env[k] }); w != 0 {
		t.Fatalf("bad COLUMNS width = %d", w)
	}
	if w := Width(&bytes.Buffer{}, nil); w != 0 {
		t.Fatalf("no env width = %d", w)
	}
}
