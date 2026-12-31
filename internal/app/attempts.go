//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/blac9216/PriFly/internal/attempts/arms"
	"github.com/blac9216/PriFly/internal/attempts/saved"
)

// Attempts launches Worker Attempts. It starts neither service, ends no attempt, and leaves containers and panes alone
// when it stops.
type Attempts struct {
	Arms   *arms.Arms
	Keeper *saved.Keeper
	Services

	mu        sync.Mutex
	stopped   bool
	launching sync.WaitGroup
}

var (
	// ErrMissing refuses a launch before anything is claimed: a service, or a Linux user, is missing.
	ErrMissing = errors.New("no attempt can start now")
	// ErrStopping refuses it because the controller stops.
	ErrStopping = errors.New("the controller stops")
)

// Missing names all that keeps attempts from starting now. It is empty if nothing does.
func (a *Attempts) Missing(ctx context.Context) (out []string) {
	out = a.Services.Missing(ctx)
	if why := a.Arms.Stopped(); why != "" {
		out = append(out, why)
	}
	held, err := a.Keeper.Launches(ctx)
	if err != nil {
		return append(out, err.Error())
	}
	free, ended := a.Arms.Users.Last-a.Arms.Users.First+1, 0
	for _, h := range held {
		if h.User >= a.Arms.Users.First && h.User <= a.Arms.Users.Last {
			free--
			if h.Over() || h.Step == "ENDED" {
				ended++
			}
		}
	}
	if free <= 0 {
		out = append(out, fmt.Sprintf("attempts hold every Linux user from %d to %d; %d of them have ended and wait for their cleanup", a.Arms.Users.First, a.Arms.Users.Last, ended))
	}
	return out
}

// Launch launches one attempt. Nothing is claimed if anything is missing.
func (a *Attempts) Launch(ctx context.Context, p arms.Plan) error {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return ErrStopping
	}
	a.launching.Add(1)
	defer a.launching.Done()
	a.mu.Unlock()
	if missing := a.Missing(ctx); len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrMissing, strings.Join(missing, "; "))
	}
	return a.Arms.Launch(ctx, p)
}

// Stop lets no launch begin, and waits for those that go on. When ctx ends first, the next controller finds out what became of them.
func (a *Attempts) Stop(ctx context.Context) error {
	a.mu.Lock()
	a.stopped = true
	a.mu.Unlock()
	done := make(chan struct{})
	go func() {
		a.launching.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
