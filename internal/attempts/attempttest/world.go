//go:build linux

package attempttest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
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
// then. The reply to the call named Lose is lost, although it worked. The one named Refuse does nothing,
// and neither does the close of a pane whose ID it is.
type World struct {
	mu           sync.Mutex // held while anything below changes, but not while At or Step runs
	Step         func() string
	Calls        []string
	Lose, Refuse string
	User         string // whom it makes a container for, if not for the one that was asked for
	Containers   []launcher.Container
	Panes        []herdr.Pane
	Is           herdr.State                // what a pane that is known is now
	Why          string                     // the reason for that
	Shows        herdr.Untrusted            // what each pane shows, which is the end of more
	Still        bool                       // a pane doesn't start its container
	At           func(now string)           // runs before each call, and after it as "made", "shown" and "listed"
	Places       map[workspaces.Place]int64 // whose the folders are. PriFly's own are 0's
}

// Files is the World's folders, as the controller sees them.
type Files struct{ *World }

func (f Files) List(p workspaces.Place, attempt string) ([]launcher.Mount, error) {
	return Folders.List(p, attempt)
}

func (f Files) Make(_ context.Context, p workspaces.Place, repo, commit string) error {
	err := f.call("make", fmt.Sprint(p), repo, commit)
	f.Change(func() {
		if _, there := f.Places[p]; there {
			err = fs.ErrExist
		} else if f.Refuse != "make" {
			f.Places[p] = 0
		}
	})
	return err
}

func (f Files) Remove(p workspaces.Place) error {
	err := f.call("delete", fmt.Sprint(p))
	f.Change(func() {
		if f.Places[p] != 0 {
			err = fs.ErrPermission
		} else if f.Refuse != "delete" {
			delete(f.Places, p)
		}
	})
	return err
}

// give passes the folders on, if a request names some and they are from's or to's.
func (w *World) give(item, view string, from, to int64) error {
	p := workspaces.Work(item)
	if view != "" {
		p = workspaces.View(view)
	}
	if of, there := w.Places[p]; item+view != "" && (!there || of != from && of != to) {
		return fmt.Errorf("%v is %d's, not %d's", p, of, from)
	} else if there {
		w.Places[p] = to
	}
	return nil
}

func (w *World) GiveBack(_ context.Context, attempt, item, view string, user uint32) error {
	err := w.call("back", attempt, item+"/"+view, fmt.Sprint(user))
	w.Change(func() {
		if slices.ContainsFunc(w.Containers, func(c launcher.Container) bool { return c.Label(launcher.AttemptLabel) == attempt }) {
			err = errors.New("its container is there")
		} else if w.Refuse != "back" {
			err = errors.Join(err, w.give(item, view, int64(user), 0))
		}
	})
	return err
}

func (w *World) call(t string, about ...string) error {
	w.now(t)
	step := w.Step()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Calls = append(w.Calls, strings.Join(append([]string{step, t}, about...), " "))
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

// Change runs f while nobody else uses the World.
func (w *World) Change(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f()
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
	var user int64
	fmt.Sscanf(spec.User, "%d", &user)
	w.Change(func() {
		if w.Refuse == "create" {
			return
		} else if refused := w.give(item, view, 0, user); refused != nil {
			err = refused
			return
		}
		w.Containers = append(w.Containers, made)
	})
	w.now("made")
	return made, err
}

func (w *World) List(context.Context) (all []launcher.Container, _ error) {
	err := w.call("list")
	w.Change(func() { all = slices.Clone(w.Containers) })
	w.now("listed")
	return all, err
}

func (w *World) Remove(_ context.Context, attempt, id string) error {
	err := w.call("remove", attempt, id)
	w.Change(func() {
		if w.Refuse != "remove" {
			w.Containers = slices.DeleteFunc(w.Containers, func(c launcher.Container) bool { return c.ID == id })
		}
	})
	return err
}

func (w *World) Permit(_ context.Context, attempt, id string) error {
	return w.call("permit", attempt, id)
}

// Terminals is the half of the World with the panes.
type Terminals struct{ *World }

func (w Terminals) Start(_ context.Context, attempt, id string) (herdr.Pane, error) {
	err := w.call("pane", attempt, id)
	defer w.now("shown")
	w.mu.Lock()
	defer w.mu.Unlock()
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
	return herdr.Pane{}, err
}

func (w Terminals) Look(_ context.Context, p herdr.Program) (now herdr.Watched, text herdr.Untrusted, cut bool, err error) {
	err = w.call("look", fmt.Sprint(p))
	w.Change(func() { now.State, now.Reason, text = w.Is, w.Why, w.Shows })
	return now, text, text != "", err
}

func (w Terminals) List(context.Context) (all []herdr.Pane, _ error) {
	err := w.call("panes")
	w.Change(func() { all = slices.Clone(w.Panes) })
	return all, err
}

func (w Terminals) Close(_ context.Context, p herdr.Program) error {
	err := w.call("close", p.TerminalID)
	w.Change(func() {
		if w.Refuse == p.PaneID {
			err = ErrLost
		} else if w.Refuse != "close" {
			w.Panes = slices.DeleteFunc(w.Panes, func(o herdr.Pane) bool { return fmt.Sprint(o.Program) == fmt.Sprint(p) })
		}
	})
	return err
}
