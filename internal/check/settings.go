package check

import (
	"context"
	"sync"
	"time"
)

// Settings are the check runner's defaults an admin changes at run time
// (the checks.* application settings).
type Settings struct {
	// Workers is the number of checks that may run at once across every
	// change, which keeps checker memory predictable.
	Workers int
	// Timeout applies to a check that does not set its own.
	Timeout time.Duration
	// ChangeBudget caps all checks of one change.
	ChangeBudget time.Duration
}

// DefaultSettings returns the documented defaults: 2 parallel checks, 120 s
// per check and a 10 minute budget per change.
func DefaultSettings() Settings {
	return Settings{Workers: 2, Timeout: 120 * time.Second, ChangeBudget: 10 * time.Minute}
}

// CurrentSettings returns the runner's settings now: the Defaults provider's
// values over the built-in defaults.
func (r *Runner) CurrentSettings(ctx context.Context) Settings {
	out := DefaultSettings()
	if r == nil || r.Defaults == nil {
		return out
	}
	got := r.Defaults(ctx)
	if got.Workers > 0 {
		out.Workers = got.Workers
	}
	if got.Timeout > 0 {
		out.Timeout = got.Timeout
	}
	if got.ChangeBudget > 0 {
		out.ChangeBudget = got.ChangeBudget
	}
	return out
}

// timeoutFor is a check's own timeout, or the current default.
func (r *Runner) timeoutFor(ctx context.Context, def Definition) time.Duration {
	if def.Timeout != "" {
		return def.TimeoutDuration()
	}
	return r.CurrentSettings(ctx).Timeout
}

// gate bounds the checks running at once. Its limit is read at each acquire,
// so a changed workers setting applies to the next check without a restart.
type gate struct {
	mu      sync.Mutex
	active  int
	waiters []chan struct{}
}

func (g *gate) acquire(ctx context.Context, limit int) error {
	if limit < 1 {
		limit = 1
	}
	for {
		g.mu.Lock()
		if g.active < limit {
			g.active++
			g.mu.Unlock()
			return nil
		}
		wake := make(chan struct{})
		g.waiters = append(g.waiters, wake)
		g.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (g *gate) release() {
	g.mu.Lock()
	g.active--
	waiters := g.waiters
	g.waiters = nil
	g.mu.Unlock()
	for _, wake := range waiters {
		close(wake)
	}
}

// Active returns the number of checks running now.
func (r *Runner) Active() int {
	r.gate.mu.Lock()
	defer r.gate.mu.Unlock()
	return r.gate.active
}
