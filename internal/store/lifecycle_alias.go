package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// LifecycleAliases returns the local names the software lifecycle dataset
// resolves, ordered by kind and alias.
func (s *Store) LifecycleAliases(ctx context.Context) ([]domain.LifecycleAlias, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT kind, alias, target FROM lifecycle_aliases ORDER BY kind, alias`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var aliases []domain.LifecycleAlias
	for rows.Next() {
		var a domain.LifecycleAlias
		if err := rows.Scan(&a.Kind, &a.Alias, &a.Target); err != nil {
			return nil, err
		}
		aliases = append(aliases, a)
	}
	return aliases, rows.Err()
}

// ReplaceLifecycleAliases atomically replaces the local alias table with the
// seeded reference data. The seed is authoritative; a removed alias stops
// resolving.
func (s *Store) ReplaceLifecycleAliases(ctx context.Context, aliases []domain.LifecycleAlias) error {
	for _, a := range aliases {
		if (a.Kind != domain.LifecycleAliasProduct && a.Kind != domain.LifecycleAliasCPE) ||
			a.Alias == "" || a.Target == "" {
			return fmt.Errorf("%w: invalid lifecycle alias", ErrInvalid)
		}
	}
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, `DELETE FROM lifecycle_aliases`); err != nil {
			return err
		}
		for _, a := range aliases {
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO lifecycle_aliases (kind, alias, target) VALUES (?, ?, ?)`,
				a.Kind, a.Alias, a.Target); err != nil {
				return err
			}
		}
		return nil
	})
}
