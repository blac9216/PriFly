//go:build linux

package arms

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
)

// held is a published launch, whether its Launch works now, and whether it goes on, or may still be not seen.
type held struct {
	saved.Held
	works, goes bool
}

// spent says that its launch stopped before any start was allowed.
func (h held) spent() bool {
	return !h.goes && slices.Contains([]string{"CLAIMED", "CREATE_ARMED", "CREATE_OBSERVED"}, h.Step)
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
		until, works := a.going[h.Attempt.ID]
		all = append(all, held{h, works && until.IsZero(), a.goes(h.Attempt.ID)})
	}
	return all, err
}

// Spent names the attempts whose launch stopped before any start was allowed. Nothing of them can run, and each holds
// its Work Item until it is ended.
func (a *Arms) Spent(ctx context.Context) (spent []string, err error) {
	all, err := a.launches(ctx)
	for _, h := range all {
		if h.spent() {
			spent = append(spent, h.Attempt.ID)
		}
	}
	return spent, err
}

// Look compares every launch with what is there, once, and saves what it saw. The caller repeats it at intervals. Its
// error is about what could not be asked or saved: the rest is settled, and nobody is cancelled for it.
func (a *Arms) Look(ctx context.Context) error {
	return a.look(ctx, "")
}

// Running is for channel.Server: whether the attempt runs, and whether that is known, for an authenticated message. If
// nobody saw its container run yet, this looks first, and saves what it sees.
func (a *Arms) Running(ctx context.Context, attempt string) (running, known bool) {
	l, _, err := a.Keeper.Launch(ctx, attempt)
	if err == nil && l.Started.IsZero() {
		_ = a.look(ctx, attempt) // what it could not find out isn't known below
		l, _, err = a.Keeper.Launch(ctx, attempt)
	}
	return slices.Contains([]string{"SEEN_RUNNING", "PANE_KNOWN", "PANE_LOST"}, l.Step), err == nil && !l.Started.IsZero()
}

// alone waits until nobody else holds looking, and takes it.
func (a *Arms) alone(ctx context.Context) error {
	for !a.looking.TryLock() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	return nil
}

// look settles one attempt, or every one if only is empty.
func (a *Arms) look(ctx context.Context, only string) error {
	if err := a.alone(ctx); err != nil {
		return err
	}
	defer a.looking.Unlock()
	// In this order: a pane is started before its container, and what allows a container is published before it is made.
	var now there
	now.containers, now.unasked = a.Launcher.List(ctx)
	now.panes, now.noList = a.Panes.List(ctx)
	all, err := a.launches(ctx)
	if now.unasked == nil && err == nil {
		a.compare(now.containers, all)
	}
	for _, h := range all {
		for only == "" || h.Attempt.ID == only {
			step, said := a.judge(ctx, h, &now)
			if step == "" {
				break
			}
			failed := a.save(ctx, h.Attempt.ID, step, said)
			if errors.Is(failed, saved.ErrWaiting) { // a message is answered before the end is saved
				if !h.Started.IsZero() {
					break // the next look ends it
				}
				step, said.Exit = "SEEN_RUNNING", nil
				failed = a.save(ctx, h.Attempt.ID, step, said)
			}
			if errors.Is(failed, saved.ErrClosed) {
				break // its cleanup ends it
			}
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

// allowed says whether the saved steps allow c as it is: this launch's, as it was asked for, and not started too early.
func allowed(c launcher.Container, h held) bool {
	early := h.Step == "CREATE_ARMED" || h.Step == "CREATE_OBSERVED"
	return h.Create != nil && h.Step != "RETIRED" && mine(c, h) && c.Digest() == h.Create.Settings && (c.State == launcher.NeverStarted || !early)
}

// compare notes the containers that no saved step allows.
func (a *Arms) compare(containers []launcher.Container, all []held) {
	var strange []string
	for _, c := range containers {
		if !slices.ContainsFunc(all, func(h held) bool { return allowed(c, h) }) {
			strange = append(strange, fmt.Sprintf("%s (attempt %q)", c.ID, c.Label(launcher.AttemptLabel)))
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.looked, a.strange = true, strange
}

// Stopped says why no attempt is launched now, or "". It ends by itself, once a look finds nothing strange.
func (a *Arms) Stopped() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.looked {
		return "nobody has seen yet which containers are there"
	} else if len(a.strange) > 0 {
		return "no saved step allows these containers: " + strings.Join(a.strange, ", ")
	}
	return ""
}

// program is a saved pane as the terminal server knows it.
func program(p *saved.Pane) herdr.Program {
	return herdr.Program{PaneID: p.Pane, TerminalID: p.Terminal, Argv: p.Argv, Server: herdr.Process{PID: int(p.Server.PID), Start: p.Server.Start},
		Process: herdr.Process{PID: int(p.Process.PID), Start: p.Process.Start}}
}

// pane finds the pane of a container that runs, if it is not saved yet, or says how it was lost. It does neither if that
// is not known.
func (a *Arms) pane(ctx context.Context, h held, now *there) (found *saved.Pane, lost string) {
	switch p := h.Pane; {
	case p != nil && p.None:
		return nil, "ABSENT"
	case p != nil:
		is, _, _, err := a.Panes.Look(ctx, program(p))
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
