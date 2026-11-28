package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/astr4liteEx/kb/internal/version"
)

func call(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestBareUsage(t *testing.T) {
	code, stdout, stderr := call()
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "usage:") {
		t.Fatalf("stderr = %q, want usage", stderr)
	}
}

func TestHelp(t *testing.T) {
	code, stdout, stderr := call("--help")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "usage:") {
		t.Fatalf("help: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestVersion(t *testing.T) {
	code, stdout, _ := call("version")
	if code != 0 || stdout != "kb "+version.Get()+"\n" {
		t.Fatalf("version: exit %d, stdout %q", code, stdout)
	}
}

func TestDescribe(t *testing.T) {
	code, stdout, _ := call("--describe")
	if code != 0 || !strings.Contains(stdout, `"summary"`) || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("describe: exit %d, stdout %q", code, stdout)
	}
}

func TestUnknown(t *testing.T) {
	code, _, stderr := call("nonsense")
	if code != 2 || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("unknown: exit %d, stderr %q", code, stderr)
	}
}
