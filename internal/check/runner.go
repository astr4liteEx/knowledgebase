package check

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/render"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

const (
	defaultMaxOutput   = 4 * 1024 * 1024
	defaultMaxProblems = 10000
)

// Runner resolves check sets and executes checks for one change.
type Runner struct {
	Store       *store.Store
	Render      *render.Engine
	Now         func() time.Time
	MaxOutput   int
	MaxProblems int
	TempRoot    string
	// Defaults supplies the run-time settings (parallel checks, default
	// timeout, change budget); nil uses DefaultSettings.
	Defaults func(context.Context) Settings
	// Disabled is a deployment with no policy checks (the slim container):
	// every change gets one skipped run and goes ready, and a forced change
	// gets skipped-after-force. Structural validation still runs.
	Disabled bool

	gate gate
}

// NewRunner builds a runner with the documented defaults.
func NewRunner(st *store.Store, re *render.Engine) *Runner {
	if re == nil {
		re = render.New()
	}
	return &Runner{Store: st, Render: re, Now: time.Now, MaxOutput: defaultMaxOutput, MaxProblems: defaultMaxProblems}
}

// Outcome is the check result for a change.
type Outcome struct {
	Status domain.ChangeStatus
	Runs   []domain.CheckRun
}

type stage struct {
	number int
	checks []Definition
	strict bool
	stop   bool
}

// Run executes the global and type check sets. It returns the runs and the
// status the change should take. Configuration failures are failed runs; a
// structural failure is never a check outcome.
func (r *Runner) Run(ctx context.Context, change *domain.Change, snapshot *domain.MapWorld) Outcome {
	if r.Disabled {
		return Outcome{Status: domain.ChangeReady, Runs: []domain.CheckRun{disabledRun(domain.CheckSkipped)}}
	}
	runs, definitions, strict, err := r.run(ctx, change, snapshot)
	if err != nil {
		return Outcome{Status: domain.ChangeFailed, Runs: []domain.CheckRun{r.configFailure(err)}}
	}
	return Outcome{Status: EvaluateStrict(runs, definitions, strict), Runs: runs}
}

// RunPostForce executes checks after a forced apply. The change stays applied;
// the returned runs use the -after-force statuses.
func (r *Runner) RunPostForce(ctx context.Context, change *domain.Change, snapshot *domain.MapWorld) Outcome {
	if r.Disabled {
		return Outcome{Status: domain.ChangeApplied, Runs: []domain.CheckRun{disabledRun(domain.CheckSkippedAfterForce)}}
	}
	runs, _, _, err := r.run(ctx, change, snapshot)
	if err != nil {
		run := r.configFailure(err)
		run.Status = domain.CheckFailedAfterForce
		return Outcome{Status: domain.ChangeApplied, Runs: []domain.CheckRun{run}}
	}
	for i := range runs {
		runs[i].Status = afterForce(runs[i].Status)
	}
	return Outcome{Status: domain.ChangeApplied, Runs: runs}
}

// disabledRun is the one run a deployment with checks off records.
func disabledRun(status domain.CheckStatus) domain.CheckRun {
	return domain.CheckRun{
		Name: "checks", Stage: 0, Status: status,
		Error: "policy checks are disabled in this deployment",
	}
}

// RunDefinition executes one check against a change, for the admin test action.
func (r *Runner) RunDefinition(ctx context.Context, change *domain.Change, snapshot *domain.MapWorld, def Definition) domain.CheckRun {
	if r.Render == nil {
		r.Render = render.New()
	}
	staged, err := r.prepare(ctx, change, snapshot)
	if err != nil {
		return r.failedRun(def.Name, 1, err)
	}
	if err := r.gate.acquire(ctx, r.CurrentSettings(ctx).Workers); err != nil {
		return r.failedRun(def.Name, 1, fmt.Errorf("check did not start: %w", err))
	}
	defer r.gate.release()
	return r.runOne(ctx, def, 1, change, snapshot, staged)
}

// Plan lists the check runs a change will execute as queued-after-force. The
// force path persists these before applying so a restart can resume them.
func (r *Runner) Plan(ctx context.Context, change *domain.Change, snapshot *domain.MapWorld) []domain.CheckRun {
	definitions, err := Definitions(ctx, r.Store)
	if err != nil {
		return []domain.CheckRun{{Name: "configuration", Stage: 1, Status: domain.CheckQueuedAfterForce}}
	}
	stages, _, err := r.stages(ctx, change, snapshot, definitions)
	if err != nil {
		return []domain.CheckRun{{Name: "configuration", Stage: 1, Status: domain.CheckQueuedAfterForce}}
	}
	var runs []domain.CheckRun
	for _, st := range stages {
		for _, def := range st.checks {
			runs = append(runs, domain.CheckRun{
				Name: def.Name, Stage: st.number, Status: domain.CheckQueuedAfterForce,
			})
		}
	}
	if len(runs) == 0 {
		runs = append(runs, domain.CheckRun{Name: "checks", Stage: 0, Status: domain.CheckSkippedAfterForce})
	}
	return runs
}

func (r *Runner) run(ctx context.Context, change *domain.Change, snapshot *domain.MapWorld) ([]domain.CheckRun, map[string]Definition, bool, error) {
	if r.Render == nil {
		r.Render = render.New()
	}
	definitions, err := Definitions(ctx, r.Store)
	if err != nil {
		return nil, nil, false, err
	}
	stages, strict, err := r.stages(ctx, change, snapshot, definitions)
	if err != nil {
		return nil, nil, false, err
	}
	staged, err := r.prepare(ctx, change, snapshot)
	if err != nil {
		return nil, nil, false, err
	}
	var all []domain.CheckRun
	stop := false
	for _, st := range stages {
		if stop {
			break
		}
		stageRuns := r.runStage(ctx, st, change, snapshot, staged)
		all = append(all, stageRuns...)
		if st.stop {
			for _, run := range stageRuns {
				if run.Status == domain.CheckFailed || (run.Status == domain.CheckWarned && st.strict) {
					stop = true
					break
				}
			}
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Stage != all[j].Stage {
			return all[i].Stage < all[j].Stage
		}
		return all[i].Name < all[j].Name
	})
	return all, definitions, strict, nil
}

func (r *Runner) stages(ctx context.Context, change *domain.Change, snapshot *domain.MapWorld, definitions map[string]Definition) ([]stage, bool, error) {
	var stages []stage
	number := 1
	strict := false
	addSet := func(name string) error {
		set, err := SetByName(ctx, r.Store, name)
		if err != nil {
			return fmt.Errorf("check set %q: %w", name, err)
		}
		if set.Strict {
			strict = true
		}
		for _, stageNames := range set.Stages {
			st := stage{number: number, strict: set.Strict, stop: set.StopOnError}
			for _, checkName := range stageNames {
				def, ok := definitions[checkName]
				if !ok {
					return fmt.Errorf("check set %q references unknown check %q", name, checkName)
				}
				st.checks = append(st.checks, def)
			}
			stages = append(stages, st)
			number++
		}
		return nil
	}

	typeNames := make(map[string]bool)
	for _, op := range change.Ops {
		if op.After != nil {
			typeNames[op.After.Type] = true
		}
		if op.Before != nil {
			typeNames[op.Before.Type] = true
		}
	}
	names := make([]string, 0, len(typeNames))
	for name := range typeNames {
		names = append(names, name)
	}
	sort.Strings(names)
	typeList := make([]*domain.Type, 0, len(names))
	inheritGlobal := len(names) == 0
	for _, name := range names {
		typ, ok := snapshot.Type(name)
		if !ok {
			return nil, false, fmt.Errorf("type %q is not registered", name)
		}
		typeList = append(typeList, typ)
		if typ.Checks.Inherits() {
			inheritGlobal = true
		}
	}

	global := "baseline"
	if value, ok, err := r.Store.Setting(ctx, "checks.global_set"); err != nil {
		return nil, false, err
	} else if ok {
		global = value
	}
	if inheritGlobal && global != "" && global != "none" {
		if err := addSet(global); err != nil {
			return nil, false, err
		}
	}
	for _, typ := range typeList {
		if typ.Checks.Set == "" {
			return nil, false, fmt.Errorf("type %q has no check set", typ.Name)
		}
		if err := addSet(typ.Checks.Set); err != nil {
			return nil, false, err
		}
	}
	return stages, strict, nil
}

func (r *Runner) runStage(ctx context.Context, st stage, change *domain.Change, snapshot *domain.MapWorld, staged *stagedChange) []domain.CheckRun {
	runs := make([]domain.CheckRun, len(st.checks))
	var wg sync.WaitGroup
	for i, def := range st.checks {
		wg.Add(1)
		go func(i int, def Definition) {
			defer wg.Done()
			// The gate is shared by every change, so the workers setting
			// bounds all running checks, not only this stage's.
			if err := r.gate.acquire(ctx, r.CurrentSettings(ctx).Workers); err != nil {
				runs[i] = r.failedRun(def.Name, st.number, fmt.Errorf("check did not start: %w", err))
				return
			}
			defer r.gate.release()
			runs[i] = r.runOne(ctx, def, st.number, change, snapshot, staged)
		}(i, def)
	}
	wg.Wait()
	return runs
}

func (r *Runner) runOne(ctx context.Context, def Definition, stageNumber int, change *domain.Change, snapshot *domain.MapWorld, staged *stagedChange) domain.CheckRun {
	run := domain.CheckRun{
		Name: def.Name, Stage: stageNumber, Status: domain.CheckRunning,
		StartedAt: r.now().UTC().Format(time.RFC3339),
	}
	if !def.Enabled {
		run.Status = domain.CheckSkipped
		return r.finishRun(run)
	}
	switch def.Kind {
	case KindBuiltin:
		run = r.runBuiltin(ctx, run, def, change, staged, snapshot)
	case KindCommand:
		run = r.runCommand(ctx, run, def, change, snapshot, staged)
	case KindHTTP:
		run = r.runHTTP(ctx, run, def, change, staged)
	default:
		run.Status = domain.CheckFailed
		run.Error = "unknown check kind " + string(def.Kind)
	}
	return r.finishRun(run)
}

// finishRun stamps the run with the runner's clock, so records are
// deterministic under a test clock.
func (r *Runner) finishRun(run domain.CheckRun) domain.CheckRun {
	if run.StartedAt == "" {
		run.StartedAt = r.now().UTC().Format(time.RFC3339)
	}
	if run.FinishedAt == "" {
		run.FinishedAt = r.now().UTC().Format(time.RFC3339)
	}
	return run
}

// EvaluateStrict applies strict warnings and required/optional rules.
func EvaluateStrict(runs []domain.CheckRun, definitions map[string]Definition, strict bool) domain.ChangeStatus {
	status := domain.ChangeReady
	for _, run := range runs {
		def, ok := definitions[run.Name]
		if !ok || !def.Required || run.Status == domain.CheckSkipped {
			continue
		}
		switch run.Status {
		case domain.CheckFailed:
			if run.Error != "" {
				return domain.ChangeFailed
			}
			status = domain.ChangeBlocked
		case domain.CheckWarned:
			if strict {
				status = domain.ChangeBlocked
			}
		}
	}
	return status
}

func afterForce(status domain.CheckStatus) domain.CheckStatus {
	switch status {
	case domain.CheckPassed:
		return domain.CheckPassedAfterForce
	case domain.CheckWarned:
		return domain.CheckWarnedAfterForce
	case domain.CheckFailed:
		return domain.CheckFailedAfterForce
	case domain.CheckSkipped:
		return domain.CheckSkippedAfterForce
	default:
		return domain.CheckQueuedAfterForce
	}
}

func (r *Runner) failedRun(name string, stage int, err error) domain.CheckRun {
	now := r.now().UTC().Format(time.RFC3339)
	return domain.CheckRun{
		Name: name, Stage: stage, Status: domain.CheckFailed,
		Error: err.Error(), StartedAt: now, FinishedAt: now,
	}
}

func (r *Runner) configFailure(err error) domain.CheckRun {
	return r.failedRun("configuration", 1, err)
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) maxOutput() int {
	if r.MaxOutput <= 0 {
		return defaultMaxOutput
	}
	return r.MaxOutput
}

func (r *Runner) maxProblems() int {
	if r.MaxProblems <= 0 {
		return defaultMaxProblems
	}
	return r.MaxProblems
}

func (r *Runner) prepare(ctx context.Context, change *domain.Change, snapshot *domain.MapWorld) (*stagedChange, error) {
	staged := &stagedChange{Change: change, Types: []domain.Type{}, Entries: []stagedEntry{}, Removed: []domain.Entry{}}
	typeSeen := map[string]bool{}
	var manifestTypes []domain.Type
	addType := func(name string) (*domain.Type, error) {
		typ, ok := snapshot.Type(name)
		if !ok {
			return nil, fmt.Errorf("type %q is not registered", name)
		}
		if !typeSeen[name] {
			typeSeen[name] = true
			manifestTypes = append(manifestTypes, *typ)
		}
		return typ, nil
	}
	for i := range change.Ops {
		op := &change.Ops[i]
		if op.Before != nil {
			if _, err := addType(op.Before.Type); err != nil {
				return nil, err
			}
		}
		if op.After == nil {
			if op.Before != nil {
				staged.Removed = append(staged.Removed, *op.Before)
			}
			continue
		}
		typ, err := addType(op.After.Type)
		if err != nil {
			return nil, err
		}
		md, p := r.Render.Render(ctx, snapshot, typ, []*domain.Entry{op.After}, "markdown")
		if p.HasErrors() {
			return nil, fmt.Errorf("render %s markdown: %s", op.After.ID, p.Error())
		}
		txt, p := r.Render.Render(ctx, snapshot, typ, []*domain.Entry{op.After}, "text")
		if p.HasErrors() {
			return nil, fmt.Errorf("render %s text: %s", op.After.ID, p.Error())
		}
		data, err := json.Marshal(op.After)
		if err != nil {
			return nil, err
		}
		staged.Entries = append(staged.Entries, stagedEntry{
			Entry: op.After, Type: typ, Markdown: md, Text: txt, JSON: data,
		})
	}
	sort.Slice(manifestTypes, func(i, j int) bool { return manifestTypes[i].Name < manifestTypes[j].Name })
	sort.Slice(staged.Entries, func(i, j int) bool { return staged.Entries[i].Entry.ID < staged.Entries[j].Entry.ID })
	sort.Slice(staged.Removed, func(i, j int) bool { return staged.Removed[i].ID < staged.Removed[j].ID })
	staged.Types = manifestTypes
	manifest := domain.CheckInput{
		Kind: domain.KindCheckInput, SchemaVersion: domain.SchemaVersion,
		Change:  domain.CheckInputChange{ID: change.ID, Message: change.Message, Author: change.Author.Name},
		Types:   manifestTypes,
		Entries: []domain.Entry{},
		Removed: staged.Removed,
	}
	for _, entry := range staged.Entries {
		manifest.Entries = append(manifest.Entries, *entry.Entry)
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	staged.Manifest = manifestData
	return staged, nil
}

type stagedChange struct {
	Change   *domain.Change
	Types    []domain.Type
	Entries  []stagedEntry
	Removed  []domain.Entry
	Manifest []byte
}

type stagedEntry struct {
	Entry    *domain.Entry
	Type     *domain.Type
	Markdown string
	Text     string
	JSON     []byte
}

func (s *stagedChange) write(dir string) error {
	if err := os.MkdirAll(dir+"/entries", 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(dir+"/change.json", s.Manifest, 0o600); err != nil {
		return err
	}
	for _, entry := range s.Entries {
		base := dir + "/entries/" + entry.Entry.ID
		if err := os.WriteFile(base+".json", entry.JSON, 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(base+".md", []byte(entry.Markdown), 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(base+".txt", []byte(entry.Text), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (s *stagedChange) files(format string) []string {
	var files []string
	for _, entry := range s.Entries {
		switch format {
		case "markdown":
			files = append(files, "entries/"+entry.Entry.ID+".md")
		case "text":
			files = append(files, "entries/"+entry.Entry.ID+".txt")
		case "records":
			files = append(files, "entries/"+entry.Entry.ID+".json")
		}
	}
	sort.Strings(files)
	return files
}

func stringConfig(m map[string]any, key string) string {
	value, _ := m[key].(string)
	return value
}

func listConfig(m map[string]any, key string) []string {
	value, ok := m[key]
	if !ok {
		return nil
	}
	list, _ := stringList(value)
	return list
}
