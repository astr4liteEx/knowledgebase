package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// Triggers name what started a backup.
const (
	TriggerSchedule = "schedule"
	TriggerStart    = "start"
	TriggerManual   = "manual"
	TriggerCLI      = "cli"
)

// ErrBusy means a backup is already running.
var ErrBusy = errors.New("backup: a backup is already running")

// retryAfterFailure is how soon the scheduler tries again after a failed
// scheduled backup, instead of waiting a whole interval.
const retryAfterFailure = time.Hour

// hookOutputStored caps the post-backup output kept with the last run.
const hookOutputStored = 4 * 1024

// Config is the backup schedule: the backup.* application settings.
type Config struct {
	Enabled bool          `json:"enabled"`
	Dir     string        `json:"dir"`
	Every   time.Duration `json:"every"`
	Keep    int           `json:"keep"`
	OnStart bool          `json:"on_start"`
}

// Manager takes backups on request and on the schedule. One backup runs at a
// time: a manual backup and the scheduler share one lock.
type Manager struct {
	store    *store.Store
	settings func(context.Context) (Config, error)
	after    string
	log      *slog.Logger

	// HookTimeout bounds the post-backup command; zero is HookTimeout.
	HookTimeout time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Timer returns a channel that fires after d. It is the scheduler's
	// only timer, so tests can drive the schedule; nil is time.After.
	Timer func(d time.Duration) <-chan time.Time
	// OnChange, when set, runs after a backup starts and after it finishes,
	// once its result and post-backup command are recorded, so open status
	// views can read the status again. It must be quick. Set it before
	// Start.
	OnChange func()

	lock    sync.Mutex
	mu      sync.Mutex
	running *Running
	started time.Time
	ctx     context.Context
	wake    chan struct{}
	wg      sync.WaitGroup
}

// Running describes the backup in progress.
type Running struct {
	Trigger string    `json:"trigger"`
	Since   time.Time `json:"since"`
}

// NewManager builds a manager. settings reads the current schedule; after is
// the post-backup command from the process configuration ("" for none).
func NewManager(st *store.Store, settings func(context.Context) (Config, error), after string, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Manager{
		store: st, settings: settings, after: strings.TrimSpace(after), log: logger,
		wake: make(chan struct{}, 1),
	}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

func (m *Manager) baseContext() context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

// After returns the post-backup command.
func (m *Manager) After() string { return m.after }

// Run takes a backup now and waits for it, including the post-backup command.
// It returns ErrBusy when another backup is running. A failed backup is a
// result with status failed, not an error.
func (m *Manager) Run(ctx context.Context, trigger string, actor store.Actor) (store.BackupRun, error) {
	if !m.lock.TryLock() {
		return store.BackupRun{}, ErrBusy
	}
	defer m.lock.Unlock()
	return m.run(ctx, trigger, actor, m.begin(trigger)), nil
}

// Trigger starts a backup in the background, for the admin UI and the API.
// It returns ErrBusy when another backup is running.
func (m *Manager) Trigger(trigger string, actor store.Actor) error {
	if !m.lock.TryLock() {
		return ErrBusy
	}
	start := m.begin(trigger)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer m.lock.Unlock()
		m.run(m.baseContext(), trigger, actor, start)
	}()
	return nil
}

// begin marks a backup as running as soon as its lock is taken, before
// Trigger returns, so Running never says nothing runs while a second
// backup is refused as busy.
func (m *Manager) begin(trigger string) time.Time {
	start := m.now()
	m.setRunning(&Running{Trigger: trigger, Since: start})
	return start
}

// Running returns the backup in progress, or nil.
func (m *Manager) Running() *Running {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running == nil {
		return nil
	}
	copied := *m.running
	return &copied
}

func (m *Manager) setRunning(r *Running) {
	m.mu.Lock()
	m.running = r
	m.mu.Unlock()
	if m.OnChange != nil {
		m.OnChange()
	}
}

// run takes the backup begun at start; the caller holds the lock.
func (m *Manager) run(ctx context.Context, trigger string, actor store.Actor, start time.Time) store.BackupRun {
	defer m.setRunning(nil)
	if actor.ID == "" {
		actor = store.Actor{ID: "backup", Name: "backup " + trigger}
	}
	run := store.BackupRun{Trigger: trigger, StartedAt: start.Format(time.RFC3339)}
	cfg, err := m.settings(ctx)
	if err != nil {
		run.Status, run.Error = store.BackupFailed, "read backup settings: "+err.Error()
		run.FinishedAt = m.now().Format(time.RFC3339)
		m.record(ctx, run, actor)
		return run
	}
	run.Dir = cfg.Dir
	info, err := Snapshot(ctx, m.store, cfg.Dir, SnapshotName(start))
	if err != nil {
		run.Status, run.Error = store.BackupFailed, err.Error()
		run.FinishedAt = m.now().Format(time.RFC3339)
		m.log.Error("backup failed", "trigger", trigger, "dir", cfg.Dir, "error", err)
		m.record(ctx, run, actor)
		return run
	}
	run.Status, run.Name, run.Bytes, run.SHA256 = store.BackupOK, info.Name, info.Bytes, info.SHA256
	pruned, err := Prune(cfg.Dir, cfg.Keep)
	run.Pruned = pruned
	if err != nil {
		run.Error = "prune: " + err.Error()
		m.log.Error("backup prune failed", "dir", cfg.Dir, "error", err)
	}
	run.FinishedAt = m.now().Format(time.RFC3339)
	if m.after != "" {
		run.Hook = store.HookRunning
	}
	m.log.Info("backup", "trigger", trigger, "name", info.Name, "bytes", info.Bytes,
		"pruned", len(pruned), "duration_ms", m.now().Sub(start).Milliseconds())
	m.record(ctx, run, actor)
	if m.after == "" {
		return run
	}
	result := RunHook(ctx, m.after, info.Path, m.HookTimeout)
	run.Hook, run.HookError = result.Status, result.Error
	run.HookOutput = truncate(result.Output, hookOutputStored)
	for _, line := range strings.Split(strings.TrimRight(result.Output, "\n"), "\n") {
		if line != "" {
			m.log.Info("backup hook output", "name", info.Name, "line", line)
		}
	}
	if result.Status == store.HookOK {
		m.log.Info("backup hook", "name", info.Name, "status", result.Status, "duration_ms", result.Duration.Milliseconds())
		m.recordHook(ctx, run, nil)
	} else {
		m.log.Error("backup hook failed", "name", info.Name, "error", result.Error)
		m.recordHook(ctx, run, &store.AuditEntry{
			ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
			Action: "backup.hook", Target: info.Name, Detail: auditDetail(run),
		})
	}
	return run
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "\n[output truncated]"
}

func auditDetail(run store.BackupRun) string {
	detail := map[string]any{"trigger": run.Trigger, "status": run.Status}
	if run.Name != "" {
		detail["name"], detail["bytes"], detail["sha256"] = run.Name, run.Bytes, run.SHA256
	}
	if run.Error != "" {
		detail["error"] = run.Error
	}
	if len(run.Pruned) > 0 {
		detail["pruned"] = run.Pruned
	}
	if run.HookError != "" {
		detail["hook_error"] = run.HookError
	}
	data, _ := json.Marshal(detail)
	return string(data)
}

// record stores the run and audits it. A read-only store (knowledgebase-server backup
// now) keeps no status; its output is the record.
func (m *Manager) record(ctx context.Context, run store.BackupRun, actor store.Actor) {
	if m.store == nil || m.store.ReadOnly() {
		return
	}
	action := "backup.create"
	target := run.Name
	if run.Status != store.BackupOK {
		action, target = "backup.fail", run.Dir
	}
	audit := &store.AuditEntry{
		ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID,
		Action: action, Target: target, Detail: auditDetail(run),
	}
	if err := m.store.RecordBackup(context.WithoutCancel(ctx), run, audit); err != nil {
		m.log.Error("record backup status", "error", err)
	}
}

func (m *Manager) recordHook(ctx context.Context, run store.BackupRun, audit *store.AuditEntry) {
	if m.store == nil || m.store.ReadOnly() {
		return
	}
	if err := m.store.RecordBackup(context.WithoutCancel(ctx), run, audit); err != nil {
		m.log.Error("record backup hook status", "error", err)
	}
}

// Start runs the scheduler until ctx ends. Backups started by Trigger use
// ctx too, so shutting down cancels a backup in progress.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.started = m.now()
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.loop(ctx)
	}()
}

// Wait waits for the scheduler and any triggered backup to stop.
func (m *Manager) Wait() { m.wg.Wait() }

// Reschedule makes the scheduler read the settings again, after an admin
// changed them.
func (m *Manager) Reschedule() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) wait(d time.Duration) <-chan time.Time {
	if m.Timer != nil {
		return m.Timer(d)
	}
	return time.After(d)
}

func (m *Manager) loop(ctx context.Context) {
	if cfg, err := m.settings(ctx); err == nil && cfg.Enabled && cfg.OnStart {
		if _, err := m.Run(ctx, TriggerStart, store.Actor{}); err != nil && !errors.Is(err, ErrBusy) {
			m.log.Error("backup on start", "error", err)
		}
	}
	for {
		next, ok := m.Next(ctx)
		var timer <-chan time.Time
		if ok {
			d := next.Sub(m.now())
			if d < 0 {
				d = 0
			}
			timer = m.wait(d)
		}
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-timer:
			if _, err := m.Run(ctx, TriggerSchedule, store.Actor{}); err != nil && !errors.Is(err, ErrBusy) {
				m.log.Error("scheduled backup", "error", err)
			}
		}
	}
}

// Next returns when the scheduler will take the next backup: an interval
// after the last attempt (or after the server started, before any attempt),
// or an hour after a failed attempt. ok is false when the schedule is off.
func (m *Manager) Next(ctx context.Context) (time.Time, bool) {
	cfg, err := m.settings(ctx)
	if err != nil || !cfg.Enabled || cfg.Every <= 0 {
		return time.Time{}, false
	}
	m.mu.Lock()
	anchor := m.started
	m.mu.Unlock()
	if anchor.IsZero() {
		anchor = m.now()
	}
	if m.store != nil {
		if last, _, err := m.store.BackupRuns(ctx); err == nil && last != nil {
			if t, err := time.Parse(time.RFC3339, last.StartedAt); err == nil {
				if last.Status != store.BackupOK {
					retry := retryAfterFailure
					if cfg.Every < retry {
						retry = cfg.Every
					}
					return t.Add(retry), true
				}
				return t.Add(cfg.Every), true
			}
		}
	}
	return anchor.Add(cfg.Every), true
}

// Overview is the backup state the settings page, dashboard and API show.
type Overview struct {
	Config    Config           `json:"config"`
	After     string           `json:"after,omitempty"`
	Running   *Running         `json:"running,omitempty"`
	Last      *store.BackupRun `json:"last,omitempty"`
	LastOK    *store.BackupRun `json:"last_ok,omitempty"`
	Next      *time.Time       `json:"next,omitempty"`
	Backups   []Info           `json:"backups"`
	ListError string           `json:"list_error,omitempty"`
	Warnings  []string         `json:"warnings"`
}

// Overview reads the schedule, the last runs, the backup list and the
// warnings.
func (m *Manager) Overview(ctx context.Context) (*Overview, error) {
	cfg, err := m.settings(ctx)
	if err != nil {
		return nil, err
	}
	out := &Overview{Config: cfg, After: m.after, Running: m.Running(), Backups: []Info{}, Warnings: []string{}}
	if m.store != nil {
		last, lastOK, err := m.store.BackupRuns(ctx)
		if err != nil {
			return nil, err
		}
		out.Last, out.LastOK = last, lastOK
	}
	if next, ok := m.Next(ctx); ok {
		out.Next = &next
	}
	backups, err := List(cfg.Dir)
	if err != nil {
		out.ListError = err.Error()
	} else {
		out.Backups = backups
	}
	out.Warnings = m.warnings(cfg, out)
	return out, nil
}

func (m *Manager) warnings(cfg Config, o *Overview) []string {
	out := []string{}
	now := m.now()
	if o.Last != nil && o.Last.Status != store.BackupOK {
		out = append(out, fmt.Sprintf("The last backup failed at %s: %s", shortStamp(o.Last.StartedAt), o.Last.Error))
	}
	if o.Last != nil && o.Last.Status == store.BackupOK && o.Last.Error != "" {
		out = append(out, fmt.Sprintf("The last backup succeeded but reported: %s", o.Last.Error))
	}
	if o.Last != nil && o.Last.Hook == store.HookFailed {
		out = append(out, fmt.Sprintf("The post-backup command failed for %s: %s", o.Last.Name, o.Last.HookError))
	}
	if cfg.Enabled && cfg.Every > 0 {
		if o.LastOK != nil {
			if t, err := time.Parse(time.RFC3339, o.LastOK.StartedAt); err == nil && now.Sub(t) > 2*cfg.Every {
				out = append(out, fmt.Sprintf("The last successful backup is %s old, more than two intervals (%s).", age(now.Sub(t)), FormatDuration(cfg.Every)))
			}
		} else {
			m.mu.Lock()
			started := m.started
			m.mu.Unlock()
			if !started.IsZero() && now.Sub(started) > 2*cfg.Every {
				out = append(out, "No backup has been taken yet. Use Back up now, or check the backup settings.")
			}
		}
	}
	if o.ListError != "" {
		out = append(out, "The backup directory cannot be read: "+o.ListError)
	}
	return out
}

// FormatDuration writes a schedule interval the way settings take it: 24h,
// 90m or 1h30m rather than Go's 24h0m0s.
func FormatDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return "0s"
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0 && d > time.Hour:
		return fmt.Sprintf("%dh%dm", d/time.Hour, (d%time.Hour)/time.Minute)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	default:
		return d.String()
	}
}

func shortStamp(value string) string {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func age(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// PreMigration takes the backup that must exist before migrations change an
// existing database. dir is the backup directory.
func PreMigration(ctx context.Context, m store.Migration, dir string, now time.Time) (Info, error) {
	if m.Snapshot == nil {
		return Info{}, fmt.Errorf("backup: no snapshot function for the pre-migration backup")
	}
	return Snapshot(ctx, SourceFunc(m.Snapshot), dir, PreMigrationName(now, m.From, m.To))
}
