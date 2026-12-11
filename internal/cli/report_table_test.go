package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// reportTableInput is hand-written inventory summary rows for the four finding
// categories. Names, addresses and versions are invented.
const reportTableInput = `{"kind":"inventory-summary","schema_version":1,"finding":"software","product":"Example Reader","version":"1.4.0","cves":["CVE-2099-0001"],"unsupported":"yes","support":{"ends":"2099-01-31"},"targets":[{"hostname":"app.example.test","ips":["192.0.2.10"]},{"hostname":"db.example.test","ips":["192.0.2.11"]}]}
{"kind":"inventory-summary","schema_version":1,"finding":"operating-system","product":"Example OS","version":"9.1","cves":{"total":0,"top":[]},"unsupported":"no","support":{"ends":"2099-06-30"},"targets":[{"hostname":"app.example.test"}]}
{"kind":"inventory-summary","schema_version":1,"finding":"network-device","product":"Example Switch","version":"12.2","cves":{"total":1,"top":[{"id":"CVE-2099-0002"}]},"unsupported":"unless-extended","support":{"ends":"2099-03-31","extended_ends":"2100-03-31"},"targets":[{"hostname":"fw.example.test"}]}
{"kind":"inventory-summary","schema_version":1,"finding":"hardware","product":"Example Server","version":"Gen 7","unsupported":"unknown","assets":["rack.example.test"]}
`

func TestMatchReportTable(t *testing.T) {
	k := newKBServer(t)
	k.add(demoEntries(t)...)
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(reportTableInput)

	r := mustRun(t, te, ExitOK, "match", "--type", "report-finding", "--emit", "table")
	findings := matchFinding(t, r.stdout)
	if len(findings) != 4 {
		t.Fatalf("findings = %d, want one per category\n%s", len(findings), r.stdout)
	}
	schemas := recordSchemas(t)
	byTitle := map[string]map[string]any{}
	for i, finding := range findings {
		line := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")[i]
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(line))
		if err != nil {
			t.Fatal(err)
		}
		if err := schemas["finding"].Validate(doc); err != nil {
			t.Fatalf("finding %d does not validate: %v\n%s", i, err, line)
		}
		byTitle[finding["title"].(string)] = finding
	}
	if len(byTitle) != 4 {
		t.Fatalf("titles = %v", byTitle)
	}
	for title, wantRow := range map[string]string{
		"Outdated or unsupported software":          "| Example Reader | 1.4.0 | CVE-2099-0001 | Yes | 2099-01-31 | app.example.test, db.example.test |",
		"Outdated or unsupported operating systems": "| Example OS | 9.1 | None | No | 2099-06-30 | app.example.test |",
		"Outdated or unsupported network devices":   "| Example Switch | 12.2 | 1 total: CVE-2099-0002 | Yes, unless extended | 2099-03-31 | fw.example.test |",
		"Outdated or unsupported hardware":          "| Example Server | Gen 7 | None | Unknown | — | rack.example.test |",
	} {
		finding := byTitle[title]
		if finding == nil {
			t.Fatalf("no %q finding", title)
		}
		sections, _ := finding["sections"].(map[string]any)
		table, _ := sections["Outdated and unsupported"].(string)
		if !strings.Contains(table, "| Software | Version | CVEs | Unsupported | EoL Date | Affected assets |") ||
			!strings.Contains(table, wantRow) {
			t.Fatalf("%s table = %q", title, table)
		}
		if sections["description"] == "" {
			t.Fatalf("%s lacks its standing description", title)
		}
	}
	targets, _ := byTitle["Outdated or unsupported software"]["targets"].([]any)
	if len(targets) != 2 {
		t.Fatalf("software targets = %#v", byTitle["Outdated or unsupported software"]["targets"])
	}
}

func TestMatchReportTableRows(t *testing.T) {
	k := newKBServer(t)
	k.add(demoEntries(t)...)
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(reportTableInput)

	r := mustRun(t, te, ExitOK, "match", "--type", "report-finding", "--emit", "table-rows")
	findings := matchFinding(t, r.stdout)
	if len(findings) != 4 {
		t.Fatalf("findings = %d, want one per category\n%s", len(findings), r.stdout)
	}
	byTitle := map[string]map[string]any{}
	for _, finding := range findings {
		byTitle[finding["title"].(string)] = finding
	}
	for title, count := range map[string]int{
		"Outdated or unsupported software":          1,
		"Outdated or unsupported operating systems": 1,
		"Outdated or unsupported network devices":   1,
		"Outdated or unsupported hardware":          1,
	} {
		finding := byTitle[title]
		if finding == nil {
			t.Fatalf("no %q finding", title)
		}
		neutral, ok := finding["x-table"].(map[string]any)
		if !ok || neutral["schema_version"] != float64(1) {
			t.Fatalf("%s x-table = %#v", title, finding["x-table"])
		}
		rows, _ := neutral["rows"].([]any)
		if len(rows) != count {
			t.Fatalf("%s rows = %#v", title, rows)
		}
		sections, _ := finding["sections"].(map[string]any)
		if sections["description"] == "" || sections["remediation"] == "" {
			t.Fatalf("%s lacks its standing prose: %#v", title, sections)
		}
		if _, ok := sections["Outdated and unsupported"]; ok {
			t.Fatalf("%s still carries the six-column layout: %#v", title, sections)
		}
	}
	if _, ok := findings[0]["targets"]; ok {
		t.Fatalf("neutral output derives report targets: %#v", findings[0]["targets"])
	}
}

func TestMatchReportTablePassesProblems(t *testing.T) {
	k := newKBServer(t)
	k.add(demoEntries(t)...)
	te := k.clientEnv(t)
	problem := `  {"kind":"problem","path":"inventory.jsonl","line":4,"rule":"summary","level":"error","message":"invented upstream error","x-detail":{"n":1e3}}  `
	te.stdin = strings.NewReader(strings.SplitN(reportTableInput, "\n", 2)[0] + "\n" + problem + "\n")

	r := mustRun(t, te, ExitOK, "--strict", "match", "--key", "finding", "--type", "report-finding", "--emit", "table", "--quiet")
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if len(lines) != 2 || lines[1] != problem {
		t.Fatalf("problem not passed through after the finding:\n%s", r.stdout)
	}
	if !strings.Contains(lines[0], `"title":"Outdated or unsupported software"`) {
		t.Fatalf("first line is not the table finding: %s", lines[0])
	}
	if r.stderr != "" {
		t.Fatalf("upstream problem produced diagnostics: %q", r.stderr)
	}
}

func TestMatchReportTableInvalidInputIsQuiet(t *testing.T) {
	k := newKBServer(t)
	k.add(demoEntries(t)...)
	te := k.clientEnv(t)

	// A value the key does not know is an error, and --require-all keeps it
	// from producing a finding for another category.
	te.stdin = strings.NewReader(`{"kind":"inventory-summary","finding":"printer","product":"Example Printer","version":"1"}` + "\n")
	r := te.run("match", "--key", "finding", "--type", "report-finding", "--emit", "table", "--require-all")
	if r.code != ExitProblems || len(matchFinding(t, r.stdout)) != 0 {
		t.Fatalf("unknown finding = %+v", r)
	}
	if !hasProblem(records(t, r.stdout), "key", "does not match") {
		t.Fatalf("unknown finding lacks its key problem:\n%s", r.stdout)
	}

	// A matched row whose targets are not a list makes the table emit fail
	// as a whole: no partial finding is written.
	te.stdin = strings.NewReader(`{"kind":"inventory-summary","finding":"software","product":"Example Reader","version":"1.4.0","targets":"app.example.test"}` + "\n")
	r = te.run("match", "--type", "report-finding", "--emit", "table")
	if r.code != ExitProblems || len(matchFinding(t, r.stdout)) != 0 {
		t.Fatalf("unreadable targets = %+v", r)
	}
	if !hasProblem(records(t, r.stdout), "render", "join") && !hasProblem(records(t, r.stdout), "render", "targets") {
		t.Fatalf("unreadable targets lack a render problem:\n%s", r.stdout)
	}

	// A malformed line alone emits its problem and no finding.
	te.stdin = strings.NewReader("not a record\n")
	r = te.run("match", "--input", "records", "--key", "finding", "--type", "report-finding", "--emit", "table")
	if r.code != ExitProblems || len(matchFinding(t, r.stdout)) != 0 || !hasProblem(records(t, r.stdout), "input", "not a JSON object") {
		t.Fatalf("malformed line = %+v", r)
	}
}

func TestMatchReportTablePartialAndConflicting(t *testing.T) {
	k := newKBServer(t)
	k.add(demoEntries(t)...)
	te := k.clientEnv(t)

	// Two rows disagree about the same product and version, and one row is
	// missing everything but product and version. Every row stays visible in
	// input order; nothing is merged or invented.
	input := `{"kind":"inventory-summary","finding":"software","product":"Example Reader","version":"1.4.0","cves":["CVE-2099-0001"],"unsupported":"no","eol":"2099-01-01","assets":["app.example.test"]}
{"kind":"inventory-summary","finding":"software","product":"Example Reader","version":"1.4.0","cves":["CVE-2099-0002"],"unsupported":"yes","eol":"2099-02-02","assets":["db.example.test"]}
{"kind":"inventory-summary","finding":"software","product":"Example Tool","version":"2.0"}
`
	te.stdin = strings.NewReader(input)
	first := mustRun(t, te, ExitOK, "match", "--key", "finding", "--type", "report-finding", "--emit", "table", "--quiet")
	te.stdin = strings.NewReader(input)
	second := mustRun(t, te, ExitOK, "match", "--key", "finding", "--type", "report-finding", "--emit", "table", "--quiet")
	if first.stdout != second.stdout {
		t.Fatalf("a refresh is not deterministic:\nfirst: %s\nsecond: %s", first.stdout, second.stdout)
	}
	findings := matchFinding(t, first.stdout)
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want one software table", len(findings))
	}
	sections := findings[0]["sections"].(map[string]any)
	table := sections["Outdated and unsupported"].(string)
	for _, want := range []string{
		"| Example Reader | 1.4.0 | CVE-2099-0001 | No | 2099-01-01 | app.example.test |\n" +
			"| Example Reader | 1.4.0 | CVE-2099-0002 | Yes | 2099-02-02 | db.example.test |\n" +
			"| Example Tool | 2.0 | None | Unknown | — | — |",
	} {
		if !strings.Contains(table, want) {
			t.Fatalf("table = %q", table)
		}
	}
	if len(findings[0]["targets"].([]any)) != 2 {
		t.Fatalf("targets = %#v", findings[0]["targets"])
	}

	// No rows: the entry still produces a header-only table section, not a
	// partial or invented row.
	empty := mustRun(t, te, ExitOK, "entry", "get", "outdated-unsupported-software", "--emit", "table")
	emptyFindings := matchFinding(t, empty.stdout)
	if len(emptyFindings) != 1 {
		t.Fatalf("empty table findings = %d\n%s", len(emptyFindings), empty.stdout)
	}
	emptyTable := emptyFindings[0]["sections"].(map[string]any)["Outdated and unsupported"].(string)
	if !strings.HasPrefix(emptyTable, "| Software | Version | CVEs | Unsupported | EoL Date | Affected assets |\n| --- |") ||
		strings.Count(emptyTable, "\n") != 1 {
		t.Fatalf("empty table = %q", emptyTable)
	}
	if targets := emptyFindings[0]["targets"].([]any); len(targets) != 0 {
		t.Fatalf("empty table targets = %#v", targets)
	}
}

func TestReportTableSectionRefreshKeepsHandWrittenText(t *testing.T) {
	report, err := exec.LookPath("report")
	if err != nil {
		t.Skip("report is not on PATH")
	}
	k := newKBServer(t)
	k.add(demoEntries(t)...)
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(strings.SplitN(reportTableInput, "\n", 2)[0] + "\n")
	r := mustRun(t, te, ExitOK, "match", "--key", "finding", "--type", "report-finding", "--emit", "table", "--quiet")
	finding := matchFinding(t, r.stdout)[0]
	table := finding["sections"].(map[string]any)["Outdated and unsupported"].(string)

	dir := t.TempDir()
	runRPT(t, report, "", "new", dir)
	writeFile(t, filepath.Join(dir, "report.yaml"), "format: 2\nrequired_sections: [description, remediation]\n")
	writeFile(t, filepath.Join(dir, "scope.csv"), "id,host\nS-1,app.example.test\n")
	findingFile := filepath.Join(dir, "findings", "F-001-software.md")
	writeFile(t, findingFile, `---
id: F-001
title: Outdated software
severity: medium
targets:
  - scope: S-1
---

## Description

A hand-written introduction that must survive a refresh.

## Remediation

Hand-written remediation.

## Outdated and unsupported

| an old table |
`)
	runRPT(t, report, table, "finding", "set", "--report", dir, "F-001", "sections.Outdated and unsupported")
	afterFirst, err := os.ReadFile(findingFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"A hand-written introduction that must survive a refresh.",
		"Hand-written remediation.",
		"| Example Reader | 1.4.0 | CVE-2099-0001 | Yes | 2099-01-31 | app.example.test, db.example.test |",
	} {
		if !strings.Contains(string(afterFirst), want) {
			t.Fatalf("refreshed finding lacks %q:\n%s", want, afterFirst)
		}
	}
	if strings.Contains(string(afterFirst), "an old table") {
		t.Fatalf("refresh left the old table:\n%s", afterFirst)
	}
	runRPT(t, report, table, "finding", "set", "--report", dir, "F-001", "sections.Outdated and unsupported")
	afterSecond, err := os.ReadFile(findingFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterSecond) != string(afterFirst) {
		t.Fatalf("a second refresh changed the file:\nfirst:\n%s\nsecond:\n%s", afterFirst, afterSecond)
	}
}

func TestMatchInventorySummaryChoosesFindingKey(t *testing.T) {
	k := newKBServer(t)
	k.add(demoEntries(t)...)
	te := k.clientEnv(t)
	row := `{"kind":"inventory-summary","finding":"software","product":"Example Reader","version":"1.4.0","cves":{"total":0},"unsupported":"no","targets":[{"asset_id":"A-1","hostname":"app.example.test","id":"SW-1"}]}`

	// No --key: the summary record's finding member chooses the key.
	te.stdin = strings.NewReader(row + "\n")
	r := mustRun(t, te, ExitOK, "match", "--type", "report-finding", "--emit", "table", "--quiet")
	if findings := matchFinding(t, r.stdout); len(findings) != 1 || findings[0]["kind"] != "finding" {
		t.Fatalf("implicit key = %+v", r)
	}

	// An explicit key may agree, but forcing another key is an error.
	te.stdin = strings.NewReader(row + "\n")
	mustRun(t, te, ExitOK, "match", "--key", "finding", "--type", "report-finding", "--emit", "table", "--quiet")
	te.stdin = strings.NewReader(row + "\n")
	r = te.run("match", "--key", "cve", "--type", "report-finding", "--emit", "table")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "key", "uses key") {
		t.Fatalf("mismatched key = %+v", r)
	}

	// A summary without finding is a key warning and no finding.
	te.stdin = strings.NewReader(`{"kind":"inventory-summary","product":"Example Reader","version":"1.4.0"}` + "\n")
	r = mustRun(t, te, ExitOK, "match", "--type", "report-finding", "--emit", "table")
	if recs := records(t, r.stdout); len(recs) != 1 || !hasProblem(recs, "key", "finding") {
		t.Fatalf("missing finding = %v", recs)
	}

	// Another kind still names its key explicitly.
	te.stdin = strings.NewReader(`{"kind":"inventory-thing","finding":"software"}` + "\n")
	r = te.run("match", "--type", "report-finding", "--emit", "table")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "key", "--key") {
		t.Fatalf("unknown kind = %+v", r)
	}
}
