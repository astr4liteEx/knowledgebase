package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// RestoreResult describes one completed restore.
type RestoreResult struct {
	// Path is the database that was put in place.
	Path string
	// Backup is the file restored from.
	Backup string
	// Preserved names the previous database files moved aside: the database
	// and any -wal or -shm companion.
	Preserved []string
	// Schema, Bytes, SHA256 and Counts describe the restored file.
	Schema int
	Bytes  int64
	SHA256 string
	Counts *store.Counts
}

// Restore replaces the database named destName in dir with a verified copy of
// srcPath. It is atomic for the main file: the copy is written and prepared
// beside it, the previous database and its -wal/-shm files are moved aside
// with a .before-restore-<stamp> suffix, and the prepared copy is renamed
// into place. On failure the previous files are moved back.
//
// The caller holds the data directory's one-writer lock. prepare, when set,
// runs on the staged copy before the swap; the CLI uses it to migrate the
// restored schema, so a failed migration leaves the current database
// untouched.
func Restore(ctx context.Context, srcPath, dir, destName string, now time.Time, prepare func(context.Context, string) error) (RestoreResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validRestoreName(dir, destName); err != nil {
		return RestoreResult{}, err
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("restore: open %s: %w", srcPath, err)
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return RestoreResult{}, fmt.Errorf("restore: stat %s: %w", srcPath, err)
	}
	if !info.Mode().IsRegular() {
		return RestoreResult{}, fmt.Errorf("restore: %s is not a regular file", srcPath)
	}
	verification := Verify(ctx, srcPath)
	if !verification.OK {
		return RestoreResult{}, fmt.Errorf("restore: %s failed verification: %s", srcPath, verification.Error)
	}
	if verification.Schema > store.SchemaVersion {
		return RestoreResult{}, fmt.Errorf("restore: %s has schema %d; this build reads %d", srcPath, verification.Schema, store.SchemaVersion)
	}
	final := filepath.Join(dir, destName)
	if clean, err := filepath.Abs(srcPath); err == nil {
		if target, err := filepath.Abs(final); err == nil && clean == target {
			return RestoreResult{}, fmt.Errorf("restore: %s is the current database", srcPath)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return RestoreResult{}, fmt.Errorf("restore: create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".kb-restore-*.tmp")
	if err != nil {
		return RestoreResult{}, fmt.Errorf("restore: create temporary file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		return RestoreResult{}, fmt.Errorf("restore: copy %s: %w", srcPath, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return RestoreResult{}, fmt.Errorf("restore: sync %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return RestoreResult{}, fmt.Errorf("restore: close %s: %w", tmpName, err)
	}
	if prepare != nil {
		if err := prepare(ctx, tmpName); err != nil {
			return RestoreResult{}, fmt.Errorf("restore: prepare: %w", err)
		}
	}
	// A normal close checkpoints and removes the staged copy's WAL. Remove
	// empty leftovers; a non-empty one means the preparation did not finish.
	for _, suffix := range []string{"-wal", "-shm"} {
		side := tmpName + suffix
		stat, err := os.Stat(side)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return RestoreResult{}, fmt.Errorf("restore: inspect %s: %w", side, err)
		}
		if stat.Size() > 0 && suffix == "-wal" {
			return RestoreResult{}, fmt.Errorf("restore: staged database still has an uncheckpointed %s", side)
		}
		if err := os.Remove(side); err != nil && !errors.Is(err, os.ErrNotExist) {
			return RestoreResult{}, fmt.Errorf("restore: remove %s: %w", side, err)
		}
	}
	report, err := store.CheckFile(ctx, tmpName)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("restore: check staged database: %w", err)
	}
	if !report.OK() {
		return RestoreResult{}, fmt.Errorf("restore: staged database failed the integrity check: %s", strings.Join(report.Problems, "; "))
	}

	type moved struct{ from, to string }
	var aside []moved
	rollback := func() error {
		var errs []error
		for i := len(aside) - 1; i >= 0; i-- {
			if err := os.Rename(aside[i].to, aside[i].from); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	stamp := now.UTC().Format(stampLayout)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		from := final + suffix
		if _, err := os.Lstat(from); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return RestoreResult{}, fmt.Errorf("restore: inspect %s: %w", from, err)
		}
		to, err := uniqueName(from + ".before-restore-" + stamp)
		if err != nil {
			return RestoreResult{}, errors.Join(
				fmt.Errorf("restore: name %s: %w", from, err), rollback())
		}
		if err := os.Rename(from, to); err != nil {
			return RestoreResult{}, errors.Join(
				fmt.Errorf("restore: move %s aside: %w", from, err), rollback())
		}
		aside = append(aside, moved{from: from, to: to})
	}
	if err := os.Rename(tmpName, final); err != nil {
		return RestoreResult{}, errors.Join(
			fmt.Errorf("restore: put %s in place: %w", final, err), rollback())
	}
	keep = true
	syncDir(dir)
	preserved := make([]string, 0, len(aside))
	for _, m := range aside {
		preserved = append(preserved, m.to)
	}
	sha, bytes, err := hashFile(final)
	if err != nil {
		return RestoreResult{Path: final, Backup: srcPath, Preserved: preserved}, err
	}
	return RestoreResult{
		Path: final, Backup: srcPath, Preserved: preserved,
		Schema: report.Schema, Bytes: bytes, SHA256: sha, Counts: report.Counts,
	}, nil
}

func validRestoreName(dir, name string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("restore: empty data directory")
	}
	if strings.TrimSpace(name) == "" || filepath.Base(name) != name || name == "." || name == ".." {
		return fmt.Errorf("restore: %q is not a database file name", name)
	}
	return nil
}

// uniqueName adds a counter when a previous restore in the same second left
// a file with the same name.
func uniqueName(base string) (string, error) {
	name := base
	for i := 1; ; i++ {
		_, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}
}
