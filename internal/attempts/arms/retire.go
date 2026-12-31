//go:build linux

package arms

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/store"
)

// Cancel closes an attempt with this reason. Nothing more is created or started for it, and Retire ends it.
func (a *Arms) Cancel(ctx context.Context, attempt, reason string) error {
	return released(a.Keeper.Cancel(ctx, a.command(attempt), attempt, reason))
}

// Retire ends every attempt that can't go on, each in one order: it is closed, its container is removed and proved gone,
// its secret is removed, and only then its Work Item is free. The caller repeats it at intervals beside Look. Its error
// names the attempts whose cleanup isn't proved. They stay as they are, with all that they hold.
func (a *Arms) Retire(ctx context.Context) error {
	all, err := a.launches(ctx)
	if err != nil {
		return err // what can't be read is left alone
	}
	containers, err := a.Launcher.List(ctx) // after it, since what was saved as unknown may run by now
	if err != nil {
		return err
	}
	for _, h := range all {
		failed := a.retire(ctx, h, containers)
		if errors.Is(failed, saved.ErrWaiting) || errors.Is(failed, saved.ErrClosed) || errors.Is(failed, store.ErrStep) {
			continue // a message is judged, or it is at another step by now. The next time decides anew
		} else if failed != nil {
			err = errors.Join(err, fmt.Errorf("the cleanup of %s waits: %w", h.Attempt.ID, failed))
		}
	}
	never, failed := a.Keeper.Unclaimed(ctx)
	for _, attempt := range never { // nothing was ever made for it
		failed = errors.Join(failed, released(a.Keeper.End(ctx, a.command(attempt), attempt, "")))
	}
	return errors.Join(err, failed)
}

func (a *Arms) retire(ctx context.Context, h held, containers []launcher.Container) error {
	attempt := h.Attempt.ID
	i := slices.IndexFunc(containers, func(c launcher.Container) bool { return h.Create != nil && mine(c, h) })
	if h.Over() {
		a.Keeper.Forget(attempt)
	}
	switch {
	case h.works: // it stops at its next step, once it is closed
		return nil
	case h.Over() && (h.Container == "" || h.Step == "RETIRED"): // only a create that is unknown can still come
		return nil
	case h.State == "ADMITTED" || h.State == "RUNNING":
		if h.Step == "LAUNCH_UNKNOWN" && i >= 0 && allowed(containers[i], h) && containers[i].State != launcher.NeverStarted {
			return nil // it ran after all, and the next look saves that
		} else if !h.spent() && h.Step != "LAUNCH_UNKNOWN" && h.Step != "PANE_LOST" {
			return nil
		} else if err := released(a.Keeper.Close(ctx, a.command(attempt), attempt, h.Step)); err != nil {
			return err
		}
	case h.State != "DRAINING" && !h.Over():
		return fmt.Errorf("its state is %q", h.State)
	}
	if h.Container != "" {
		if err := a.Launcher.Remove(ctx, attempt, h.Container); err != nil {
			return err
		}
	}
	if err := channel.Forget(a.Given, attempt); err != nil {
		return err
	}
	return a.over(ctx, h)
}

// over ends h once all of it is gone. A look that read the containers before that must still find what allowed them.
func (a *Arms) over(ctx context.Context, h held) error {
	if err := a.alone(ctx); err != nil {
		return err
	}
	defer a.looking.Unlock()
	if err := released(a.Keeper.End(ctx, a.command(h.Attempt.ID), h.Attempt.ID, h.Container)); err != nil {
		return err
	}
	a.Keeper.Forget(h.Attempt.ID)
	return nil
}
