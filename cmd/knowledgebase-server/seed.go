package main

import (
	"context"
	"fmt"
	"io"

	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// runSeed loads the built-in types, keys and checks. It takes the data
// directory lock, so it runs beside no server.
func runSeed(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("seed", stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s: seed takes no arguments\n", prog)
		return 2
	}
	cfg, err := loadConfig(*configPath, *dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	st, lock, err := openOwned(cfg, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	defer lock.Release()
	defer st.Close()
	ctx := context.Background()
	if err := seedstore.Ensure(ctx, st, store.Actor{ID: "seed", Name: "seed"}); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 3
	}
	fmt.Fprintln(stdout, "seeded the built-in types, keys and checks")
	return 0
}
