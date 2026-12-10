// Package cli is the knowledgebase client's command line: the command table that help,
// --describe, the help listing and completion are generated from, GNU flag
// parsing, settings, the record writer and reader, problems on stdout and
// stderr, terminal tables and detail views, and extension dispatch. It
// follows the house pages cli-tools.md and chainable-tools.md; the command
// contract is .design/10-cli.md.
package cli

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
)

// Exit codes (cli-tools §5). The numbers are never written bare elsewhere.
const (
	ExitOK       = 0
	ExitProblems = 1
	ExitUsage    = 2
	ExitFailed   = 3
	// ExitCantRun is a dispatcher's code for an extension that would not
	// start.
	ExitCantRun = 126
)

// ReadingWidth is the width help text and detail views wrap at, or the
// terminal's when it is narrower.
const ReadingWidth = 80

// Style is how terminal output is drawn: colour or not, and the width.
type Style struct {
	// Color is false off a terminal, under NO_COLOR or with TERM=dumb.
	Color bool
	// Width is the terminal's width in columns; 0 is unknown and cuts
	// nothing.
	Width int
}

// SGR codes from the terminal's own 16 colours, so output follows the
// user's theme. High severity is the one exception report and scanparse make: a
// 256-colour orange, because ANSI has none.
const (
	sgrBold   = "1"
	sgrDim    = "2"
	sgrRed    = "31"
	sgrGreen  = "32"
	sgrYellow = "33"
	sgrBlue   = "34"
	sgrGrey   = "90"
	// Problem levels are bold, as report and prosecheck show them.
	sgrBoldRed    = "1;31"
	sgrBoldYellow = "1;33"
)

func (s Style) paint(code, text string) string {
	if !s.Color || code == "" || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// Bold is emphasised text.
func (s Style) Bold(text string) string { return s.paint(sgrBold, text) }

// Dim is secondary text.
func (s Style) Dim(text string) string { return s.paint(sgrDim, text) }

// Grey is borders and quiet text.
func (s Style) Grey(text string) string { return s.paint(sgrGrey, text) }

// wrapWidth is the width prose wraps at.
func (s Style) wrapWidth() int {
	if s.Width > 0 && s.Width < ReadingWidth {
		return s.Width
	}
	return ReadingWidth
}

var severityCodes = map[string]string{
	"critical": sgrBoldRed,
	"high":     "1;38;5;208",
	"medium":   sgrYellow,
	"low":      sgrBlue,
	"info":     sgrGrey,
	"error":    sgrBoldRed,
	"warning":  sgrBoldYellow,
}

// Severity is a severity or problem level in its colour.
func (s Style) Severity(level string) string {
	return s.paint(severityCodes[level], Clean(level))
}

// statusCodes colour change, check, entry and lifecycle states. A state is always a
// word as well, so colour is never the only signal.
var statusCodes = map[string]string{
	"pending": sgrBlue, "checking": sgrBlue, "approved": sgrBlue, "queued-after-force": sgrRed,
	"ready": sgrGreen, "passed": sgrGreen, "applied": sgrGreen, "published": sgrGreen, "passed-after-force": sgrGreen, "ok": sgrGreen,
	"blocked": sgrYellow, "warned": sgrYellow, "warned-after-force": sgrYellow,
	"failed": sgrRed, "rejected": sgrRed, "stale": sgrRed, "failed-after-force": sgrRed, "deleted": sgrRed, "forced": sgrRed, "unreachable": sgrRed,
	"withdrawn": sgrGrey, "skipped": sgrGrey, "skipped-after-force": sgrGrey, "unknown": sgrGrey,
	// Lifecycle statuses.
	"supported": sgrGreen, "announced": sgrBlue, "end_of_sale": sgrYellow, "end_of_life": sgrRed,
	"legacy": sgrYellow, "vintage": sgrYellow, "discontinued": sgrYellow, "unverified": sgrGrey,
}

// Status is a state word in its colour.
func (s Style) Status(state string) string {
	return s.paint(statusCodes[state], Clean(state))
}

// Clean makes text from data safe to show on one line of a terminal, as
// report's Clean does: newlines, carriage returns and tabs become spaces, and
// control characters, the bidirectional controls that reorder a line, line
// and paragraph separators, and bytes that are not UTF-8 are written as
// visible escapes (\x1b, \u202e, \xff). Input can never drive the terminal,
// and what was there still shows.
func Clean(text string) string { return escape(text, false) }

// cleanBlock is Clean for multi-line text such as a document: newlines and
// tabs stay, and a CRLF line end becomes LF.
func cleanBlock(text string) string { return escape(text, true) }

func escape(text string, block bool) string {
	if safe(text, block) {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, text[i])
		case r == '\r' && strings.HasPrefix(text[i+n:], "\n"):
			// CRLF is one line end, which the \n that follows writes.
			if !block {
				b.WriteByte(' ')
				n++
			}
		case r == '\n' || r == '\t' || (r == '\r' && !block):
			if block {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		case unsafeRune(r):
			if r < 0x100 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteString(text[i : i+n])
		}
		i += n
	}
	return b.String()
}

// safe reports whether text needs no escaping.
func safe(text string, block bool) bool {
	for _, r := range text {
		switch {
		case r == utf8.RuneError || r == '\r':
			return false
		case r == '\n' || r == '\t':
			if !block {
				return false
			}
		case unsafeRune(r):
			return false
		}
	}
	return true
}

// unsafeRune is a C0 or C1 control character (newline and tab included),
// a bidirectional control, or a line or paragraph separator.
func unsafeRune(r rune) bool {
	switch {
	case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
		return true
	case r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
		return true
	case r == 0x2028 || r == 0x2029:
		return true
	}
	return false
}

// displayWidth is how many columns text takes: wide and full-width runes
// take two, combining marks and format characters none.
func displayWidth(text string) int {
	n := 0
	for _, r := range text {
		n += runeWidth(r)
	}
	return n
}

func runeWidth(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

// cut shortens text to at most w columns, ending in … when anything was
// cut.
func cut(text string, w int) string {
	if displayWidth(text) <= w {
		return text
	}
	if w <= 0 {
		return ""
	}
	var b strings.Builder
	used := 0
	for _, r := range text {
		rw := runeWidth(r)
		if used+rw+1 > w {
			break
		}
		used += rw
		b.WriteRune(r)
	}
	b.WriteRune('…')
	return b.String()
}

// pad fills text with spaces to w columns.
func pad(text string, w int) string {
	if n := w - displayWidth(text); n > 0 {
		return text + strings.Repeat(" ", n)
	}
	return text
}

// wrap breaks prose into lines of at most w columns at spaces. Lines that
// start with a space or a tab are kept as they are (code, lists, tables),
// and blank lines separate paragraphs.
func wrap(text string, w int) string {
	if w <= 0 {
		return text
	}
	var out strings.Builder
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			out.WriteByte('\n')
		}
		if line == "" || line[0] == ' ' || line[0] == '\t' || displayWidth(line) <= w {
			out.WriteString(line)
			continue
		}
		col := 0
		for j, word := range strings.Fields(line) {
			ww := displayWidth(word)
			switch {
			case j == 0:
			case col+1+ww > w:
				out.WriteByte('\n')
				col = 0
			default:
				out.WriteByte(' ')
				col++
			}
			out.WriteString(word)
			col += ww
		}
	}
	return out.String()
}
