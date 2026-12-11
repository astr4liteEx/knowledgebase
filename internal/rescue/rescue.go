// Package rescue reads the pending changes from an old knowledgebase client
// cache without changing the cache or the local database. The client cache and
// its pending overlay were removed with the solo core; a draft that lived only
// in that cache is not visible to the solo binary, so this is its one read-only
// export path. See docs/solo-migration.md.
package rescue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// Draft is one row of the old cache's pending_changes table, kept as the
// kb-change JSON the old client wrote. Raw is byte for byte the stored record.
type Draft struct {
	ID        string
	Status    string
	UpdatedAt string
	Raw       []byte
}

// PendingChanges reads every pending change from the old cache at path. It
// opens the file read-only, never migrates or writes it, and does not touch
// the solo data directory. Problems describe rows that are not usable
// kb-change records; the healthy rows are still returned. An error means the
// file could not be read at all.
func PendingChanges(ctx context.Context, path string) ([]Draft, domain.Problems, error) {
	if path == "" {
		return nil, nil, errors.New("rescue: empty cache path")
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("rescue: no old cache at %s", path)
		}
		return nil, nil, fmt.Errorf("rescue: inspect %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("rescue: %s is not a regular file", path)
	}
	db, err := sql.Open("sqlite", readOnlyDSN(path))
	if err != nil {
		return nil, nil, fmt.Errorf("rescue: open %s: %w", path, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var table int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'pending_changes'").Scan(&table); err != nil {
		return nil, nil, fmt.Errorf("rescue: read %s: %w", path, err)
	}
	if table == 0 {
		return nil, nil, fmt.Errorf("rescue: %s is not an old knowledgebase client cache: no pending_changes table", path)
	}

	rows, err := db.QueryContext(ctx,
		"SELECT id, status, updated_at, data FROM pending_changes ORDER BY updated_at, id")
	if err != nil {
		return nil, nil, fmt.Errorf("rescue: read %s: %w", path, err)
	}
	defer rows.Close()

	var (
		drafts   []Draft
		problems domain.Problems
	)
	for rows.Next() {
		var id, status, updatedAt string
		var data []byte
		if err := rows.Scan(&id, &status, &updatedAt, &data); err != nil {
			return nil, nil, fmt.Errorf("rescue: read %s: %w", path, err)
		}
		problem := checkRecord(id, data)
		if problem != nil {
			problem.Path = path
			problems = append(problems, *problem)
			continue
		}
		drafts = append(drafts, Draft{ID: id, Status: status, UpdatedAt: updatedAt, Raw: data})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("rescue: read %s: %w", path, err)
	}
	return drafts, problems, nil
}

// checkRecord proves one stored row is a change this build can name. The raw
// bytes are kept so unknown members survive the rescue.
func checkRecord(id string, data []byte) *domain.Problem {
	var change domain.Change
	if err := json.Unmarshal(data, &change); err != nil {
		p := domain.NewProblem(domain.RuleSchema, "pending change %s: %v", id, err)
		return &p
	}
	if change.Kind != domain.KindChange || change.SchemaVersion != domain.SchemaVersion {
		p := domain.NewProblem(domain.RuleSchema, "pending change %s: want %s schema_version %d, got %q %d",
			id, domain.KindChange, domain.SchemaVersion, change.Kind, change.SchemaVersion)
		return &p
	}
	if change.ID != id {
		p := domain.NewProblem(domain.RuleSchema, "pending change %s: stored record names %q", id, change.ID)
		return &p
	}
	if !change.Status.Valid() {
		p := domain.NewProblem(domain.RuleSchema, "pending change %s: unknown status %q", id, change.Status)
		return &p
	}
	return nil
}

// readOnlyDSN opens the old cache without a write path. mode=ro refuses a
// journal or WAL that needs a write; query_only is a second guard.
func readOnlyDSN(path string) string {
	values := url.Values{}
	values.Set("mode", "ro")
	values.Add("_pragma", "query_only(1)")
	values.Add("_pragma", "busy_timeout(5000)")
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: values.Encode()}
	return u.String()
}
