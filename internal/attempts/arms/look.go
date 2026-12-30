//go:build linux

package arms

import (
	"context"
	"errors"
	"slices"

	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
)

// held is a published launch, and whether it goes on now, or may still be not seen.
type held struct {
	saved.Held
	goes bool
}

// there is what one look found.
type there struct {
	containers      []launcher.Container
	panes           []herdr.Pane
	unasked, noList error // why the containers, or the panes, are not known
	noPane          error // why one pane is not known
}

// launches is every published launch. No launch begins or ends while they are read, so one that doesn't go on shows how
// it ended.
func (a *Arms) launches(ctx context.Context) (all []held, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	launches, err := a.Keeper.Launches(ctx)
	for _, h := range launches {
		all = append(all, held{h, a.goes(h.Attempt.ID)})
	}
	return all, err
}

// Spent names the attempts whose launch stopped before any start was allowed. Nothing of them can run, and each holds
// its Work Item until it is ended.
func (a *Arms) Spent(ctx context.Context) (spent []string, err error) {
	all, err := a.launches(ctx)
	for _, h := range all {
		if !h.goes && slices.Contains([]string{"CLAIMED", "CREATE_ARMED", "CREATE_OBSERVED"}, h.Step) {
			spent = append(spent, h.Attempt.ID)
		}
	}
	return spent, err
}

// Look compares every launch with what is there, once, and saves what it saw. The caller repeats it at intervals. Its
// error is about what could not be asked or saved: the rest is settled, and nobody is cancelled for it.
func (a *Arms) Look(ctx context.Context) error {
	a.looking.Lock()
	defer a.looking.Unlock()
	// In this order: a pane is started before its container, and what allows a container is published before it is made.
	var now there
	now.containers, now.unasked = a.Launcher.List(ctx)
	now.panes, now.noList = a.Panes.List(ctx)
	all, err := a.launches(ctx)
	for _, h := range all {
		for {
			step, said := a.judge(ctx, h, &now)
			if step == "" {
				break
			}
			failed := a.save(ctx, h.Attempt.ID, step, said)
			if err = errors.Join(err, failed); failed != nil || step != "SEEN_RUNNING" {
				break
			}
			h.Step, h.Started, h.Pane = step, said.Started, said.Pane // its pane may be lost already
		}
	}
	return errors.Join(now.unasked, now.noList, now.noPane, err)
}

// judge is the step that is seen now and not saved yet, or "".
func (a *Arms) judge(ctx context.Context, h held, now *there) (step string, said saved.Said) {
	switch h.Step {
	case "CLAIMED", "CREATE_OBSERVED", "ENDED", "RETIRED":
		return "", said // no container is known, no start was allowed, or nothing comes any more
	}
	unknown := func(why string) (string, saved.Said) {
		if h.Step != "START_ARMED" || h.goes {
			return "", said
		}
		return "LAUNCH_UNKNOWN", saved.Said{Unknown: why}
	}
	i := slices.IndexFunc(now.containers, func(c launcher.Container) bool { return mine(c, h) })
	switch {
	case now.unasked != nil:
		return unknown("the engine could not be asked")
	case h.Step == "CREATE_ARMED" && (i < 0 || h.goes):
		return "", said // that nothing is there proves nothing: a create can still finish. A launch that goes on saves the ID itself
	case h.Step == "CREATE_ARMED":
		return "CREATE_OBSERVED", saved.Said{Container: now.containers[i].ID}
	case i < 0 && h.Started.IsZero():
		return unknown("its container is gone, and nobody saw it run")
	case i < 0:
		return "ENDED", saved.Said{Exit: &saved.Exit{Gone: true}}
	}
	c, first := now.containers[i], h.Started.IsZero()
	switch {
	case first && c.Digest() != h.Create.Settings:
		return unknown("its container has other settings than were allowed")
	case c.State == launcher.NeverStarted:
		return unknown("its container has not started, and a delayed start could still arrive")
	case first:
		said.Started = c.Started
	}
	if c.State == launcher.Ended {
		said.Exit = &saved.Exit{Finished: c.Finished, Code: c.Code}
		return "ENDED", said
	}
	pane, lost := a.pane(ctx, h, now)
	switch {
	case first:
		if said.Pane = pane; lost != "" {
			said.Pane = &saved.Pane{None: true}
		}
		return "SEEN_RUNNING", said
	case h.Step == "PANE_LOST":
		return "", said
	case lost != "":
		return "PANE_LOST", saved.Said{PaneLost: lost}
	case pane != nil:
		return "PANE_KNOWN", saved.Said{Pane: pane}
	}
	return "", said
}

// mine says whether c is this launch's container: the one with the saved ID, whatever became of its settings, or before
// there is one, any with the digest of all that was asked for, its name, its labels and its user among it.
func mine(c launcher.Container, h held) bool {
	return c.ID == h.Container || h.Container == "" && c.Digest() == h.Create.Settings
}

// pane finds the pane of a container that runs, if it is not saved yet, or says how it was lost. It does neither if that
// is not known.
func (a *Arms) pane(ctx context.Context, h held, now *there) (found *saved.Pane, lost string) {
	switch p := h.Pane; {
	case p != nil && p.None:
		return nil, "ABSENT"
	case p != nil:
		is, _, _, err := a.Panes.Look(ctx, herdr.Program{PaneID: p.Pane, TerminalID: p.Terminal, Argv: p.Argv,
			Server: herdr.Process{PID: int(p.Server.PID), Start: p.Server.Start}, Process: herdr.Process{PID: int(p.Process.PID), Start: p.Process.Start}})
		if err != nil {
			now.noPane = errors.Join(now.noPane, err)
			return nil, ""
		}
		return nil, map[herdr.State]string{herdr.StateLost: "LOST", herdr.StateEnded: "ENDED"}[is.State]
	case now.noList != nil:
		return nil, ""
	}
	lost = "ABSENT"
	for _, p := range now.panes {
		if p.Attempt == h.Attempt.ID && p.ID == h.Container {
			return &saved.Pane{Pane: p.PaneID, Terminal: p.TerminalID, Argv: p.Argv,
				Server: saved.Process{PID: int64(p.Server.PID), Start: p.Server.Start}, Process: saved.Process{PID: int64(p.Process.PID), Start: p.Process.Start}}, ""
		} else if p.State == herdr.StateUnknown {
			lost = "" // it can be this one
		}
	}
	return nil, lost
}
