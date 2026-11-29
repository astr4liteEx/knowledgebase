// Package transfer writes and reads kb exports: a JSON Lines stream of one
// kb-export header, then kb-type, kb-key and published kb-entry records. An
// export is for portability and review, not a backup: it has no history,
// changes, check runs, audit, settings, sessions or tokens. Reading follows
// the chainable-tools record rules (16 MiB lines, CRLF accepted, blank lines
// skipped, malformed lines reported with their line number). See
// .design/13-operations.md.
package transfer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/astr4liteEx/kb/internal/domain"
	"github.com/astr4liteEx/kb/internal/store"
)

// MaxLine is the longest record line an export may carry.
const MaxLine = 16 * 1024 * 1024

// API is the API version an export header names.
const API = 1

// Export writes the store's published state to w in export order: the
// header, types by name, keys by name, then entries by type and slug. The
// output is deterministic for one database state and clock.
func Export(ctx context.Context, st *store.Store, w io.Writer, now time.Time, serverVersion string) (domain.ExportHeader, error) {
	bw := bufio.NewWriterSize(w, 256*1024)
	s := &sink{w: bw, header: domain.ExportHeader{
		Kind: domain.KindExport, SchemaVersion: domain.SchemaVersion, Format: domain.ExportFormat,
		ExportedAt: now.UTC().Truncate(time.Second).Format(time.RFC3339),
		Server:     domain.ExportServer{Name: "kb", Version: serverVersion},
		API:        API,
	}}
	if err := st.Export(ctx, s); err != nil {
		return s.header, err
	}
	return s.header, bw.Flush()
}

type sink struct {
	w      *bufio.Writer
	header domain.ExportHeader
}

func (s *sink) line(v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := s.w.Write(buf.Bytes())
	return err
}

func (s *sink) Begin(cursor int64, counts domain.ExportCounts) error {
	s.header.Cursor, s.header.Counts = cursor, counts
	return s.line(s.header)
}

func (s *sink) Type(t *domain.Type) error   { return s.line(t) }
func (s *sink) Key(k *domain.KeyDef) error  { return s.line(k) }
func (s *sink) Entry(e *domain.Entry) error { return s.line(e) }

// Read parses an export stream into an import bundle. path names the source
// in problems. It reads the whole stream and reports every problem it finds;
// a stream with error-level problems must not be imported. The error is only
// for a stream that cannot be read at all.
func Read(r io.Reader, path string) (*store.ImportBundle, *domain.ExportHeader, domain.Problems, error) {
	if path == "" {
		path = "-"
	}
	bundle := &store.ImportBundle{Path: path, Lines: make(map[string]int)}
	var header *domain.ExportHeader
	problems := domain.Problems{}
	add := func(line int, rule, format string, args ...any) {
		prob := domain.NewProblem(rule, format, args...)
		prob.Path, prob.Line = path, line
		problems = append(problems, prob)
	}
	reader := bufio.NewReaderSize(r, 64*1024)
	lineNo := 0
	for {
		raw, tooLong, err := readLine(reader)
		if len(raw) == 0 && !tooLong && errors.Is(err, io.EOF) {
			break
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, nil, problems, fmt.Errorf("read %s: %w", path, err)
		}
		lineNo++
		atEOF := errors.Is(err, io.EOF)
		if tooLong {
			add(lineNo, domain.RuleLimit, "line is longer than %d bytes", MaxLine)
			if atEOF {
				break
			}
			continue
		}
		raw = bytes.TrimRight(raw, "\r\n")
		if len(bytes.TrimSpace(raw)) == 0 {
			if atEOF {
				break
			}
			continue
		}
		var probe struct {
			Kind          string `json:"kind"`
			SchemaVersion int    `json:"schema_version"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil || raw[0] != '{' {
			add(lineNo, domain.RuleInput, "line is not a JSON object")
		} else if header == nil {
			var h domain.ExportHeader
			if err := json.Unmarshal(raw, &h); err != nil {
				add(lineNo, domain.RuleSchema, "export header: %v", err)
				return bundle, nil, problems, nil
			}
			hp := h.Validate()
			for _, prob := range hp {
				prob.Path, prob.Line = path, lineNo
				problems = append(problems, prob)
			}
			if h.Kind != domain.KindExport {
				// Not an export at all: one problem says so.
				return bundle, nil, problems, nil
			}
			header = &h
		} else {
			readRecord(raw, probe.Kind, probe.SchemaVersion, lineNo, bundle, add)
		}
		if atEOF {
			break
		}
	}
	if header == nil {
		if len(problems) == 0 {
			add(0, domain.RuleInput, "the stream is empty; an export starts with a %s header", domain.KindExport)
		}
		return bundle, nil, problems, nil
	}
	counts := []struct {
		what        string
		want, found int
	}{
		{"types", header.Counts.Types, len(bundle.Types)},
		{"keys", header.Counts.Keys, len(bundle.Keys)},
		{"entries", header.Counts.Entries, len(bundle.Entries)},
	}
	for _, c := range counts {
		if c.want != c.found {
			add(0, domain.RuleInput, "the header counts %d %s but the stream has %d; the export is incomplete or was edited", c.want, c.what, c.found)
		}
	}
	return bundle, header, problems, nil
}

func readRecord(raw []byte, kind string, version, line int, bundle *store.ImportBundle, add func(int, string, string, ...any)) {
	switch kind {
	case domain.KindType, domain.KindKey, domain.KindEntry:
		if err := domain.CheckSchemaVersion(kind, version); err != nil {
			add(line, domain.RuleSchema, "%v", err)
			return
		}
	case domain.KindExport:
		add(line, domain.RuleInput, "a second %s header; an export has one", domain.KindExport)
		return
	case "":
		add(line, domain.RuleSchema, "record has no kind")
		return
	default:
		add(line, domain.RuleInput, "record kind %q is not part of an export", kind)
		return
	}
	switch kind {
	case domain.KindType:
		var typ domain.Type
		if err := json.Unmarshal(raw, &typ); err != nil {
			add(line, domain.RuleSchema, "%s: %v", kind, err)
			return
		}
		bundle.Types = append(bundle.Types, &typ)
		if _, seen := bundle.Lines["type:"+typ.Name]; !seen {
			bundle.Lines["type:"+typ.Name] = line
		}
	case domain.KindKey:
		var key domain.KeyDef
		if err := json.Unmarshal(raw, &key); err != nil {
			add(line, domain.RuleSchema, "%s: %v", kind, err)
			return
		}
		bundle.Keys = append(bundle.Keys, &key)
		if _, seen := bundle.Lines["key:"+key.Name]; !seen {
			bundle.Lines["key:"+key.Name] = line
		}
	case domain.KindEntry:
		var entry domain.Entry
		if err := json.Unmarshal(raw, &entry); err != nil {
			add(line, domain.RuleSchema, "%s: %v", kind, err)
			return
		}
		if !domain.IsEntryID(entry.ID) {
			add(line, domain.RuleInput, "entry id %q is not an entry id", entry.ID)
			return
		}
		bundle.Entries = append(bundle.Entries, &entry)
		if _, seen := bundle.Lines[entry.ID]; !seen {
			bundle.Lines[entry.ID] = line
		}
	}
}

// readLine returns one line without its limit: a line longer than MaxLine is
// consumed and reported as too long.
func readLine(r *bufio.Reader) ([]byte, bool, error) {
	var line []byte
	tooLong := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(chunk) > MaxLine+2 {
				tooLong = true
				line = nil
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
