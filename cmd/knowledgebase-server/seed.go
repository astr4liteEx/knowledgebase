package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/seed"
)

// runSeed loads the built-in types, keys and checks, and with --demo the
// hand-written sample entries. It takes the data directory lock, so it runs
// beside no server.
func runSeed(args []string, stdout, stderr io.Writer) int {
	fs, configPath, dataDir := commonFlags("seed", stderr)
	demo := fs.Bool("demo", false, "also add the hand-written demo entries")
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
	message := "seeded the built-in types, keys and checks"
	if *demo {
		added, changeID, err := seedDemo(ctx, st)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", prog, err)
			return 3
		}
		if added == 0 {
			message += "; the demo entries are already present"
		} else {
			message += fmt.Sprintf("; added %d demo entries (change %s)", added, changeID)
		}
	}
	fmt.Fprintln(stdout, message)
	return 0
}

// seedDemo applies the demo entries that are not on this server yet, in one
// change, and returns how many and the change's ID. The store validates the
// entries and their links against the final state; policy checks do not run,
// as for an import.
func seedDemo(ctx context.Context, st *store.Store) (int, string, error) {
	entries, err := seed.Demo()
	if err != nil {
		return 0, "", err
	}
	ops := make([]domain.Op, 0, len(entries))
	for _, entry := range entries {
		existing, err := st.EntryAny(ctx, entry.ID)
		switch {
		case err == nil:
			if existing.Slug != entry.Slug {
				return 0, "", fmt.Errorf("demo entry %s exists with slug %s, not %s", entry.ID, existing.Slug, entry.Slug)
			}
			continue
		case !errors.Is(err, store.ErrNotFound):
			return 0, "", err
		}
		if bySlug, err := st.EntryAny(ctx, entry.Slug); err == nil {
			return 0, "", fmt.Errorf("demo slug %s is already used by %s", entry.Slug, bySlug.ID)
		} else if !errors.Is(err, store.ErrNotFound) {
			return 0, "", err
		}
		ops = append(ops, domain.Op{Op: domain.OpAdd, EntryID: entry.ID, After: entry})
	}
	if len(ops) == 0 {
		return 0, "", nil
	}
	id, err := domain.NewChangeID()
	if err != nil {
		return 0, "", err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: id, Author: domain.Author{ID: "seed", Name: "seed"},
		Message: "Load the demo entries", Status: domain.ChangePending,
		Ops: ops, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := st.Apply(ctx, change, store.ApplyOptions{}); err != nil {
		return 0, "", err
	}
	return len(ops), id, nil
}
