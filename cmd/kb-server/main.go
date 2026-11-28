// Command kb-server is the knowledge base server: API, admin UI, review
// pipeline, checks and backups. This scaffold answers help, version and
// --describe; the server arrives in build steps 04-08. See
// .design/02-architecture.md.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/astr4liteEx/kb/internal/version"
)

const prog = "kb-server"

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
		fmt.Fprintf(stdout, `{"summary":"Serve a knowledge base API, admin UI and review pipeline","usage":"kb-server <noun> <action> [flags]","version":"%s"}`+"\n", version.Get())
		return 0
	default:
		fmt.Fprintf(stderr, "%s: unknown command %q: the server is a scaffold; see .build/\n", prog, args[0])
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `%s %s: serve a knowledge base API and admin UI

This binary is a scaffold. The server, store, checks and admin UI arrive
in the build steps under .build/.

usage:
  kb-server serve [flags]
  kb-server init | backup | token | type | key | export | import
  kb-server help | version

See .design/13-operations.md.
`, prog, version.Get())
}
