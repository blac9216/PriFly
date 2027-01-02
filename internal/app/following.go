//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
)

// Following starts what each Work Item needs next, once its first attempt is over.
type Following struct {
	// Going is every Work Item that was begun and isn't done.
	Going func(context.Context) ([]string, error)
	// Start starts its next attempt (correction.Starter). An ErrNotYet says that nothing may start now, which is no failure.
	Start func(ctx context.Context, item string) (attempt string, err error)
	// Unlaunched is every attempt that was started and never launched, also before a restart, and Launch launches one.
	Unlaunched func(context.Context) ([]string, error)
	Launch     func(ctx context.Context, attempt string) error
	Every      time.Duration
	Log        func(string)
}

// Run looks at once and then at intervals, until ctx ends.
func (f *Following) Run(ctx context.Context) {
	tick := time.NewTicker(f.Every)
	defer tick.Stop()
	for ctx.Err() == nil {
		if err := f.look(ctx); err != nil && ctx.Err() == nil {
			f.Log(err.Error())
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// look goes on after each problem, so that none keeps the others from their turn.
func (f *Following) look(ctx context.Context) error {
	items, err := f.Going(ctx)
	for _, item := range items {
		if _, e := f.Start(ctx, item); e != nil && !errors.Is(e, candidate.ErrNotYet) {
			err = errors.Join(err, fmt.Errorf("what %s needs next: %w", item, e))
		}
	}
	waiting, e := f.Unlaunched(ctx)
	err = errors.Join(err, e)
	for _, attempt := range waiting {
		if e := f.Launch(ctx, attempt); e != nil && !errors.Is(e, candidate.ErrNotYet) {
			err = errors.Join(err, fmt.Errorf("the launch of %s: %w", attempt, e))
		}
	}
	return err
}
