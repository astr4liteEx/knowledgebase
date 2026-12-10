package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// DraftProof is presented only by the authenticated editor session.
type DraftProof struct {
	SessionID string
	Receipt   string
}

type assistedDraft struct {
	entryID, principalID, sessionID, receiptHash, provider, model, generatedAt, expiresAt, changeID string
}

func (d assistedDraft) assistance() *domain.Assistance {
	return &domain.Assistance{
		Source: "provider", PrincipalID: d.principalID, Provider: d.provider,
		Model: d.model, GeneratedAt: d.generatedAt,
	}
}

func scanAssistedDraft(row interface{ Scan(...any) error }) (*assistedDraft, error) {
	var d assistedDraft
	err := row.Scan(&d.entryID, &d.principalID, &d.sessionID, &d.receiptHash,
		&d.provider, &d.model, &d.generatedAt, &d.expiresAt, &d.changeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

const assistedDraftSelect = `SELECT entry_id, principal_id, session_id, receipt_hash,
	provider, model, generated_at, expires_at, change_id FROM assisted_drafts WHERE entry_id = ?`

func ensureDraftAvailable(ctx context.Context, conn *sql.Conn, entryID, sessionID, principalID string) error {
	var used int
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM entries WHERE id = ?)
		OR EXISTS(SELECT 1 FROM change_ops WHERE entry_id = ?)`, entryID, entryID).Scan(&used); err != nil {
		return err
	}
	if used != 0 {
		return fmt.Errorf("%w: draft entry ID is already in use", ErrInvalid)
	}
	existing, err := scanAssistedDraft(conn.QueryRowContext(ctx, assistedDraftSelect, entryID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if existing != nil && (existing.principalID != principalID || existing.sessionID != sessionID || existing.changeID != "") {
		return fmt.Errorf("%w: draft belongs to another session or was submitted", ErrInvalid)
	}
	return nil
}

// RecordAssistanceStart audits a possible disclosure before the provider
// call, including when that call subsequently times out or is cancelled.
func (s *Store) RecordAssistanceStart(ctx context.Context, entryID, sessionID string, actor Actor, provider, model string) error {
	if !domain.IsEntryID(entryID) || sessionID == "" || actor.ID == "" || provider == "" || model == "" {
		return fmt.Errorf("%w: invalid assisted draft", ErrInvalid)
	}
	now := s.now().UTC()
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		if err := checkAccountSession(ctx, conn, sessionID, actor.ID, ScopePropose, now); err != nil {
			return err
		}
		if err := ensureDraftAvailable(ctx, conn, entryID, sessionID, actor.ID); err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			ActorID: actor.ID, ActorName: actor.Name, Action: "assistance.generate_started",
			Target: entryID, Detail: provider + " / " + model,
		}, now.Format(time.RFC3339))
	})
}

// IssueAssistedDraft binds a generated suggestion to a new entry ID and the
// current account session. Only a receipt hash and minimal metadata persist.
// Re-generating in the same editor replaces its unconsumed receipt.
func (s *Store) IssueAssistedDraft(ctx context.Context, entryID, sessionID string, actor Actor, provider, model string) (string, error) {
	if !domain.IsEntryID(entryID) || sessionID == "" || actor.ID == "" || provider == "" || model == "" {
		return "", fmt.Errorf("%w: invalid assisted draft", ErrInvalid)
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	receipt := base64.RawURLEncoding.EncodeToString(random)
	now := s.now().UTC().Truncate(time.Second)
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		if err := checkAccountSession(ctx, conn, sessionID, actor.ID, ScopePropose, now); err != nil {
			return err
		}
		if err := ensureDraftAvailable(ctx, conn, entryID, sessionID, actor.ID); err != nil {
			return err
		}
		generated := now.Format(time.RFC3339)
		_, err := conn.ExecContext(ctx, `INSERT INTO assisted_drafts
			(entry_id, principal_id, session_id, receipt_hash, provider, model, generated_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(entry_id) DO UPDATE SET receipt_hash = excluded.receipt_hash,
			provider = excluded.provider, model = excluded.model,
			generated_at = excluded.generated_at, expires_at = excluded.expires_at`,
			entryID, actor.ID, sessionID, hashString(receipt), provider, model,
			generated, now.Add(30*time.Minute).Format(time.RFC3339))
		if err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			ActorID: actor.ID, ActorName: actor.Name, Action: "assistance.generate",
			Target: entryID, Detail: provider + " / " + model,
		}, generated)
	})
	if err != nil {
		return "", err
	}
	return receipt, nil
}

// RenewAssistedDraft lets the originating active session recover an expired
// or lost receipt without another provider call or losing editor contents.
func (s *Store) RenewAssistedDraft(ctx context.Context, entryID, sessionID, principalID string) (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	receipt := base64.RawURLEncoding.EncodeToString(random)
	now := s.now().UTC()
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		if err := checkAccountSession(ctx, conn, sessionID, principalID, ScopePropose, now); err != nil {
			return err
		}
		d, err := scanAssistedDraft(conn.QueryRowContext(ctx, assistedDraftSelect, entryID))
		if err != nil || d.principalID != principalID || d.sessionID != sessionID || d.changeID != "" {
			return fmt.Errorf("%w: assisted draft is unavailable in this session", ErrInvalid)
		}
		_, err = conn.ExecContext(ctx, "UPDATE assisted_drafts SET receipt_hash = ?, expires_at = ? WHERE entry_id = ?",
			hashString(receipt), now.Add(30*time.Minute).UTC().Format(time.RFC3339), entryID)
		return err
	})
	if err != nil {
		return "", err
	}
	return receipt, nil
}

func (d *assistedDraft) validateProof(author string, proof *DraftProof, now time.Time, changeID string) error {
	if proof == nil || proof.SessionID == "" || proof.Receipt == "" || d.principalID != author ||
		d.sessionID != proof.SessionID || subtle.ConstantTimeCompare([]byte(d.receiptHash), []byte(hashString(proof.Receipt))) != 1 {
		return fmt.Errorf("%w: assisted draft receipt is invalid or expired", ErrInvalid)
	}
	// A lost submission response can be retried with the same change ID and
	// original session/receipt, even after expiry. It cannot create another
	// change or transfer the receipt to another session.
	if d.changeID != "" {
		if d.changeID == changeID {
			return nil
		}
		return fmt.Errorf("%w: assisted draft receipt is already used", ErrInvalid)
	}
	if !now.Before(parseTime(d.expiresAt)) {
		return fmt.Errorf("%w: assisted draft receipt is invalid or expired", ErrInvalid)
	}
	return nil
}

// DraftAssistance obtains the metadata associated with a receipt before
// validation. The save transaction checks it again and consumes it atomically.
func (s *Store) DraftAssistance(ctx context.Context, entryID, changeID, author string, proof *DraftProof) (*domain.Assistance, error) {
	d, err := scanAssistedDraft(s.read.QueryRowContext(ctx, assistedDraftSelect, entryID))
	if err != nil {
		return nil, fmt.Errorf("%w: assisted draft receipt is invalid or expired", ErrInvalid)
	}
	if err := d.validateProof(author, proof, s.now(), changeID); err != nil {
		return nil, err
	}
	return d.assistance(), nil
}

// guardDrafts prevents an API or edited form from omitting the receipt for a
// generated new-entry ID. It also permits subsequent updates of the one
// change that consumed it; an already published entry is no longer a draft.
func guardDrafts(ctx context.Context, conn *sql.Conn, change *domain.Change, proof *DraftProof, now time.Time) error {
	for _, op := range change.Ops {
		if op.Op != domain.OpAdd {
			continue
		}
		d, err := scanAssistedDraft(conn.QueryRowContext(ctx, assistedDraftSelect, op.EntryID))
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		var published int
		if err := conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM entries WHERE id = ?)", op.EntryID).Scan(&published); err != nil {
			return err
		}
		if published != 0 {
			continue
		}
		if d.changeID == change.ID {
			if !sameAssistance(change.Assistance, d.assistance()) {
				return fmt.Errorf("%w: draft provenance is immutable", ErrInvalid)
			}
			continue
		}
		if err := d.validateProof(change.Author.ID, proof, now, change.ID); err != nil {
			return err
		}
		if !sameAssistance(change.Assistance, d.assistance()) {
			return fmt.Errorf("%w: draft provenance is required", ErrInvalid)
		}
		if err := checkAccountSession(ctx, conn, proof.SessionID, change.Author.ID, ScopePropose, now); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "UPDATE assisted_drafts SET change_id = ? WHERE entry_id = ?", change.ID, op.EntryID); err != nil {
			return err
		}
	}
	return nil
}
