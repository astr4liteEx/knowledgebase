package jsonl

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"syscall"
	"testing"
)

func TestReaderRules(t *testing.T) {
	input := "{\"kind\":\"a\",\"n\":1}\r\n\n   \n[1,2]\n{\"no\":\"kind\"}\n\"just a string\"\n{\"kind\":\"b\"" + strings.Repeat(" ", 10) + "}"
	r := NewReader(strings.NewReader(input))
	type got struct {
		line int
		kind string
		raw  string
		bad  bool
	}
	var out []got
	for {
		line, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		var le *LineError
		if errors.As(err, &le) {
			if !errors.Is(err, ErrNotObject) {
				t.Fatalf("line %d: %v", le.Line, err)
			}
			out = append(out, got{line: le.Line, bad: true})
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got{line: line.Number, kind: line.Kind, raw: string(line.Raw)})
	}
	want := []got{
		{line: 1, kind: "a", raw: `{"kind":"a","n":1}`},
		{line: 4, bad: true},
		{line: 5, raw: `{"no":"kind"}`},
		{line: 6, bad: true},
		{line: 7, kind: "b", raw: `{"kind":"b"` + strings.Repeat(" ", 10) + "}"},
	}
	if len(out) != len(want) {
		t.Fatalf("lines = %+v", out)
	}
	for i := range want {
		if out[i] != want[i] {
			t.Fatalf("line %d = %+v, want %+v", i, out[i], want[i])
		}
	}
	if !r.Failed() {
		t.Fatal("Failed() = false after malformed lines")
	}
}

func TestReaderLongLineCarriesOn(t *testing.T) {
	long := `{"kind":"big","pad":"` + strings.Repeat("x", MaxLine) + `"}`
	r := NewReader(strings.NewReader(long + "\n" + `{"kind":"after"}` + "\n"))
	_, err := r.Next()
	var le *LineError
	if !errors.As(err, &le) || le.Line != 1 || !errors.Is(err, ErrTooLong) {
		t.Fatalf("long line = %v", err)
	}
	line, err := r.Next()
	if err != nil || line.Kind != "after" || line.Number != 2 {
		t.Fatalf("after the long line = %+v %v", line, err)
	}
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("end = %v", err)
	}
}

func TestReaderExactLineLimit(t *testing.T) {
	for _, ending := range []string{"", "\n", "\r\n"} {
		for _, size := range []int{MaxLine, MaxLine + 1} {
			t.Run(fmt.Sprintf("%d-%q", size, ending), func(t *testing.T) {
				raw := "{}" + strings.Repeat(" ", size-2)
				r := NewReader(strings.NewReader(raw + ending))
				line, err := r.Next()
				if size == MaxLine {
					if err != nil || len(line.Raw) != size {
						t.Fatalf("at limit: length=%d error=%v", len(line.Raw), err)
					}
				} else if !errors.Is(err, ErrTooLong) {
					t.Fatalf("over limit: error=%v", err)
				}
			})
		}
	}
}

func TestReaderPreservesCarriageReturnWithoutLineFeed(t *testing.T) {
	raw := "{\"kind\":\"problem\"} \r"
	r := NewReader(strings.NewReader(raw))
	line, err := r.Next()
	if err != nil || string(line.Raw) != raw {
		t.Fatalf("raw line = %q, error %v; want %q", line.Raw, err, raw)
	}
}

type failingWriter struct{ n int }

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.n == 0 {
		return 0, syscall.EPIPE
	}
	w.n--
	return len(p), nil
}

func TestWriter(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Encode(map[string]string{"b": "<html>&", "a": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Raw([]byte(`{"kind":"raw"}`)); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "{\"a\":\"1\",\"b\":\"<html>&\"}\n{\"kind\":\"raw\"}\n" {
		t.Fatalf("written = %q", buf.String())
	}
	fw := NewWriter(&failingWriter{n: 1})
	if err := fw.Raw([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := fw.Raw([]byte("{}")); !errors.Is(err, syscall.EPIPE) {
		t.Fatalf("second write = %v", err)
	}
	if err := fw.Encode(1); !errors.Is(err, syscall.EPIPE) || !errors.Is(fw.Err(), syscall.EPIPE) {
		t.Fatalf("writes after a failure = %v", err)
	}
}
