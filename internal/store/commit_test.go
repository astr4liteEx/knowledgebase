package store

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
)

type commitLog struct {
	mu      sync.Mutex
	commits []Commit
}

func (l *commitLog) record(c Commit) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.commits = append(l.commits, c)
}

func (l *commitLog) take() []Commit {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.commits
	l.commits = nil
	return out
}

func watchCommits(s *Store) *commitLog {
	log := &commitLog{}
	s.OnCommit(log.record)
	return log
}

func TestCommitReportsCursorAndChanges(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	log := watchCommits(s)

	result, err := s.Apply(ctx, testChange(testChangeID, addOp(testEntry(testEntryID, "reflected-xss", "XSS"))), ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Commit{{Cursor: result.Sequence, Changes: []ChangeRef{{ID: testChangeID, Author: "tok_test"}}}}
	if got := log.take(); !reflect.DeepEqual(got, want) {
		t.Fatalf("apply commits = %+v, want %+v", got, want)
	}

	// A stored change that does not apply reports the change, not a cursor.
	pending := testChange("chg_01arz3ndektsv4rrffq69g5faw", addOp(testEntry(testEntry2ID, "second", "Second")))
	pending.Author.ID = "acct_author"
	if err := s.SaveChange(ctx, pending); err != nil {
		t.Fatal(err)
	}
	want = []Commit{{Changes: []ChangeRef{{ID: pending.ID, Author: "acct_author"}}}}
	if got := log.take(); !reflect.DeepEqual(got, want) {
		t.Fatalf("save commits = %+v, want %+v", got, want)
	}

	// A write that touches nothing a view shows reports nothing.
	if err := s.AppendAudit(ctx, AuditEntry{Action: "test"}); err != nil {
		t.Fatal(err)
	}
	if got := log.take(); len(got) != 0 {
		t.Fatalf("audit commits = %+v", got)
	}
}

// A write that rolls back sends nothing, not even for the steps that ran
// before the failure.
func TestRolledBackWriteReportsNothing(t *testing.T) {
	s := seedStore(t)
	ctx := context.Background()
	log := watchCommits(s)
	s.applyHook = func(index int) error {
		if index == 1 {
			return errors.New("injected apply failure")
		}
		return nil
	}
	change := testChange(testChangeID, addOp(testEntry(testEntryID, "first", "First")),
		addOp(testEntry(testEntry2ID, "second", "Second")))
	if _, err := s.Apply(ctx, change, ApplyOptions{}); err == nil {
		t.Fatal("injected failure did not return an error")
	}
	s.applyHook = nil
	if got := log.take(); len(got) != 0 {
		t.Fatalf("rolled-back apply reported %+v", got)
	}
	// So does a write refused by validation.
	if _, err := s.Apply(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", setOp(
		testEntry(testEntryID, "first", "First"), testEntry(testEntryID, "first", "Changed"))), ApplyOptions{}); err == nil {
		t.Fatal("a set of a missing entry applied")
	}
	if got := log.take(); len(got) != 0 {
		t.Fatalf("refused apply reported %+v", got)
	}
}

func TestCommitReportsAccessChanges(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, _, err := s.CreateToken(ctx, "admin", "admin", nil, Actor{}); err != nil {
		t.Fatal(err)
	}
	_, token, err := s.CreateToken(ctx, "client", "client", nil, Actor{})
	if err != nil {
		t.Fatal(err)
	}
	sessionRaw, _, session, err := s.CreateSession(ctx, token.ID)
	if err != nil {
		t.Fatal(err)
	}
	account, err := s.RegisterGitHubAccount(ctx, 42, "example-user")
	if err != nil {
		t.Fatal(err)
	}
	log := watchCommits(s)
	accessOnly := []Commit{{Access: true}}

	if _, err := s.SetAccountAccess(ctx, account.ID, AccountActive, RoleViewer, false, Actor{}); err != nil {
		t.Fatal(err)
	}
	if got := log.take(); !reflect.DeepEqual(got, accessOnly) {
		t.Fatalf("account access commits = %+v", got)
	}
	if err := s.DeleteSessionByToken(ctx, sessionRaw); err != nil {
		t.Fatal(err)
	}
	if got := log.take(); !reflect.DeepEqual(got, accessOnly) {
		t.Fatalf("logout commits = %+v", got)
	}
	// Deleting a session that is already gone changes no access.
	if err := s.DeleteSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if got := log.take(); len(got) != 0 {
		t.Fatalf("deleting a missing session reported %+v", got)
	}
	if err := s.RevokeToken(ctx, token.ID, Actor{}); err != nil {
		t.Fatal(err)
	}
	if got := log.take(); !reflect.DeepEqual(got, accessOnly) {
		t.Fatalf("revoke commits = %+v", got)
	}
	// Creating a credential narrows nothing.
	if _, _, err := s.CreateToken(ctx, "another", "client", nil, Actor{}); err != nil {
		t.Fatal(err)
	}
	if got := log.take(); len(got) != 0 {
		t.Fatalf("token creation reported %+v", got)
	}
}
