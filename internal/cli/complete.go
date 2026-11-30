package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/astr4liteEx/kb/internal/cache"
)

// cobra's completion directives, as rpt and nessie use them.
const (
	directiveDefault = 0 // complete file names too
	directiveNoFiles = 4
)

type candidate struct{ name, help string }

// complete answers `kb __complete <words...> <word>` in cobra's format:
// one candidate per line ("name\thelp" unless noDesc), then ":<directive>".
// The last word is the one being completed. An extension's own words are
// completed by asking it. Data candidates (types, tags, entries, changes,
// formats) come from the cache once it exists.
func complete(ctx context.Context, env *Env, reg *registry, words []string, desc bool) int {
	cur := ""
	if len(words) > 0 {
		cur = words[len(words)-1]
		words = words[:len(words)-1]
	}
	var cands []candidate
	directive := directiveNoFiles
	var command []string
	first, after := -1, len(words)
	for i := 0; i < len(words); i++ {
		w := words[i]
		if len(command) == 2 || (len(command) == 1 && reg.noun(command[0]) == nil) {
			after = i
			break
		}
		if strings.HasPrefix(w, "-") && w != "-" {
			if isValueOf(w) {
				i++
			}
			continue
		}
		if first < 0 {
			first = i
		}
		command = append(command, w)
	}
	prev := ""
	if len(words) > 0 {
		prev = words[len(words)-1]
	}
	switch {
	case len(command) > 0 && !reg.builtin(command[0]):
		path, ok := lookupExtension(env, command[0])
		if !ok {
			break
		}
		verb := "__completeNoDesc"
		if desc {
			verb = "__complete"
		}
		return completeExtension(ctx, env, path, append(append([]string{verb}, without(words, first)...), cur))
	case len(command) == 0:
		if strings.HasPrefix(cur, "-") {
			cands = flagCandidates(nil)
			break
		}
		if f, ok := flagNeedingValue(nil, prev); ok {
			cands, directive = valueCandidates(ctx, env, f.Complete, cur)
			break
		}
		for _, t := range reg.topLevel() {
			cands = append(cands, candidate{t.name, t.summary})
		}
		for _, ext := range discoverExtensions(env) {
			if !reg.builtin(ext.name) {
				cands = append(cands, candidate{ext.name, "extension"})
			}
		}
	case len(command) == 1 && reg.noun(command[0]) != nil:
		for _, c := range reg.actions(command[0]) {
			cands = append(cands, candidate{strings.TrimPrefix(c.Name, command[0]+" "), c.Summary})
		}
	default:
		cmd := reg.find(strings.Join(command, " "))
		if cmd == nil {
			break
		}
		if f, ok := flagNeedingValue(cmd, prev); ok {
			cands, directive = valueCandidates(ctx, env, f.Complete, cur)
			break
		}
		if strings.HasPrefix(cur, "-") {
			cands = flagCandidates(cmd)
			break
		}
		if cmd.Args == CompleteCommands {
			cands = commandCandidates(env, reg, positionals(words[after:]))
			break
		}
		cands, directive = valueCandidates(ctx, env, cmd.Args, cur)
	}
	var b strings.Builder
	for _, c := range cands {
		if !strings.HasPrefix(c.name, cur) {
			continue
		}
		if desc && c.help != "" {
			fmt.Fprintf(&b, "%s\t%s\n", c.name, c.help)
		} else {
			fmt.Fprintf(&b, "%s\n", c.name)
		}
	}
	fmt.Fprintf(&b, ":%d\n", directive)
	io.WriteString(env.Stdout, b.String())
	return ExitOK
}

// isValueOf reports whether word is a global flag that takes the next word
// as its value.
func isValueOf(word string) bool {
	if !strings.HasPrefix(word, "--") || strings.Contains(word, "=") {
		return false
	}
	f, ok := globalFlag(strings.TrimLeft(word, "-"))
	return ok && f.Value != ""
}

func flagNeedingValue(cmd *Command, word string) (Flag, bool) {
	if !strings.HasPrefix(word, "--") || strings.Contains(word, "=") {
		return Flag{}, false
	}
	name := strings.TrimPrefix(word, "--")
	var f Flag
	var ok bool
	if cmd != nil {
		f, ok = cmd.flag(name)
	} else {
		f, ok = globalFlag(name)
	}
	return f, ok && f.Value != ""
}

func flagCandidates(cmd *Command) []candidate {
	var out []candidate
	if cmd != nil {
		for _, f := range cmd.Flags {
			out = append(out, candidate{"--" + f.Name, f.Help})
		}
	}
	for _, f := range globalFlags {
		out = append(out, candidate{"--" + f.Name, f.Help})
	}
	return out
}

// positionals are the words that are not flags or global flag values.
func positionals(words []string) []string {
	var out []string
	for i := 0; i < len(words); i++ {
		if strings.HasPrefix(words[i], "-") && words[i] != "-" {
			if isValueOf(words[i]) {
				i++
			}
			continue
		}
		out = append(out, words[i])
	}
	return out
}

// commandCandidates completes kb help: the commands, nouns and extensions,
// or after a noun, its actions.
func commandCandidates(env *Env, reg *registry, given []string) []candidate {
	var out []candidate
	switch {
	case len(given) == 0:
		for _, t := range reg.topLevel() {
			out = append(out, candidate{t.name, t.summary})
		}
		for _, ext := range discoverExtensions(env) {
			if !reg.builtin(ext.name) {
				out = append(out, candidate{ext.name, "extension"})
			}
		}
	case len(given) == 1 && reg.noun(given[0]) != nil:
		for _, c := range reg.actions(given[0]) {
			out = append(out, candidate{strings.TrimPrefix(c.Name, given[0]+" "), c.Summary})
		}
	}
	return out
}

// valueCandidates offers the candidates of one kind and the directive.
func valueCandidates(ctx context.Context, env *Env, kind Complete, cur string) ([]candidate, int) {
	switch kind {
	case CompleteFiles:
		return nil, directiveDefault
	case CompleteConfig:
		var out []candidate
		for _, k := range configKeys {
			out = append(out, candidate{k.path, k.help})
		}
		return out, directiveNoFiles
	case CompleteType, CompleteKey, CompleteTag, CompleteEntry, CompleteChange, CompleteFormat, CompleteEmit:
		return cacheCandidates(ctx, env, kind, cur), directiveNoFiles
	case CompleteStatus:
		var out []candidate
		for _, status := range changeStatuses {
			out = append(out, candidate{status, ""})
		}
		return out, directiveNoFiles
	case CompleteShell:
		return []candidate{{"bash", ""}, {"zsh", ""}, {"fish", ""}}, directiveNoFiles
	}
	return nil, directiveNoFiles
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
