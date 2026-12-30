//go:build linux

package attempttest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/workspaces"
)

var (
	// ErrLost is a call's error when its reply is lost.
	ErrLost = errors.New("no reply")
	// Seen is when a World's containers start.
	Seen = Start.Add(time.Second + time.Nanosecond)
	// Folders is where a World's launcher finds what it mounts.
	Folders = workspaces.Folders{Root: "/srv/pf"}
)

// World is the launcher, and with Terminals the terminal server. It notes each call, with the step that is published by
// then. The reply to the call named Lose is lost, although it worked. The one named Refuse does nothing.
type World struct {
	Step         func() string
	Calls        []string
	Lose, Refuse string
	User         string // whom it makes a container for, if not for the one that was asked for
	Containers   []launcher.Container
	Panes        []herdr.Pane
	Is           herdr.State      // what a pane that is known is now
	Still        bool             // a pane doesn't start its container
	At           func(now string) // runs before each call, and after it as "made", "shown" and "listed"
}

func (w *World) call(t string, about ...string) error {
	w.now(t)
	w.Calls = append(w.Calls, strings.Join(append([]string{w.Step(), t}, about...), " "))
	if t == w.Lose || t == w.Refuse {
		return ErrLost
	}
	return nil
}

func (w *World) now(t string) {
	if w.At != nil {
		w.At(t)
	}
}

// Container is the ID of an attempt's container.
func Container(attempt string) string { return strings.Repeat(attempt[len("att_"):], 2) }

func (w *World) Create(_ context.Context, spec launcher.Spec, item, view string) (launcher.Container, error) {
	attempt := spec.Labels[launcher.AttemptLabel]
	err := w.call("create", spec.Name, spec.User, fmt.Sprint(spec.Labels, spec.Mounts), item+"/"+view)
	spec.Mounts = []launcher.Mount{{Source: "/srv/pf/given/" + attempt, Target: "/run/prifly/given", ReadOnly: true}}
	at := "/srv/pf/work/" + item
	if view != "" {
		at = "/srv/pf/view/" + view
	}
	if item+view != "" {
		spec.Mounts = append(spec.Mounts, launcher.Mount{Source: at + "/tree", Target: "/work/tree"}, launcher.Mount{Source: at + "/cache", Target: "/work/cache"})
	}
	if w.User != "" {
		spec.User = w.User
	}
	made := spec.Made()
	made.ID = Container(attempt)
	if w.Refuse != "create" {
		w.Containers = append(w.Containers, made)
	}
	w.now("made")
	return made, err
}

func (w *World) List(context.Context) ([]launcher.Container, error) {
	err, all := w.call("list"), slices.Clone(w.Containers)
	w.now("listed")
	return all, err
}

func (w *World) Permit(_ context.Context, attempt, id string) error {
	return w.call("permit", attempt, id)
}

// Terminals is the half of the World with the panes.
type Terminals struct{ *World }

func (w Terminals) Start(_ context.Context, attempt, id string) (herdr.Pane, error) {
	err := w.call("pane", attempt, id)
	for i := range w.Containers {
		if c := &w.Containers[i]; c.ID == id && !w.Still && w.Refuse != "pane" {
			c.State, c.Started = launcher.Running, Seen
		}
	}
	if w.Refuse != "pane" {
		p := herdr.Pane{Attempt: attempt, ID: id, Watched: herdr.Watched{Observation: herdr.Observation{State: herdr.StateRunning}}}
		p.Program = herdr.Program{PaneID: "w1:p1", TerminalID: "t1", Server: herdr.Process{PID: 60, Start: "6"}, Process: herdr.Process{PID: 70, Start: "7"}, Argv: []string{"/l", attempt, id}}
		w.Panes = append(w.Panes, p)
	}
	w.now("shown")
	return herdr.Pane{}, err
}

func (w Terminals) Look(_ context.Context, p herdr.Program) (now herdr.Watched, _ herdr.Untrusted, _ bool, err error) {
	err = w.call("look", fmt.Sprint(p))
	now.State = w.Is
	return now, "", false, err
}

func (w Terminals) List(context.Context) ([]herdr.Pane, error) {
	return slices.Clone(w.Panes), w.call("panes")
}
