//go:build linux

package arms

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/internal/workspaces"
)

var (
	ctx   = context.Background()
	start = attempttest.Start
	seen  = start.Add(time.Second + time.Nanosecond) // when a container started
	lost  = errors.New("no reply")
)

// world is the launcher and the terminal server. It notes each call, with the step that is published by then. The reply
// to the call named lose is lost, although it worked. The one named refuse does nothing.
type world struct {
	rig          *rig
	calls        []string
	lose, refuse string
	user         string // whom it makes a container for, if not for the one that was asked for
	there        []launcher.Container
	panes        []herdr.Pane
	is           herdr.State      // what a pane that is known is now
	still        bool             // a pane doesn't start its container
	at           func(now string) // runs before each call, and after it as "made", "shown" and "listed"
}

func (w *world) call(t string, about ...string) error {
	w.now(t)
	l, _, err := w.rig.keeper.Launch(ctx, w.rig.attempt)
	w.calls = append(w.calls, strings.Join(append([]string{l.Step, t}, about...), " "))
	if t == w.lose || t == w.refuse {
		err = lost
	}
	return err
}

func (w *world) now(t string) {
	if w.at != nil {
		w.at(t)
	}
}

// container is the ID of an attempt's container.
func container(attempt string) string { return strings.Repeat(attempt[len("att_"):], 2) }

func (w *world) Create(_ context.Context, spec launcher.Spec, item, view string) (launcher.Container, error) {
	err := w.call("create", spec.Name, spec.User, fmt.Sprint(spec.Labels, spec.Mounts), item+"/"+view)
	spec.Mounts = []launcher.Mount{{Source: "/srv/pf/given/" + w.rig.attempt, Target: "/run/prifly/given", ReadOnly: true}}
	at := "/srv/pf/work/" + item
	if view != "" {
		at = "/srv/pf/view/" + view
	}
	if item+view != "" {
		spec.Mounts = append(spec.Mounts, launcher.Mount{Source: at + "/tree", Target: "/work/tree"}, launcher.Mount{Source: at + "/cache", Target: "/work/cache"})
	}
	if w.user != "" {
		spec.User = w.user
	}
	made := spec.Made()
	made.ID = container(w.rig.attempt)
	if w.refuse != "create" {
		w.there = append(w.there, made)
	}
	w.now("made")
	return made, err
}

func (w *world) List(context.Context) ([]launcher.Container, error) {
	err, all := w.call("list"), slices.Clone(w.there)
	w.now("listed")
	return all, err
}

func (w *world) Permit(_ context.Context, attempt, id string) error {
	return w.call("permit", attempt, id)
}

// terminals is the half of the world with the panes.
type terminals struct{ *world }

func (w terminals) Start(_ context.Context, attempt, id string) (herdr.Pane, error) {
	err := w.call("pane", attempt, id)
	for i := range w.there {
		if c := &w.there[i]; c.ID == id && !w.still && w.refuse != "pane" {
			c.State, c.Started = launcher.Running, seen
		}
	}
	if w.refuse != "pane" {
		p := herdr.Pane{Attempt: attempt, ID: id, Watched: herdr.Watched{Observation: herdr.Observation{State: herdr.StateRunning}}}
		p.Program = herdr.Program{PaneID: "w1:p1", TerminalID: "t1", Server: herdr.Process{PID: 60, Start: "6"}, Process: herdr.Process{PID: 70, Start: "7"}, Argv: []string{"/l", attempt, id}}
		w.panes = append(w.panes, p)
	}
	w.now("shown")
	return herdr.Pane{}, err
}

func (w terminals) Look(_ context.Context, p herdr.Program) (now herdr.Watched, _ herdr.Untrusted, _ bool, err error) {
	err = w.call("look", fmt.Sprint(p))
	now.State = w.is
	return now, "", false, err
}

func (w terminals) List(context.Context) ([]herdr.Pane, error) {
	return slices.Clone(w.panes), w.call("panes")
}

type rig struct {
	*Arms
	keeper  *saved.Keeper
	db      *attempttest.DB
	world   *world
	attempt string
	now     time.Time
}

func begin(t *testing.T) *rig {
	t.Helper()
	db := attempttest.Admitted(t, saved.Types())
	k := &saved.Keeper{Lane: db.Lane, Published: db.Published, Generation: 7, Actor: attempttest.ID("act", 1), Now: func() time.Time { return start }}
	given := t.TempDir()
	if err := os.Chmod(given, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &rig{keeper: k, db: db, world: &world{is: herdr.StateRunning}, now: start}
	r.world.rig = r
	r.restart(given)
	return r
}

// restart is a new controller on what is published. The world goes on.
func (r *rig) restart(given string) {
	r.Arms = &Arms{Keeper: r.keeper, Launcher: r.world, Panes: terminals{r.world}, Users: saved.Users{First: 20001, Last: 20030}, Actor: r.keeper.Actor, Given: given,
		Folders: workspaces.Folders{Root: "/srv/pf"}, Settle: time.Minute, Now: func() time.Time { return r.now }}
}

func (r *rig) plan(t *testing.T, n int) Plan {
	r.attempt = attempttest.ID("att", n)
	return Plan{Identity: r.db.Who(t, n), Kind: "work_item", Expires: start.Add(time.Hour), Allowed: []attempts.Kind{attempts.Result, attempts.Progress},
		Spec: launcher.Spec{Image: "sha256:" + strings.Repeat("b", 64), Argv: []string{"/worker"}, Env: []string{"HOME=/tmp"}}}
}

func TestALaunchInOrder(t *testing.T) {
	r := begin(t)
	for i, c := range []struct {
		n      int
		view   bool
		places string
	}{{3, false, attempttest.ID("wi", 3) + "/"}, {4, true, "/" + attempttest.ID("att", 4)}, {25, false, "/"}} {
		p := r.plan(t, c.n)
		p.View, r.world.calls = c.view, nil
		if err := r.Launch(ctx, p); err != nil {
			t.Fatal(err)
		}
		of, user := r.attempt, 20001+i
		if want := []string{fmt.Sprintf("CREATE_ARMED create prifly-%s %d:%[2]d map[prifly.attempt:%[1]s] [] %[3]s", of, user, c.places),
			"START_ARMED permit " + of + " " + container(of), "START_ARMED pane " + of + " " + container(of)}; !slices.Equal(r.world.calls, want) {
			t.Errorf("%q\nwant %q", r.world.calls, want)
		}
		got, err := channel.ReadCredentials(filepath.Join(r.Given, of, "credentials"))
		b, _, err2 := r.keeper.Load(ctx, of)
		l, _, err3 := r.keeper.Launch(ctx, of)
		if err := errors.Join(err, err2, err3); err != nil || got.Identity != p.Identity || got.Identity != b.Identity || sha256.Sum256(got.Secret) != b.SecretDigest || !b.Expires.Equal(p.Expires) || len(b.Allowed) != 2 {
			t.Errorf("%+v, bound %+v, %v", got.Identity, b.Identity, err)
		}
		if l.Step != "START_ARMED" || l.User != int64(user) || l.Container != container(of) || l.Create.Name != "prifly-"+of || !slices.Equal(l.Create.Labels, []string{"prifly.attempt=" + of}) {
			t.Errorf("%+v", l)
		}
		r.now = r.now.Add(time.Minute)
		if err := r.Launch(ctx, p); !errors.Is(err, saved.ErrClaimed) || len(r.world.calls) != 3 {
			t.Error("the same attempt again:", err)
		}
	}
}

// While a step is not published, the next is not taken. A refused one, and a lost reply, stop the launch, which says
// where. Nothing more is sent, and the last published step stays.
func TestNoStepBeforeTheOneThatAllowsIt(t *testing.T) {
	for _, c := range []struct {
		stop, last string
		calls      int
	}{{"CLAIMED", "", 0}, {"the secret's file", "CLAIMED", 0}, {"CREATE_ARMED", "CLAIMED", 0}, {"the create", "CREATE_ARMED", 1}, {"CREATE_OBSERVED", "CREATE_ARMED", 1},
		{"START_ARMED", "CREATE_OBSERVED", 1}, {"the permit", "START_ARMED", 2}, {"the pane", "START_ARMED", 3}} {
		for _, how := range []string{"held back", "refused"} {
			r := begin(t)
			p := r.plan(t, 3)
			_, r.world.lose, _ = strings.Cut(c.stop, "the ")
			if r.Keeper = (stopping{r.keeper, r.db, c.stop, how}); c.stop == "the secret's file" {
				r.Given = "/nonexistent"
			}
			err := r.Launch(ctx, p)
			_, missing := os.Stat(filepath.Join(r.Given, r.attempt))
			if err == nil || !strings.Contains(err.Error(), r.attempt+" stopped at "+c.stop+": ") || len(r.world.calls) != c.calls || os.IsNotExist(missing) != (c.last == "" || r.Given == "/nonexistent") {
				t.Errorf("%s %s: %v after %q, the secret's folder: %v", c.stop, how, err, r.world.calls, missing)
			}
			if l, _, err := r.keeper.Launch(ctx, r.attempt); err != nil || l.Step != c.last {
				t.Errorf("%s %s: %+v %v", c.stop, how, l, err)
			}
		}
	}
}

// stopping refuses one step, or lets the storage fail during it.
type stopping struct {
	*saved.Keeper
	db        *attempttest.DB
	step, how string
}

func (k stopping) take(ctx context.Context, step string, save func(context.Context) (publication.Answer, error)) (publication.Answer, error) {
	if k.step != step {
		return save(ctx)
	} else if k.how == "refused" {
		return publication.Answer{}, store.ErrStep
	}
	ctx, leave := context.WithCancel(ctx)
	k.db.Port.Fail.Store(&leave)
	return save(ctx)
}

func (k stopping) Claim(ctx context.Context, c store.Command, kind string, b attempts.Binding, u saved.Users) (publication.Answer, error) {
	return k.take(ctx, "CLAIMED", func(ctx context.Context) (publication.Answer, error) { return k.Keeper.Claim(ctx, c, kind, b, u) })
}

func (k stopping) Step(ctx context.Context, c store.Command, attempt, step string, said saved.Said) (publication.Answer, error) {
	return k.take(ctx, step, func(ctx context.Context) (publication.Answer, error) {
		return k.Keeper.Step(ctx, c, attempt, step, said)
	})
}

func TestAnotherContainerIsNotStarted(t *testing.T) {
	r := begin(t)
	r.world.user = "20002:20002"
	if err := r.Launch(ctx, r.plan(t, 3)); err == nil || !strings.Contains(err.Error(), "stopped at the create: container "+container(r.attempt)+" is not") || len(r.world.calls) != 1 {
		t.Errorf("%v after %q", err, r.world.calls)
	}
}

type unread struct{ *saved.Keeper }

func (unread) Launches(context.Context) ([]saved.Held, error) { return nil, lost }

func TestAClaimThatCannotBeReadStops(t *testing.T) {
	r := begin(t)
	r.Keeper = unread{r.keeper}
	if err := r.Launch(ctx, r.plan(t, 3)); !errors.Is(err, lost) || !strings.Contains(err.Error(), "stopped at CREATE_ARMED: ") || len(r.world.calls) != 0 {
		t.Errorf("%v after %q", err, r.world.calls)
	}
	r.Keeper, r.Folders.Root = r.keeper, "" // its mounts can't be listed
	if err := r.Launch(ctx, r.plan(t, 4)); err == nil || !strings.Contains(err.Error(), "stopped at CREATE_ARMED: ") || len(r.world.calls) != 0 {
		t.Errorf("%v after %q", err, r.world.calls)
	}
	r.want(t, "no mounts", 4, "CLAIMED ADMITTED")
}
