package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// Diag writes messages and problems to stderr and counts them for the exit
// code. Off a terminal each is one line, `knowledgebase: <path>:<line>:<column>:
// [warning: ]<message>`, leaving out what is not known (chainable-tools §3).
// On a terminal a problem is shown compiler-style, as report and prosecheck show
// theirs (cli-tools §4):
//
//	error[input] line is not a JSON object
//	  --> scan.jsonl:3
//
// with a blank line after each and totals at the end. knowledgebase has no source line
// to show under a problem: its input lines are records, which may be long or
// hold what a check would mask.
type Diag struct {
	w        io.Writer
	st       Style
	terminal bool
	errors   int
	warnings int
	shown    int
	// Forwarded problems still appear in terminal totals, but are not knowledgebase's
	// own findings and must not change a filter's exit status.
	forwardedErrors   int
	forwardedWarnings int
}

func newDiag(w io.Writer, st Style, terminal bool) *Diag {
	return &Diag{w: w, st: st, terminal: terminal}
}

// Problem reports one problem on stderr.
func (d *Diag) Problem(p domain.Problem) {
	warning := p.Level == domain.LevelWarning
	if warning {
		d.warnings++
	} else {
		d.errors++
	}
	d.shown++
	where := location(p)
	if !d.terminal {
		prefix := "knowledgebase: "
		if where != "" {
			prefix += where + ": "
		}
		if warning {
			prefix += "warning: "
		}
		fmt.Fprintln(d.w, prefix+Clean(p.Message))
		return
	}
	level, code := "error", sgrBoldRed
	if warning {
		level, code = "warning", sgrBoldYellow
	}
	if p.Rule != "" {
		level += "[" + Clean(p.Rule) + "]"
	}
	var b strings.Builder
	b.WriteString(d.st.paint(code, level) + " " + d.st.Bold(Clean(p.Message)) + "\n")
	if where != "" {
		b.WriteString("  " + d.st.paint(sgrBlue, "-->") + " " + where + "\n")
	}
	b.WriteString("\n")
	io.WriteString(d.w, b.String())
}

// forwardedProblem displays an upstream problem without counting it as knowledgebase's.
func (d *Diag) forwardedProblem(p domain.Problem) {
	d.Problem(p)
	if p.Level == domain.LevelWarning {
		d.forwardedWarnings++
	} else {
		d.forwardedErrors++
	}
}

// location is a problem's place: path, line and column as far as known.
func location(p domain.Problem) string {
	if p.Path == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(Clean(p.Path))
	if p.Line > 0 {
		b.WriteString(":" + strconv.Itoa(p.Line))
		if p.Column > 0 {
			b.WriteString(":" + strconv.Itoa(p.Column))
		}
	}
	return b.String()
}

// Errorf reports a failure that is not about the data, such as an
// unreachable server: one line, `knowledgebase: <message>`. The message is cleaned,
// since it may quote a server's answer or a file name.
func (d *Diag) Errorf(format string, args ...any) {
	fmt.Fprintln(d.w, "knowledgebase: "+Clean(fmt.Sprintf(format, args...)))
}

// Warnf reports a warning that is not a problem record, such as an old
// cache. It counts for --strict.
func (d *Diag) Warnf(format string, args ...any) {
	d.warnings++
	fmt.Fprintln(d.w, "knowledgebase: warning: "+Clean(fmt.Sprintf(format, args...)))
}

// Notef is a line for the person at the terminal that is neither a warning
// nor an error, such as how old an offline read's cache is: `knowledgebase: <message>`.
// It does not count for --strict.
func (d *Diag) Notef(format string, args ...any) {
	fmt.Fprintln(d.w, "knowledgebase: "+Clean(fmt.Sprintf(format, args...)))
}

// Errors and Warnings count knowledgebase's own findings for its exit status.
func (d *Diag) Errors() int   { return d.errors - d.forwardedErrors }
func (d *Diag) Warnings() int { return d.warnings - d.forwardedWarnings }

// totals ends a terminal's compiler-style problems with their counts.
func (d *Diag) totals() {
	if !d.terminal || d.shown == 0 {
		return
	}
	var parts []string
	if d.errors > 0 {
		parts = append(parts, d.st.paint(sgrBoldRed, fmt.Sprintf("%d %s", d.errors, plural(d.errors, "error"))))
	}
	if d.warnings > 0 {
		parts = append(parts, d.st.paint(sgrBoldYellow, fmt.Sprintf("%d %s", d.warnings, plural(d.warnings, "warning"))))
	}
	fmt.Fprintln(d.w, strings.Join(parts, ", "))
}
