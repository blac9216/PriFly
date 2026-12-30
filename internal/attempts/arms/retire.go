//go:build linux

package arms

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/internal/workspaces"
)

// Cancel closes an attempt with this reason. Nothing more is created or started for it, and Retire ends it.
func (a *Arms) Cancel(ctx context.Context, attempt, reason string) error {
	return released(a.Keeper.Cancel(ctx, a.command(attempt), attempt, reason))
}

// Drop closes an attempt that was never claimed and never can be. Retire then ends it as interrupted, so that another one
// can follow it without a word from the owner. One that was claimed meanwhile goes on.
func (a *Arms) Drop(ctx context.Context, attempt string) error {
	return released(a.Keeper.Close(ctx, a.command(attempt), attempt, ""))
}

// Retire ends every attempt that can't go on, each in one order: it is closed, its container is removed and proved gone,
// its pane is closed, its secret is removed, its folders are given back, and only then its Work Item is free, and after
// it its Linux user. The caller repeats it at intervals beside Look. Its error names the attempts whose cleanup isn't
// proved. They stay as they are, with all that they hold.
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
	case h.Over() && h.Step == "CREATE_ARMED": // the create that is unknown can still come
		return nil
	case h.Step == "RETIRED":
		return a.over(ctx, h, nil)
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
		} else if err := a.shut(ctx, h); err != nil {
			return err
		}
	}
	var left *saved.Left
	if err := channel.Forget(a.Given, attempt); err != nil {
		return err
	} else if !h.Over() { // else it gave its folders back, and the next attempt may have them
		if err := a.back(ctx, h); err != nil {
			return err
		}
		for _, place := range h.Keeps {
			if item, work := strings.CutPrefix(place, "work/"); work {
				now := saved.Left{Unread: "nobody looked"}
				if a.Left != nil {
					now = a.Left(ctx, item)
				}
				left = &now
			}
		}
	}
	return a.over(ctx, h, left)
}

// back gives h's folders back, and deletes its view, also one that no saved step names.
func (a *Arms) back(ctx context.Context, h held) error {
	for _, place := range h.Keeps {
		item, work := strings.CutPrefix(place, "work/")
		view, clean := strings.CutPrefix(place, "view/")
		if work {
			view = ""
		} else if item = ""; !clean {
			return fmt.Errorf("it keeps %q, which nobody can give back", place)
		}
		if err := a.Launcher.GiveBack(ctx, h.Attempt.ID, item, view, uint32(h.User)); err != nil {
			return err
		}
	}
	return a.Folders.Remove(workspaces.View(h.Attempt.ID))
}

// shut closes every pane that is h's, whatever runs in it now: the saved one, and one that shows its container.
func (a *Arms) shut(ctx context.Context, h held) error {
	panes, err := a.Panes.List(ctx)
	if err != nil {
		return err
	}
	var own herdr.Program
	if h.Pane != nil {
		own = program(h.Pane)
	}
	for _, p := range panes {
		saved := own.PaneID != "" && p.PaneID == own.PaneID && p.TerminalID == own.TerminalID && p.Server == own.Server
		if saved || p.Attempt == h.Attempt.ID {
			err = errors.Join(err, a.Panes.Close(ctx, p.Program))
		} else if p.State == herdr.StateUnknown && own.PaneID == "" {
			err = errors.Join(err, errors.New("a pane can't be read, and may be its own"))
		}
	}
	return err
}

// over ends h once all of it is gone, and releases its Linux user, to whom nothing belongs by then. A look
// that read the containers before that must still find what allowed them.
func (a *Arms) over(ctx context.Context, h held, left *saved.Left) error {
	if err := a.alone(ctx); err != nil {
		return err
	}
	defer a.looking.Unlock()
	if h.Step != "RETIRED" {
		if err := released(a.Keeper.EndLeaving(ctx, a.command(h.Attempt.ID), h.Attempt.ID, h.Container, left)); err != nil {
			return err
		}
		a.Keeper.Forget(h.Attempt.ID)
	}
	return released(a.Keeper.Release(ctx, a.command(h.Attempt.ID), h.Attempt.ID))
}
