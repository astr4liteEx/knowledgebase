package cli

import (
	"bytes"
	"errors"
	"io"
	"syscall"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/jsonl"
)

// Output is where a command writes its records. Off a terminal, or with
// --json, records are JSON Lines on stdout as they come. On a terminal the
// same JSON Lines go to a buffer and are drawn as tables (or one record as
// a detail view) when the command ends, so a pipe and a terminal show the
// same data. Problem records follow the good records; on a terminal only
// their stderr form is shown.
type Output struct {
	stdout io.Writer
	w      *jsonl.Writer
	tables bool
	buf    bytes.Buffer
	st     Style
	queued []queuedProblem
	detail func(map[string]any) string
	broken bool
}

// queuedProblem is either a problem found by knowledgebase or an unchanged input line.
type queuedProblem struct {
	problem domain.Problem
	raw     []byte
}

func newOutput(stdout io.Writer, st Style, tables bool) *Output {
	o := &Output{stdout: stdout, st: st, tables: tables}
	if tables {
		o.w = jsonl.NewWriter(&o.buf)
	} else {
		o.w = jsonl.NewWriter(stdout)
	}
	return o
}

// Tables reports whether records are drawn as tables.
func (o *Output) Tables() bool { return o.tables }

// Style is how a terminal is drawn on.
func (o *Output) Style() Style { return o.st }

// Record writes one record.
func (o *Output) Record(v any) error { return o.check(o.w.Encode(v)) }

// Raw passes a record on exactly as it arrived.
func (o *Output) Raw(raw []byte) error { return o.check(o.w.Raw(raw)) }

// Detail sets the view used when a terminal shows exactly one record, such
// as one entry.
func (o *Output) Detail(view func(map[string]any) string) { o.detail = view }

// Broken reports that stdout's reader has gone (EPIPE): stop writing, quietly.
func (o *Output) Broken() bool { return o.broken }

func (o *Output) check(err error) error {
	if err != nil && isBrokenPipe(err) {
		o.broken = true
		return nil
	}
	return err
}

func (o *Output) queue(p domain.Problem) {
	if !o.tables {
		o.queued = append(o.queued, queuedProblem{problem: p})
	}
}

// queueRaw passes an upstream problem on after the good records, without
// changing its members or counting it as a problem found by knowledgebase.
func (o *Output) queueRaw(raw []byte) {
	if !o.tables {
		o.queued = append(o.queued, queuedProblem{raw: bytes.Clone(raw)})
	}
}

// finish writes the queued problem records, or draws the tables.
func (o *Output) finish() error {
	if o.broken {
		return nil
	}
	if !o.tables {
		for _, p := range o.queued {
			var err error
			if p.raw != nil {
				err = o.Raw(p.raw)
			} else {
				err = o.Record(p.problem)
			}
			if err != nil || o.broken {
				return err
			}
		}
		o.queued = nil
		return nil
	}
	return o.draw()
}

// Flush draws the records buffered for a terminal so far. A command that
// keeps running, such as knowledgebase sync --watch, calls it after each record so the
// record shows when it happens; off a terminal records are written at once.
func (o *Output) Flush() error {
	if !o.tables || o.broken {
		return nil
	}
	return o.draw()
}

func (o *Output) draw() error {
	if o.buf.Len() == 0 {
		return nil
	}
	t := NewTables()
	for _, line := range bytes.Split(bytes.TrimSuffix(o.buf.Bytes(), []byte("\n")), []byte("\n")) {
		t.Add(line)
	}
	o.buf.Reset()
	text := ""
	if single := t.Single(); single != nil && o.detail != nil {
		text = o.detail(single)
	} else {
		text = t.Render(o.st)
	}
	_, err := io.WriteString(o.stdout, text)
	return o.check(err)
}

// isBrokenPipe reports whether err is a write to a closed pipe. knowledgebase catches
// SIGPIPE, so such a write fails with EPIPE instead of killing the process.
func isBrokenPipe(err error) bool {
	return errors.Is(err, syscall.EPIPE)
}
