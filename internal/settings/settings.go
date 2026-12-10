// Package settings resolves knowledgebase-server's settings and says where each value
// comes from. Application settings (the backup schedule, check defaults and
// the global check set) are stored in the database and edited in the admin
// UI; they lie over the process configuration, which is built-in defaults,
// then the YAML file, then environment variables, then flags. Process
// settings (listen address, data directory, base URL, logging, limits and
// the post-backup command) are read-only here and need a restart. See
// .design/13-operations.md.
package settings

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// Source is the layer that set a value.
type Source string

// The layers, lowest first.
const (
	SourceDefault  Source = "default"
	SourceFile     Source = "file"
	SourceEnv      Source = "env"
	SourceFlag     Source = "flag"
	SourceDatabase Source = "database"
	SourceFixed    Source = "fixed"
)

// Kind is a setting's value type.
type Kind string

// Setting kinds.
const (
	KindBool     Kind = "bool"
	KindInt      Kind = "int"
	KindDuration Kind = "duration"
	KindPath     Kind = "path"
	KindString   Kind = "string"
	KindCheckSet Kind = "check-set"
	KindSize     Kind = "size"
	KindCommand  Kind = "command"
)

// Scopes: application settings live in the database; process settings live
// in the configuration and need a restart.
const (
	ScopeApplication = "application"
	ScopeProcess     = "process"
)

// The application setting keys.
const (
	BackupEnabled       = "backup.enabled"
	BackupDir           = "backup.dir"
	BackupEvery         = "backup.every"
	BackupKeep          = "backup.keep"
	BackupOnStart       = "backup.on_start"
	ChecksWorkers       = "checks.workers"
	ChecksTimeout       = "checks.timeout"
	ChecksChangeBudget  = "checks.change_budget"
	ChecksGlobalSet     = "checks.global_set"
	ReviewFourEyes      = "review.four_eyes"
	SiteName            = "site_name"
	defaultBackupDir    = "/backups"
	defaultGlobalSet    = "baseline"
	defaultSiteName     = "knowledgebase"
	minimumBackupPeriod = time.Hour
)

// Def describes one application setting.
type Def struct {
	Key         string
	Group       string
	Title       string
	Description string
	Kind        Kind
	Default     string
	// Editable is false for a setting that is fixed in this version.
	Editable bool
	min, max int64
}

var defs = []Def{
	{Key: BackupEnabled, Group: "backups", Title: "Scheduled backups", Kind: KindBool, Default: "true", Editable: true,
		Description: "Take backups on the schedule. Back up now works either way."},
	{Key: BackupDir, Group: "backups", Title: "Backup directory", Kind: KindPath, Default: defaultBackupDir, Editable: true,
		Description: "An absolute path the server user can write, ideally on another filesystem. It is created (0700) at the first backup."},
	{Key: BackupEvery, Group: "backups", Title: "Interval", Kind: KindDuration, Default: "24h", Editable: true,
		Description: "Time between scheduled backups, at least 1h.", min: int64(minimumBackupPeriod), max: int64(30 * 24 * time.Hour)},
	{Key: BackupKeep, Group: "backups", Title: "Keep", Kind: KindInt, Default: "14", Editable: true,
		Description: "Backups to keep; older ones are deleted after each backup. Pre-migration backups are kept apart.", min: 1, max: 1000},
	{Key: BackupOnStart, Group: "backups", Title: "Back up on start", Kind: KindBool, Default: "false", Editable: true,
		Description: "Take a backup each time the server starts."},
	{Key: ChecksWorkers, Group: "checks", Title: "Parallel checks", Kind: KindInt, Default: "2", Editable: true,
		Description: "Checks that run at the same time across all changes. Raise it only after measuring check memory.", min: 1, max: 16},
	{Key: ChecksTimeout, Group: "checks", Title: "Per-check timeout", Kind: KindDuration, Default: "120s", Editable: true,
		Description: "The timeout of a check that does not set its own.", min: int64(time.Second), max: int64(time.Hour)},
	{Key: ChecksChangeBudget, Group: "checks", Title: "Change budget", Kind: KindDuration, Default: "10m", Editable: true,
		Description: "The longest all checks of one change may take.", min: int64(10 * time.Second), max: int64(6 * time.Hour)},
	{Key: ChecksGlobalSet, Group: "checks", Title: "Global check set", Kind: KindCheckSet, Default: defaultGlobalSet, Editable: true,
		Description: "The check set every inheriting type runs first, or none."},
	{Key: ReviewFourEyes, Group: "review", Title: "Require another reviewer", Kind: KindBool, Default: "false", Editable: true,
		Description: "Prevent a principal from approving or forcing its own change. Admin imports remain a separate audited exception."},
	{Key: SiteName, Group: "site", Title: "Site name", Kind: KindString, Default: defaultSiteName, Editable: false,
		Description: "Fixed in v1."},
}

// Defs returns the application settings in display order.
func Defs() []Def { return append([]Def(nil), defs...) }

// DefFor returns one application setting's definition.
func DefFor(key string) (Def, bool) {
	for _, def := range defs {
		if def.Key == key {
			return def, true
		}
	}
	return Def{}, false
}

// Layered is a value from the process configuration and the layer that set
// it.
type Layered struct {
	Value  string
	Source Source
}

// Base is the configuration below the database for application settings,
// keyed by setting key. A missing key uses the built-in default.
type Base map[string]Layered

// Item is one effective setting as the API and the admin UI show it.
type Item struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Default     string `json:"default,omitempty"`
	Source      Source `json:"source"`
	Scope       string `json:"scope"`
	Kind        Kind   `json:"kind"`
	Group       string `json:"group"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Editable    bool   `json:"editable"`
	Restart     bool   `json:"restart,omitempty"`
	// Below is the value the database would fall back to: the file,
	// environment or default value under a database setting.
	Below *Layered `json:"-"`
}

// Snapshot is the effective settings at one moment.
type Snapshot struct {
	Items []Item
	index map[string]int
}

// Get returns one setting.
func (s *Snapshot) Get(key string) (Item, bool) {
	if s == nil {
		return Item{}, false
	}
	i, ok := s.index[key]
	if !ok {
		return Item{}, false
	}
	return s.Items[i], true
}

// String returns a setting's value, or the built-in default when unknown.
func (s *Snapshot) String(key string) string {
	if item, ok := s.Get(key); ok {
		return item.Value
	}
	def, _ := DefFor(key)
	return def.Default
}

// Bool returns a boolean setting.
func (s *Snapshot) Bool(key string) bool {
	value, err := strconv.ParseBool(s.String(key))
	return err == nil && value
}

// Int returns an integer setting.
func (s *Snapshot) Int(key string) int {
	value, err := strconv.Atoi(s.String(key))
	if err != nil {
		def, _ := DefFor(key)
		value, _ = strconv.Atoi(def.Default)
	}
	return value
}

// Duration returns a duration setting.
func (s *Snapshot) Duration(key string) time.Duration {
	value, err := time.ParseDuration(s.String(key))
	if err != nil {
		def, _ := DefFor(key)
		value, _ = time.ParseDuration(def.Default)
	}
	return value
}

// Values returns every effective value by key.
func (s *Snapshot) Values() map[string]string {
	out := make(map[string]string, len(s.Items))
	for _, item := range s.Items {
		out[item.Key] = item.Value
	}
	return out
}

// Group returns the items of one group in display order.
func (s *Snapshot) Group(group string) []Item {
	var out []Item
	for _, item := range s.Items {
		if item.Group == group {
			out = append(out, item)
		}
	}
	return out
}

// Checks returns the check runner's settings.
func (s *Snapshot) Checks() check.Settings {
	return check.Settings{
		Workers:      s.Int(ChecksWorkers),
		Timeout:      s.Duration(ChecksTimeout),
		ChangeBudget: s.Duration(ChecksChangeBudget),
	}
}

// Resolver reads and writes settings.
type Resolver struct {
	store   *store.Store
	base    Base
	process []Item
}

// New builds a resolver over a store. base is the configuration layer under
// the database; process lists the read-only process settings to report.
func New(st *store.Store, base Base, process []Item) *Resolver {
	if base == nil {
		base = Base{}
	}
	return &Resolver{store: st, base: base, process: process}
}

// Snapshot reads the effective settings: application settings first, in
// definition order, then the process settings.
func (r *Resolver) Snapshot(ctx context.Context) (*Snapshot, error) {
	stored := map[string]string{}
	if r.store != nil {
		var err error
		stored, err = r.store.Settings(ctx)
		if err != nil {
			return nil, err
		}
	}
	return r.snapshotFrom(stored), nil
}

func (r *Resolver) snapshotFrom(stored map[string]string) *Snapshot {
	snap := &Snapshot{index: make(map[string]int)}
	for _, def := range defs {
		below := Layered{Value: def.Default, Source: SourceDefault}
		if layered, ok := r.base[def.Key]; ok && layered.Source != "" {
			below = layered
		}
		item := Item{
			Key: def.Key, Value: below.Value, Default: def.Default, Source: below.Source,
			Scope: ScopeApplication, Kind: def.Kind, Group: def.Group, Title: def.Title,
			Description: def.Description, Editable: def.Editable,
		}
		if !def.Editable {
			item.Value, item.Source = def.Default, SourceFixed
		} else if value, ok := stored[def.Key]; ok && ValidateStatic(def.Key, value) == nil {
			copied := below
			item.Below = &copied
			item.Value, item.Source = value, SourceDatabase
		}
		snap.index[item.Key] = len(snap.Items)
		snap.Items = append(snap.Items, item)
	}
	for _, item := range r.process {
		item.Scope, item.Editable, item.Restart = ScopeProcess, false, true
		snap.index[item.Key] = len(snap.Items)
		snap.Items = append(snap.Items, item)
	}
	return snap
}

// FieldErrors maps setting keys to what is wrong with the submitted value.
type FieldErrors map[string]string

func (e FieldErrors) Error() string {
	keys := make([]string, 0, len(e))
	for key := range e {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+": "+e[key])
	}
	return "invalid settings: " + strings.Join(parts, "; ")
}

// ErrInvalid wraps every validation failure.
var ErrInvalid = errors.New("settings: invalid")

// Update validates and stores application settings in one transaction. A nil
// value deletes the stored value, so the setting falls back to the file or
// its default. A process setting, an unknown key or a changed fixed setting is
// refused; setting a fixed setting to its value is accepted and changes
// nothing. Every change is audited with its before and after values.
func (r *Resolver) Update(ctx context.Context, changes map[string]*string, actor store.Actor) (*Snapshot, error) {
	current, err := r.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	problems := FieldErrors{}
	write := make(map[string]*string, len(changes))
	for key, value := range changes {
		def, ok := DefFor(key)
		if !ok {
			if item, isProcess := current.Get(key); isProcess && item.Scope == ScopeProcess {
				problems[key] = "is a process setting; change it in the configuration file and restart"
			} else {
				problems[key] = "is not a setting"
			}
			continue
		}
		if !def.Editable {
			if value != nil && strings.TrimSpace(*value) == def.Default {
				continue
			}
			problems[key] = "is fixed in this version"
			continue
		}
		if value == nil {
			write[key] = nil
			continue
		}
		normal, err := r.validate(ctx, def, *value)
		if err != nil {
			problems[key] = err.Error()
			continue
		}
		write[key] = &normal
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, problems)
	}
	if len(write) > 0 {
		if err := r.store.UpdateSettings(ctx, write, actor); err != nil {
			return nil, err
		}
	}
	return r.Snapshot(ctx)
}

func (r *Resolver) validate(ctx context.Context, def Def, value string) (string, error) {
	value = strings.TrimSpace(value)
	if err := ValidateStatic(def.Key, value); err != nil {
		return "", err
	}
	switch def.Kind {
	case KindPath:
		value = filepath.Clean(value)
	case KindBool:
		b, _ := strconv.ParseBool(value)
		value = strconv.FormatBool(b)
	case KindCheckSet:
		if value != "none" && r.store != nil {
			if _, err := check.SetByName(ctx, r.store, value); err != nil {
				return "", fmt.Errorf("check set %q does not exist; use none to run no global set", value)
			}
		}
	}
	return value, nil
}

// ValidateStatic checks a value against its setting's kind and range, without
// the database. The configuration file's values pass through it too.
func ValidateStatic(key, value string) error {
	def, ok := DefFor(key)
	if !ok {
		return fmt.Errorf("%s is not a setting", key)
	}
	value = strings.TrimSpace(value)
	switch def.Kind {
	case KindBool:
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("%q is not true or false", value)
		}
	case KindInt:
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("%q is not a whole number", value)
		}
		if n < def.min || n > def.max {
			return fmt.Errorf("%d is outside %d to %d", n, def.min, def.max)
		}
	case KindDuration:
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("%q is not a duration such as 90s, 10m or 24h", value)
		}
		if int64(d) < def.min || int64(d) > def.max {
			return fmt.Errorf("%s is outside %s to %s", value, time.Duration(def.min), time.Duration(def.max))
		}
	case KindPath:
		if value == "" {
			return fmt.Errorf("a directory is required")
		}
		if !filepath.IsAbs(value) {
			return fmt.Errorf("%q is not an absolute path", value)
		}
		if info, err := os.Stat(value); err == nil && !info.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", value)
		}
	case KindCheckSet:
		if value == "" {
			return fmt.Errorf("a check set name or none is required")
		}
	case KindString:
		if value == "" {
			return fmt.Errorf("a value is required")
		}
	}
	return nil
}
