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
	if code != 2 || stdout != "" || !strings.Contains(stderr, "usage:") {
		t.Fatalf("bare: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestVersion(t *testing.T) {
	code, stdout, _ := call("version")
	if code != 0 || stdout != "kb-server "+version.Get()+"\n" {
		t.Fatalf("version: exit %d, stdout %q", code, stdout)
	}
}

func TestUnknown(t *testing.T) {
	code, _, stderr := call("nonsense")
	if code != 2 || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("unknown: exit %d, stderr %q", code, stderr)
	}
}
