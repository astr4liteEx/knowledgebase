package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TestMatchFindingPipeline is the Nessus-to-report slice: hand-written
// nessus-result records become finding records, then report validates them in a
// temporary report. The report's scope rows use documentation addresses and
// example.test names; no real scan is committed.
func TestMatchFindingPipeline(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	data, err := os.ReadFile(filepath.Join("testdata", "nessus-results.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte(`{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"no-port.example.test"},"port":0,"protocol":"icmp"}`+"\n")...)
	te.stdin = bytes.NewReader(data)
	r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding",
		"--emit", "finding", "--dedupe")
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("findings = %d\n%s", len(lines), r.stdout)
	}
	first := matchFinding(t, r.stdout)[0]
	targets := first["targets"].([]any)
	last := targets[len(targets)-1].(map[string]any)
	if len(last) != 1 || last["host"] != "no-port.example.test" {
		t.Fatalf("port zero or unsupported protocol retained: %v", last)
	}

	// The finding schema, independent of report being installed.
	schemas := recordSchemas(t)
	for i, line := range lines {
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(line))
		if err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		if err := schemas["finding"].Validate(doc); err != nil {
			t.Fatalf("line %d does not validate: %v\n%s", i+1, err, line)
		}
	}

	report, err := exec.LookPath("report")
	if err != nil {
		t.Skip("report is not on PATH")
	}
	dir := t.TempDir()
	runRPT(t, report, "", "new", dir)
	writeFile(t, filepath.Join(dir, "report.yaml"), "format: 2\nrequired_sections: []\n")
	writeFile(t, filepath.Join(dir, "scope.csv"),
		"id,host,port,protocol\n"+
			"S-1,app.example.test,443,tcp\n"+
			"S-2,app2.example.test,443,tcp\n"+
			"S-3,192.0.2.20,445,tcp\n"+
			"S-4,web.example.test,443,tcp\n"+
			"S-5,no-port.example.test,,\n")
	scoped := runRPT(t, report, r.stdout, "scope", "match", "--report", dir)
	if strings.TrimSpace(scoped) == "" {
		t.Fatalf("scope match produced nothing")
	}
	runRPT(t, report, scoped, "finding", "add", "--report", dir)
	findings := runRPT(t, report, "", "finding", "get", "--report", dir)
	if !strings.Contains(findings, `"x-kb":{"id":"`+entryID(1)+`","slug":"reflected-xss"}`) {
		t.Fatalf("nested provenance lost: %s", findings)
	}
	// runRPT fails on a non-zero exit, which is how validate reports a
	// problem it considers an error.
	_ = runRPT(t, report, "", "validate", "--report", dir)
}

// runRPT runs report with input on stdin and returns stdout, failing on a
// non-zero exit.
func runRPT(t *testing.T, report, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command(report, args...)
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("report %s: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
