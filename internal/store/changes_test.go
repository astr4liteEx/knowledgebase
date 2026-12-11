package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestLegacyChangeStatusesReadAsCurrentWithoutRewrite(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	cases := []struct {
		id     string
		stored domain.ChangeStatus
		want   domain.ChangeStatus
	}{
		{"chg_01jd0000000000000000000101", domain.ChangeApproved, domain.ChangeApplied},
		{"chg_01jd0000000000000000000102", domain.ChangeReady, domain.ChangeWithdrawn},
		{"chg_01jd0000000000000000000103", domain.ChangeBlocked, domain.ChangeWithdrawn},
		{"chg_01jd0000000000000000000104", domain.ChangeRejected, domain.ChangeRejected},
		{"chg_01jd0000000000000000000105", domain.ChangeWithdrawn, domain.ChangeWithdrawn},
	}
	for _, tc := range cases {
		change := testChange(tc.id)
		change.Status = tc.stored
		data, err := json.Marshal(change)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.withWrite(ctx, func(conn *sql.Conn) error {
			return upsertChange(ctx, conn, change, string(data))
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range cases {
		got, err := s.Change(ctx, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != tc.want {
			t.Errorf("%s read as %s, want %s", tc.stored, got.Status, tc.want)
		}
		var stored string
		if err := s.read.QueryRowContext(ctx, "SELECT status FROM changes WHERE id = ?", tc.id).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored != string(tc.stored) {
			t.Errorf("%s stored status was rewritten to %s", tc.id, stored)
		}
	}
	applied, err := s.ListChanges(ctx, ChangeFilter{Statuses: []string{string(domain.ChangeApplied)}, Limit: 10})
	if err != nil || len(applied) != 1 || applied[0].Status != domain.ChangeApplied {
		t.Fatalf("applied filter = %#v, %v", applied, err)
	}
	staged, err := s.ListChanges(ctx, ChangeFilter{Statuses: []string{string(domain.ChangeStaged)}, Limit: 10})
	if err != nil || len(staged) != 0 {
		t.Fatalf("staged filter = %#v, %v", staged, err)
	}
	withdrawn, err := s.ListChanges(ctx, ChangeFilter{Statuses: []string{string(domain.ChangeWithdrawn)}, Limit: 10})
	if err != nil || len(withdrawn) != 3 {
		t.Fatalf("withdrawn filter = %#v, %v", withdrawn, err)
	}
}
