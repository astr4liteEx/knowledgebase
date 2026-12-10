package check

import (
	"context"
	"fmt"
	"sort"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func (r *Runner) runBuiltin(ctx context.Context, run domain.CheckRun, def Definition, change *domain.Change, staged *stagedChange, snapshot *domain.MapWorld) domain.CheckRun {
	var problems domain.Problems
	switch def.Name {
	case "required-tags":
		required := listConfig(def.Config, "tags")
		for _, entry := range staged.Entries {
			ok := len(entry.Entry.Tags) > 0
			if len(required) > 0 {
				ok = false
				for _, tag := range entry.Entry.Tags {
					for _, want := range required {
						if tag == want {
							ok = true
						}
					}
				}
			}
			if !ok {
				problem := domain.NewProblem("required-tags", "entry has no required tag").WithEntry(entry.Entry.ID)
				problem.Command = def.Name
				problems = append(problems, problem)
			}
		}
	case "required-links":
		relation := stringConfig(def.Config, "relation")
		if relation == "" {
			relation = "related"
		}
		for _, entry := range staged.Entries {
			found := false
			for _, link := range entry.Entry.Links {
				if link.Relation == relation {
					found = true
					break
				}
			}
			if !found {
				problem := domain.NewProblem("required-links", "entry has no %q link", relation).WithEntry(entry.Entry.ID)
				problem.Command = def.Name
				problems = append(problems, problem)
			}
		}
	case "key-collisions":
		stagedCount := make(map[string]int)
		stagedIDs := make(map[string]bool)
		for _, entry := range staged.Entries {
			stagedIDs[entry.Entry.ID] = true
			for _, kv := range entry.Entry.KeyValues() {
				stagedCount[entry.Entry.Type+"\x00"+kv.Name+"\x00"+kv.Value]++
			}
		}
		for _, entry := range staged.Entries {
			for _, kv := range entry.Entry.KeyValues() {
				matches, err := r.Store.Lookup(ctx, kv.Name, []string{kv.Value}, entry.Entry.Type)
				if err != nil {
					run.Status = domain.CheckFailed
					run.Error = err.Error()
					return run
				}
				count := stagedCount[entry.Entry.Type+"\x00"+kv.Name+"\x00"+kv.Value]
				for _, match := range matches {
					for _, other := range match.Entries {
						if !stagedIDs[other.ID] {
							count++
						}
					}
				}
				if count > 1 {
					problem := domain.NewWarning("key-collisions", "key %s=%s is carried by %d entries", kv.Name, kv.Value, count).WithEntry(entry.Entry.ID)
					problem.Command = def.Name
					problems = append(problems, problem)
				}
			}
		}
	case "title-unique":
		stagedTitles := make(map[string]int)
		stagedIDs := make(map[string]bool)
		for _, entry := range staged.Entries {
			stagedIDs[entry.Entry.ID] = true
			stagedTitles[entry.Entry.Type+"\x00"+entry.Entry.Title]++
		}
		for _, entry := range staged.Entries {
			page, err := r.Store.ListEntries(ctx, store.EntryFilter{Type: entry.Entry.Type, Limit: 1000})
			if err != nil {
				run.Status = domain.CheckFailed
				run.Error = err.Error()
				return run
			}
			count := stagedTitles[entry.Entry.Type+"\x00"+entry.Entry.Title]
			for _, other := range page.Entries {
				if !stagedIDs[other.ID] && other.Title == entry.Entry.Title {
					count++
				}
			}
			if count > 1 {
				problem := domain.NewWarning("title-unique", "title %q is used by %d entries", entry.Entry.Title, count).WithEntry(entry.Entry.ID)
				problem.Command = def.Name
				problems = append(problems, problem)
			}
		}
	case "render":
		for _, entry := range staged.Entries {
			formats := []string{"markdown", "text"}
			for name := range entry.Type.Renderers {
				formats = append(formats, name)
			}
			sort.Strings(formats)
			for _, format := range formats {
				if _, p := r.Render.Render(ctx, snapshot, entry.Type, []*domain.Entry{entry.Entry}, format); p.HasErrors() {
					for _, problem := range p {
						problem.Command = def.Name
						problems = append(problems, problem)
					}
				}
			}
			for _, emit := range entry.Type.Emits {
				if _, p := r.Render.Emit(ctx, snapshot, entry.Type, entry.Entry, emit.Name, nil); p.HasErrors() {
					for _, problem := range p {
						problem.Command = def.Name
						problems = append(problems, problem)
					}
				}
			}
		}
	default:
		run.Status = domain.CheckFailed
		run.Error = fmt.Sprintf("unknown builtin check %q", def.Name)
		return run
	}
	run.Problems = problems
	run.Status = statusFromProblems(problems)
	return run
}

func statusFromProblems(problems domain.Problems) domain.CheckStatus {
	status := domain.CheckPassed
	for _, problem := range problems {
		if problem.Level == domain.LevelError {
			return domain.CheckFailed
		}
		status = domain.CheckWarned
	}
	return status
}
