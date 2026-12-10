package cli

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/astr4liteEx/knowledgebase/internal/cache"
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
		return cacheCandidates(ctx, env, kind, cur), cobra.ShellCompDirectiveNoFileComp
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

// completeWait bounds a completion's cache read: a tab must answer at once,
// so a locked, slow or missing cache completes nothing rather than waiting.
const completeWait = 300 * time.Millisecond

// cacheCandidates reads completion candidates from the cache, read-only:
// completion never creates, migrates or writes the cache, and never asks
// the server.
func cacheCandidates(ctx context.Context, env *Env, kind Complete, cur string) []candidate {
	cfg, err := LoadConfig(env.getenv, "", nil)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, completeWait)
	defer cancel()
	ch, err := cache.OpenReadOnly(cfg.Get("cache.path"), completeWait)
	if err != nil {
		return nil
	}
	defer ch.Close()
	var found []cache.Candidate
	switch kind {
	case CompleteType:
		found, err = ch.TypeCandidates(ctx)
	case CompleteKey:
		found, err = ch.KeyCandidates(ctx)
	case CompleteTag:
		found, err = ch.TagCandidates(ctx)
	case CompleteEntry:
		// IDs only once the word is one: slugs are what people type.
		found, err = ch.EntryCandidates(ctx, strings.HasPrefix(cur, "kb_"))
	case CompleteChange:
		found, err = ch.ChangeCandidates(ctx)
	case CompleteFormat:
		found, err = ch.FormatCandidates(ctx)
	case CompleteEmit:
		found, err = ch.EmitCandidates(ctx)
	}
	if err != nil {
		return nil
	}
	out := make([]candidate, 0, len(found))
	for _, f := range found {
		out = append(out, candidate{f.Name, Clean(f.Help)})
	}
	return out
}
