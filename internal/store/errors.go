package store

import (
	"fmt"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// ValidationError carries domain problems from a store write.
type ValidationError struct {
	Problems domain.Problems
}

func (e *ValidationError) Error() string {
	if e == nil || len(e.Problems) == 0 {
		return "store: validation failed"
	}
	return e.Problems.Error()
}

// Unwrap makes errors.Is(err, ErrInvalid) true.
func (e *ValidationError) Unwrap() error { return ErrInvalid }

// StaleError reports a base revision that no longer matches the store.
// Message, when set, is the precise reason, such as the op whose base moved.
type StaleError struct {
	Target  string
	Want    string
	Have    string
	Message string
}

func (e *StaleError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("store: %s changed: base %q, current %q", e.Target, e.Want, e.Have)
}

// Unwrap makes errors.Is(err, ErrStale) true.
func (e *StaleError) Unwrap() error { return ErrStale }

func validationError(p domain.Problems) error {
	if !p.HasErrors() {
		return nil
	}
	return &ValidationError{Problems: p}
}
