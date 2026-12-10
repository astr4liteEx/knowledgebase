// Package backup takes, lists, verifies and prunes knowledgebase-server's SQLite
// backups, runs the post-backup command and schedules backups. A backup is a
// VACUUM INTO snapshot written to a temporary file, checked with PRAGMA
// integrity_check, hashed into a SHA-256 sidecar and renamed into place.
// internal/store owns the database connections; this package owns the
// files. See .design/13-operations.md and ADR 0006.
package backup

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// Kinds of backup file.
const (
	KindSnapshot     = "snapshot"
	KindPreMigration = "pre-migration"
)

const (
	stampLayout   = "20060102T150405Z"
	sidecarSuffix = ".sha256"
	tempPrefix    = ".kb-"
	tempSuffix    = ".tmp"
	staleTemp     = time.Hour
)

var nameRE = regexp.MustCompile(`^kb-([0-9]{8}T[0-9]{6}Z)(?:-pre-migration-([0-9]+)-to-([0-9]+))?\.sqlite$`)

// SnapshotName is a scheduled or manual backup's file name.
func SnapshotName(t time.Time) string {
	return "kb-" + t.UTC().Format(stampLayout) + ".sqlite"
}

// PreMigrationName is the file name of the backup taken before migrating
// schema from to schema to. Retention never deletes these.
func PreMigrationName(t time.Time, from, to int) string {
	return fmt.Sprintf("kb-%s-pre-migration-%d-to-%d.sqlite", t.UTC().Format(stampLayout), from, to)
}

// ValidName reports whether name is a backup file name. It is the only check
// between a request path and the filesystem, so it admits no separators.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// Info describes one backup file.
type Info struct {
	Name   string    `json:"name"`
	Kind   string    `json:"kind"`
	Time   time.Time `json:"time"`
	Bytes  int64     `json:"bytes"`
	SHA256 string    `json:"sha256,omitempty"`
	// Path is the file's location on the server; it is not sent to clients.
	Path string `json:"-"`
	// FromSchema and ToSchema are set on a pre-migration backup.
	FromSchema int `json:"from_schema,omitempty"`
	ToSchema   int `json:"to_schema,omitempty"`
}

// parseName reads the time and kind from a backup file name.
func parseName(name string) (Info, bool) {
	m := nameRE.FindStringSubmatch(name)
	if m == nil {
		return Info{}, false
	}
	t, err := time.Parse(stampLayout, m[1])
	if err != nil {
		return Info{}, false
	}
	info := Info{Name: name, Kind: KindSnapshot, Time: t.UTC()}
	if m[2] != "" {
		info.Kind = KindPreMigration
		info.FromSchema, _ = strconv.Atoi(m[2])
		info.ToSchema, _ = strconv.Atoi(m[3])
	}
	return info, true
}

// Source is a database that can write a consistent snapshot of itself.
// *store.Store is one.
type Source interface {
	VacuumInto(ctx context.Context, dest string) error
}

// SourceFunc adapts a function, such as store.Migration.Snapshot, to Source.
type SourceFunc func(ctx context.Context, dest string) error

// VacuumInto calls f.
func (f SourceFunc) VacuumInto(ctx context.Context, dest string) error { return f(ctx, dest) }

// Snapshot writes a verified backup named name into dir. It snapshots into a
// temporary file, checks the copy's integrity, renames it into place and
// writes its SHA-256 sidecar. On any failure the temporary file is removed and
// no earlier backup is touched. A name already taken moves the time forward
// a second at a time.
func Snapshot(ctx context.Context, src Source, dir, name string) (Info, error) {
	if !ValidName(name) {
		return Info{}, fmt.Errorf("backup: %q is not a backup name", name)
	}
	if !filepath.IsAbs(dir) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return Info{}, err
		}
		dir = abs
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Info{}, fmt.Errorf("backup: create %s: %w", dir, err)
	}
	removeStaleTemps(dir)
	tmp, err := tempPath(dir, name)
	if err != nil {
		return Info{}, err
	}
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Info{}, fmt.Errorf("backup: create temporary file in %s: %w", dir, err)
	}
	file.Close()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmp)
		}
	}()
	if err := src.VacuumInto(ctx, tmp); err != nil {
		return Info{}, fmt.Errorf("backup: snapshot: %w", err)
	}
	report, err := store.CheckFile(ctx, tmp)
	if err != nil {
		return Info{}, fmt.Errorf("backup: check snapshot: %w", err)
	}
	if !report.OK() {
		return Info{}, fmt.Errorf("backup: snapshot failed the integrity check: %s", strings.Join(report.Problems, "; "))
	}
	if err := syncFile(tmp); err != nil {
		return Info{}, err
	}
	sum, size, err := hashFile(tmp)
	if err != nil {
		return Info{}, err
	}
	info, _ := parseName(name)
	final := filepath.Join(dir, name)
	for {
		if _, err := os.Lstat(final); errors.Is(err, os.ErrNotExist) {
			break
		}
		info.Time = info.Time.Add(time.Second)
		if info.Kind == KindPreMigration {
			name = PreMigrationName(info.Time, info.FromSchema, info.ToSchema)
		} else {
			name = SnapshotName(info.Time)
		}
		info.Name = name
		final = filepath.Join(dir, name)
	}
	if err := os.Rename(tmp, final); err != nil {
		return Info{}, fmt.Errorf("backup: rename into place: %w", err)
	}
	keep = true
	if err := writeSidecar(final, sum); err != nil {
		return Info{}, err
	}
	syncDir(dir)
	info.Bytes, info.SHA256, info.Path = size, sum, final
	return info, nil
}

func tempPath(dir, name string) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return filepath.Join(dir, tempPrefix+strings.TrimPrefix(name, "kb-")+"."+hex.EncodeToString(b[:])+tempSuffix), nil
}

// removeStaleTemps deletes temporary files a crashed backup left behind.
func removeStaleTemps(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, tempPrefix) || !strings.HasSuffix(name, tempSuffix) {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > staleTemp {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("backup: hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// writeSidecar writes "<hex>  <name>\n", the sha256sum format, so
// `sha256sum -c kb-….sqlite.sha256` works in the backup directory.
func writeSidecar(path, sum string) error {
	content := sum + "  " + filepath.Base(path) + "\n"
	tmp := path + sidecarSuffix + tempSuffix
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return fmt.Errorf("backup: write checksum: %w", err)
	}
	if err := os.Rename(tmp, path+sidecarSuffix); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: write checksum: %w", err)
	}
	return nil
}

// readSidecar returns the hex digest recorded beside path, or "" when there
// is no sidecar.
func readSidecar(path string) (string, error) {
	f, err := os.Open(path + sidecarSuffix)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	line, err := bufio.NewReader(io.LimitReader(f, 4096)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	fields := strings.Fields(line)
	if len(fields) == 0 || len(fields[0]) != sha256.Size*2 {
		return "", fmt.Errorf("backup: %s%s is not a sha256sum line", filepath.Base(path), sidecarSuffix)
	}
	if _, err := hex.DecodeString(fields[0]); err != nil {
		return "", fmt.Errorf("backup: %s%s is not a sha256sum line", filepath.Base(path), sidecarSuffix)
	}
	return strings.ToLower(fields[0]), nil
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// List returns the backups in dir, newest first. A missing directory has no
// backups. Other files in the directory are ignored.
func List(dir string) ([]Info, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Info{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backup: list %s: %w", dir, err)
	}
	out := []Info{}
	for _, entry := range entries {
		info, ok := parseName(entry.Name())
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		stat, err := entry.Info()
		if err != nil {
			continue
		}
		info.Bytes, info.Path = stat.Size(), path
		if sum, err := readSidecar(path); err == nil {
			info.SHA256 = sum
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.After(out[j].Time)
		}
		return out[i].Name > out[j].Name
	})
	return out, nil
}

// Find returns one backup in dir by name. Only a regular file whose name is a
// backup name is found; a symlink is refused.
func Find(dir, name string) (Info, error) {
	if !ValidName(name) {
		return Info{}, fmt.Errorf("backup: %q is not a backup name: %w", name, os.ErrNotExist)
	}
	path := filepath.Join(dir, name)
	stat, err := os.Lstat(path)
	if err != nil {
		return Info{}, err
	}
	if !stat.Mode().IsRegular() {
		return Info{}, fmt.Errorf("backup: %s is not a regular file: %w", name, os.ErrNotExist)
	}
	info, _ := parseName(name)
	info.Bytes, info.Path = stat.Size(), path
	if sum, err := readSidecar(path); err == nil {
		info.SHA256 = sum
	}
	return info, nil
}

// Prune deletes the oldest snapshots beyond keep, with their sidecars.
// Pre-migration backups and other files are never deleted. It returns the
// names it removed.
func Prune(dir string, keep int) ([]string, error) {
	if keep < 1 {
		return nil, fmt.Errorf("backup: keep must be at least 1")
	}
	all, err := List(dir)
	if err != nil {
		return nil, err
	}
	var removed []string
	var errs []error
	count := 0
	for _, info := range all {
		if info.Kind != KindSnapshot {
			continue
		}
		count++
		if count <= keep {
			continue
		}
		if err := os.Remove(info.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if err := os.Remove(info.Path + sidecarSuffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
		removed = append(removed, info.Name)
	}
	return removed, errors.Join(errs...)
}

// Checksum states of a verification.
const (
	ChecksumOK       = "ok"
	ChecksumMissing  = "missing"
	ChecksumMismatch = "mismatch"
)

// Verification is the result of checking one backup file.
type Verification struct {
	Name      string        `json:"name"`
	Path      string        `json:"path"`
	Bytes     int64         `json:"bytes"`
	SHA256    string        `json:"sha256"`
	Checksum  string        `json:"checksum"`
	Schema    int           `json:"schema,omitempty"`
	Integrity []string      `json:"integrity,omitempty"`
	Counts    *store.Counts `json:"counts,omitempty"`
	OK        bool          `json:"ok"`
	Error     string        `json:"error,omitempty"`
}

// Verify hashes a backup file, compares the hash with its sidecar and runs
// the integrity check. A missing sidecar is reported but does not fail a file
// that passes the integrity check; a mismatch does.
func Verify(ctx context.Context, path string) Verification {
	v := Verification{Name: filepath.Base(path), Path: path}
	sum, size, err := hashFile(path)
	if err != nil {
		v.Error = err.Error()
		return v
	}
	v.SHA256, v.Bytes = sum, size
	recorded, err := readSidecar(path)
	switch {
	case err != nil:
		v.Checksum = ChecksumMismatch
		v.Error = err.Error()
	case recorded == "":
		v.Checksum = ChecksumMissing
	case recorded == sum:
		v.Checksum = ChecksumOK
	default:
		v.Checksum = ChecksumMismatch
		v.Error = fmt.Sprintf("sha256 is %s but the sidecar records %s", sum, recorded)
	}
	report, err := store.CheckFile(ctx, path)
	if err != nil {
		if v.Error == "" {
			v.Error = err.Error()
		}
		return v
	}
	v.Schema, v.Integrity, v.Counts = report.Schema, report.Problems, report.Counts
	if !report.OK() && v.Error == "" {
		v.Error = "integrity check failed: " + strings.Join(report.Problems, "; ")
	}
	v.OK = v.Error == "" && report.OK()
	return v
}
