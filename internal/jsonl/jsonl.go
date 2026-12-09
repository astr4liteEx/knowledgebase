// Package jsonl reads and writes JSON Lines records by the chainable-tools
// rules (§1): UTF-8, one object per line, LF on output, CRLF accepted on
// input, blank lines skipped, lines up to 16 MiB. A malformed line (too long,
// not JSON, or JSON that is not an object) is reported with its line number
// and skipped, so the reader carries on and the caller exits 1 at the end.
package jsonl

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// MaxLine is the longest line a record may be.
const MaxLine = 16 * 1024 * 1024

// Line is one record as it arrived.
type Line struct {
	// Number is the 1-based line number in the stream.
	Number int
	// Raw is the line without its line ending, byte for byte otherwise.
	Raw []byte
	// Kind is the record's kind member, or "" when it has none.
	Kind string
}

// Reasons a line is malformed.
var (
	ErrTooLong   = fmt.Errorf("line is longer than %d bytes", MaxLine)
	ErrNotObject = errors.New("line is not a JSON object")
)

// LineError is a malformed line. The reader has skipped it; reading goes on.
type LineError struct {
	Line int
	Err  error
}

func (e *LineError) Error() string { return fmt.Sprintf("line %d: %v", e.Line, e.Err) }
func (e *LineError) Unwrap() error { return e.Err }

// Reader reads lines one at a time, at flat memory.
type Reader struct {
	r      *bufio.Reader
	line   int
	done   bool
	failed bool
}

// NewReader reads records from r.
func NewReader(r io.Reader) *Reader { return &Reader{r: bufio.NewReaderSize(r, 64*1024)} }

// NextRaw returns the next physical line, including blank lines, without its
// LF or CRLF ending. It does not validate JSON. A too-long line is drained and
// returned as a *LineError; call NextRaw again to continue. On a read error,
// the returned Line's Number identifies the line being read.
func (r *Reader) NextRaw() (Line, error) {
	if r.done {
		return Line{}, io.EOF
	}
	raw, tooLong, err := r.readLine()
	if err != nil && !errors.Is(err, io.EOF) {
		r.done = true
		return Line{Number: r.line + 1}, err
	}
	if errors.Is(err, io.EOF) {
		r.done = true
		if len(raw) == 0 && !tooLong {
			return Line{}, io.EOF
		}
	}
	r.line++
	if bytes.HasSuffix(raw, []byte("\n")) {
		raw = raw[:len(raw)-1]
		raw = bytes.TrimSuffix(raw, []byte("\r"))
	}
	if tooLong || len(raw) > MaxLine {
		r.failed = true
		return Line{}, &LineError{Line: r.line, Err: ErrTooLong}
	}
	return Line{Number: r.line, Raw: raw}, nil
}

// Next returns the next JSON object, skipping blank lines. It returns io.EOF
// at the end, a *LineError for a malformed line (call Next again to go on),
// and any other error when the stream cannot be read.
func (r *Reader) Next() (Line, error) {
	for {
		line, err := r.NextRaw()
		if err != nil {
			return line, err
		}
		trimmed := bytes.TrimSpace(line.Raw)
		if len(trimmed) == 0 {
			continue
		}
		var probe struct {
			Kind json.RawMessage `json:"kind"`
		}
		if trimmed[0] != '{' || json.Unmarshal(trimmed, &probe) != nil {
			r.failed = true
			return Line{}, &LineError{Line: line.Number, Err: ErrNotObject}
		}
		_ = json.Unmarshal(probe.Kind, &line.Kind)
		return line, nil
	}
}

// Failed reports whether any line so far was malformed.
func (r *Reader) Failed() bool { return r.failed }

// readLine returns one line with its ending. A line longer than MaxLine is
// read to its end and dropped.
func (r *Reader) readLine() ([]byte, bool, error) {
	var line []byte
	tooLong := false
	for {
		chunk, err := r.r.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(chunk) > MaxLine+2 {
				tooLong, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, tooLong, err
	}
}

// Writer writes records, each as one complete line ending in LF.
type Writer struct {
	w   io.Writer
	err error
}

// NewWriter writes records to w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Encode writes v as one JSON line. Structs keep their field order and maps
// are sorted, so the same value gives the same bytes. HTML is not escaped.
func (w *Writer) Encode(v any) error {
	if w.err != nil {
		return w.err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("encode record: %w", err)
	}
	_, w.err = w.w.Write(buf.Bytes())
	return w.err
}

// Raw writes a record exactly as it arrived, adding the line end.
func (w *Writer) Raw(raw []byte) error {
	if w.err != nil {
		return w.err
	}
	line := make([]byte, 0, len(raw)+1)
	line = append(append(line, raw...), '\n')
	_, w.err = w.w.Write(line)
	return w.err
}

// Err is the first write error, such as EPIPE from a closed pipe.
func (w *Writer) Err() error { return w.err }
