// Command kb is the knowledge base client. This scaffold answers help,
// version and --describe; the command table and client arrive in build
// steps 09-12. See .design/10-cli.md.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/astr4liteEx/kb/internal/version"
)

const prog = "kb"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	case "--version", "version":
		fmt.Fprintf(stdout, "%s %s\n", prog, version.Get())
		return 0
	case "--describe":
		fmt.Fprintf(stdout, `{"summary":"Query and propose changes to a knowledge base","usage":"kb <command> [flags]","version":"%s"}`+"\n", version.Get())
		return 0
	default:
		fmt.Fprintf(stderr, "%s: unknown command %q: the client is a scaffold; see .build/\n", prog, args[0])
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `%s %s: query and propose changes to a knowledge base

This binary is a scaffold. The command table and client arrive in the
build steps under .build/.

usage:
  kb <noun> <action> [flags] [args]
  kb help | version

See .design/10-cli.md.
`, prog, version.Get())
}
