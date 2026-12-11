package cli

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

type candidate struct{ name, help string }

// completionFor turns one completion kind into a cobra completion function.
func completionFor(kind Complete) cobra.CompletionFunc {
	return func(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		cands, directive := valueCandidates(cmd.Context(), envFrom(cmd.Context()), kind, toComplete)
		return candidateLines(cands, toComplete), directive
	}
}

// candidateLines formats candidates as cobra wants them, filtered by the
// word being completed.
func candidateLines(cands []candidate, cur string) []string {
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		if !strings.HasPrefix(c.name, cur) {
			continue
		}
		if c.help != "" {
			out = append(out, c.name+"\t"+c.help)
		} else {
			out = append(out, c.name)
		}
	}
	return out
}

// valueCandidates offers the candidates of one kind and the directive.
func valueCandidates(ctx context.Context, env *Env, kind Complete, cur string) ([]candidate, cobra.ShellCompDirective) {
	switch kind {
	case CompleteFiles:
		return nil, cobra.ShellCompDirectiveDefault
	case CompleteConfig:
		var out []candidate
		for _, k := range configKeys {
			out = append(out, candidate{k.path, k.help})
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	case CompleteType, CompleteKey, CompleteTag, CompleteEntry, CompleteChange, CompleteFormat, CompleteEmit:
		return localCandidates(ctx, env, kind, cur), cobra.ShellCompDirectiveNoFileComp
	case CompleteStatus:
		var out []candidate
		for _, status := range changeStatuses {
			out = append(out, candidate{status, ""})
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
	return nil, cobra.ShellCompDirectiveNoFileComp
}

// changeStatuses are the review states a change filter accepts, in the
// order the pipeline moves through them.
var changeStatuses = []string{
	"pending", "checking", "ready", "blocked", "failed", "approved",
	"rejected", "withdrawn", "stale", "applied", "unknown",
}

// completeWait bounds a completion's database read: a tab must answer at
// once, so a locked, slow or missing database completes nothing rather than
// waiting.
const completeWait = 300 * time.Millisecond

// localCandidates reads completion candidates from the local database,
// read-only: completion never creates, migrates or writes it.
func localCandidates(ctx context.Context, env *Env, kind Complete, cur string) []candidate {
	cfg, err := LoadConfig(env.getenv, "", nil)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, completeWait)
	defer cancel()
	db, err := store.OpenReadOnly(filepath.Join(cfg.Get("data.dir"), localDatabaseName))
	if err != nil {
		return nil
	}
	defer db.Close()
	var out []candidate
	switch kind {
	case CompleteType:
		types, err := db.Types(ctx)
		if err != nil {
			return nil
		}
		for _, typ := range types {
			out = append(out, candidate{typ.Name, typ.Title})
		}
	case CompleteKey:
		keys, err := db.Keys(ctx)
		if err != nil {
			return nil
		}
		for _, key := range keys {
			out = append(out, candidate{key.Name, key.Title})
		}
	case CompleteTag:
		tags, err := db.TagCounts(ctx)
		if err != nil {
			return nil
		}
		for _, tag := range tags {
			out = append(out, candidate{tag.Tag, ""})
		}
	case CompleteEntry:
		page, err := db.ListEntries(ctx, store.EntryFilter{Limit: 500})
		if err != nil {
			return nil
		}
		for _, entry := range page.Entries {
			if strings.HasPrefix(cur, "kb_") {
				out = append(out, candidate{entry.ID, entry.Slug})
			} else {
				out = append(out, candidate{entry.Slug, entry.Title})
			}
		}
	case CompleteChange:
		changes, err := db.ListChanges(ctx, store.ChangeFilter{Limit: 100})
		if err != nil {
			return nil
		}
		for _, change := range changes {
			out = append(out, candidate{change.ID, string(change.Status)})
		}
	case CompleteFormat, CompleteEmit:
		types, err := db.Types(ctx)
		if err != nil {
			return nil
		}
		seen := map[string]bool{}
		for _, typ := range types {
			if kind == CompleteFormat {
				for name := range typ.Renderers {
					if !seen[name] {
						seen[name] = true
						out = append(out, candidate{name, typ.Name})
					}
				}
				continue
			}
			for _, emit := range typ.Emits {
				if !seen[emit.Name] {
					seen[emit.Name] = true
					out = append(out, candidate{emit.Name, typ.Name})
				}
			}
		}
	}
	return out
}
