// Command knowledgebase is the knowledge base client: it queries a knowledgebase-server, keeps a
// local cache and proposes changes, and chains with other tools through
// JSON Lines records. main stays thin; the command line lives in
// internal/cli. See .design/10-cli.md.
package main

import (
	"os"

	"github.com/astr4liteEx/knowledgebase/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
