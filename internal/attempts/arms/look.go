//go:build linux

package arms

import (
	"context"
	"errors"
	"slices"

	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/launcher"
)

// Look compares every launch with what is there, once, and saves what it saw. The caller repeats it at intervals. Its
// error is about what could not be asked or saved: the rest is settled, and nobody is cancelled for it.
func (a *Arms) Look(ctx context.Context) error {
	a.looking.Lock()
	defer a.looking.Unlock()
	// In this order: what allows a container is published before it is made.
	there, unasked := a.Launcher.List(ctx)
	all, err := a.Keeper.Launches(ctx)
	err = errors.Join(unasked, err)
	for _, h := range all {
		if step, said := judge(h, there, unasked); step != "" {
			err = errors.Join(err, a.save(ctx, h.Attempt.ID, step, said))
		}
	}
	return err
}

// judge is the step that is seen now and not saved yet, or "".
func judge(h saved.Held, there []launcher.Container, unasked error) (step string, said saved.Said) {
	switch h.Step {
	case "CLAIMED", "CREATE_OBSERVED", "ENDED":
		return "", said // no container is known, no start was allowed, or nothing comes any more
	}
	unknown := func(why string) (string, saved.Said) {
		if h.Step != "START_ARMED" {
			return "", said
		}
		return "LAUNCH_UNKNOWN", saved.Said{Unknown: why}
	}
	i := slices.IndexFunc(there, func(c launcher.Container) bool { return mine(c, h) })
	switch {
	case unasked != nil:
		return unknown("the engine could not be asked")
	case h.Step == "CREATE_ARMED" && i < 0:
		return "", said // that nothing is there proves nothing: a create can still finish.
	case h.Step == "CREATE_ARMED":
		return "CREATE_OBSERVED", saved.Said{Container: there[i].ID}
	case i < 0 && h.Started.IsZero():
		return unknown("its container is gone, and nobody saw it run")
	case i < 0:
		return "ENDED", saved.Said{Exit: &saved.Exit{Gone: true}}
	}
	c := there[i]
	if h.Started.IsZero() {
		said.Started = c.Started
	}
	switch {
	case c.State == launcher.NeverStarted:
		return unknown("its container has not started, and a delayed start could still arrive")
	case c.State == launcher.Ended:
		said.Exit = &saved.Exit{Finished: c.Finished, Code: c.Code}
		return "ENDED", said
	case h.Started.IsZero():
		return "SEEN_RUNNING", said // its pane is not known yet
	}
	return "", said
}

// mine says whether c is this launch's container: the one with the saved ID, or before there is one, any with the digest
// of all that was asked for, its name, its labels and its user among it.
func mine(c launcher.Container, h saved.Held) bool {
	return (h.Container == "" || c.ID == h.Container) && c.Digest() == h.Create.Settings
}
