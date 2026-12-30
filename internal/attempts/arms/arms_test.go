//go:build linux

package arms

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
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
	seen  = attempttest.Seen
	lost  = attempttest.ErrLost

	commit = strings.Repeat("c", 40)
)

type rig struct {
	*Arms
	keeper  *saved.Keeper
	db      *attempttest.DB
	world   *attempttest.World
	attempt string
	now     time.Time
	heard   []string // see hears
}

func begin(t *testing.T) *rig {
	t.Helper()
	db := attempttest.Admitted(t, saved.Types())
	k := &saved.Keeper{Lane: db.Lane, Published: db.Published, Generation: 7, Actor: attempttest.ID("act", 1), Now: func() time.Time { return start }}
	given := t.TempDir()
	if err := os.Chmod(given, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &rig{keeper: k, db: db, now: start}
	r.world = &attempttest.World{Is: herdr.StateRunning, Places: map[workspaces.Place]int64{}, Step: func() string { l, _, _ := k.Launch(ctx, r.attempt); return l.Step }}
	r.restart(given)
	r.look(t)
	r.world.Calls = nil
	return r
}

// restart is a new controller on what is published. The world goes on.
func (r *rig) restart(given string) {
	r.Arms = &Arms{Keeper: r.keeper, Launcher: r.world, Panes: attempttest.Terminals{World: r.world}, Users: saved.Users{First: 20001, Last: 20030}, Actor: r.keeper.Actor, Given: given,
		Folders: attempttest.Files{World: r.world}, Settle: time.Minute, Now: func() time.Time { return r.now }}
}

func (r *rig) plan(t *testing.T, n int) Plan {
	r.attempt = attempttest.ID("att", n)
	return Plan{Identity: r.db.Who(t, n), Kind: "work_item", Repo: "/repo", Commit: commit, Expires: start.Add(time.Hour), Allowed: []attempts.Kind{attempts.Result, attempts.Progress},
		Spec: launcher.Spec{Image: "sha256:" + strings.Repeat("b", 64), Argv: []string{"/worker"}, Env: []string{"HOME=/tmp"}},
		Give: map[string][]byte{"instructions.md": []byte("do it"), "sign-in": []byte("mine")}}
}

func TestALaunchInOrder(t *testing.T) {
	r := begin(t)
	for i, c := range []struct {
		n      int
		view   bool
		places string
		made   []string
		keeps  string
	}{{3, false, attempttest.ID("wi", 3) + "/", []string{"CLAIMED make {work " + attempttest.ID("wi", 3) + "} /repo " + commit}, "work/" + attempttest.ID("wi", 3)},
		{4, true, "/" + attempttest.ID("att", 4), []string{"CLAIMED make {view " + attempttest.ID("att", 4) + "} /repo " + commit}, "view/" + attempttest.ID("att", 4)}, {25, false, "/", nil, ""}} {
		p := r.plan(t, c.n)
		p.View, r.world.Calls = c.view, nil
		if err := r.Launch(ctx, p); err != nil {
			t.Fatal(err)
		}
		of, user := r.attempt, 20001+i
		if want := append(c.made, fmt.Sprintf("CREATE_ARMED create prifly-%s %d:%[2]d map[prifly.attempt:%[1]s] [] %[3]s", of, user, c.places),
			"START_ARMED permit "+of+" "+attempttest.Container(of), "START_ARMED pane "+of+" "+attempttest.Container(of)); !slices.Equal(r.world.Calls, want) {
			t.Errorf("%q\nwant %q", r.world.Calls, want)
		}
		got, err := channel.ReadCredentials(filepath.Join(r.Given, of, "credentials"))
		for name, want := range p.Give {
			if b, err := os.ReadFile(filepath.Join(r.Given, of, name)); !slices.Equal(b, want) {
				t.Errorf("%s: %q %v", name, b, err)
			}
		}
		b, _, err2 := r.keeper.Load(ctx, of)
		l, _, err3 := r.keeper.Launch(ctx, of)
		if err := errors.Join(err, err2, err3); err != nil || got.Identity != p.Identity || got.Identity != b.Identity || sha256.Sum256(got.Secret) != b.SecretDigest || !b.Expires.Equal(p.Expires) || len(b.Allowed) != 2 {
			t.Errorf("%+v, bound %+v, %v", got.Identity, b.Identity, err)
		}
		if l.Step != "START_ARMED" || l.User != int64(user) || l.Container != attempttest.Container(of) || l.Create.Name != "prifly-"+of || !slices.Equal(l.Create.Labels, []string{"prifly.attempt=" + of}) || strings.Join(l.Keeps, " ") != c.keeps {
			t.Errorf("%+v", l)
		}
		r.now = r.now.Add(time.Minute)
		if err := r.Launch(ctx, p); !errors.Is(err, saved.ErrClaimed) || len(r.world.Calls) != 3+len(c.made) {
			t.Error("the same attempt again:", err)
		}
	}
	p := r.plan(t, 5)
	p.Give["../x"] = nil
	r.world.Calls = nil
	if err := r.Launch(ctx, p); err == nil || !strings.Contains(err.Error(), "what it reads") || len(r.world.Calls) != 0 {
		t.Error("a file that can't be given:", err, r.world.Calls)
	}
}

// While a step is not published, the next is not taken. A refused one, and a lost reply, stop the launch, which says
// where. Nothing more is sent, and the last published step stays.
func TestNoStepBeforeTheOneThatAllowsIt(t *testing.T) {
	for _, c := range []struct {
		stop, last string
		calls      int
	}{{"CLAIMED", "", 0}, {"the secret's file", "CLAIMED", 0}, {"CREATE_ARMED", "CLAIMED", 1}, {"the create", "CREATE_ARMED", 2}, {"CREATE_OBSERVED", "CREATE_ARMED", 2},
		{"START_ARMED", "CREATE_OBSERVED", 2}, {"the permit", "START_ARMED", 3}, {"the pane", "START_ARMED", 4}} {
		for _, how := range []string{"held back", "refused"} {
			r := begin(t)
			p := r.plan(t, 3)
			_, r.world.Lose, _ = strings.Cut(c.stop, "the ")
			if r.Keeper = (stopping{r.keeper, r.db, c.stop, how}); c.stop == "the secret's file" {
				r.Given = "/nonexistent"
			}
			err := r.Launch(ctx, p)
			_, missing := os.Stat(filepath.Join(r.Given, r.attempt))
			if err == nil || !strings.Contains(err.Error(), r.attempt+" stopped at "+c.stop+": ") || len(r.world.Calls) != c.calls || os.IsNotExist(missing) != (c.last == "" || r.Given == "/nonexistent") {
				t.Errorf("%s %s: %v after %q, the secret's folder: %v", c.stop, how, err, r.world.Calls, missing)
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
	r.world.User = "20002:20002"
	if err := r.Launch(ctx, r.plan(t, 3)); err == nil || !strings.Contains(err.Error(), "stopped at the create: container "+attempttest.Container(r.attempt)+" is not") || len(r.world.Calls) != 2 {
		t.Errorf("%v after %q", err, r.world.Calls)
	}
}

type unread struct{ *saved.Keeper }

func (unread) Launches(context.Context) ([]saved.Held, error) { return nil, lost }

func TestAClaimThatCannotBeReadStops(t *testing.T) {
	r := begin(t)
	r.Keeper = unread{r.keeper}
	if err := r.Launch(ctx, r.plan(t, 3)); !errors.Is(err, lost) || !strings.Contains(err.Error(), "stopped at CREATE_ARMED: ") || len(r.world.Calls) != 0 {
		t.Errorf("%v after %q", err, r.world.Calls)
	}
	r.Keeper, r.Folders = r.keeper, workspaces.Folders{} // its mounts can't be listed
	if err := r.Launch(ctx, r.plan(t, 4)); err == nil || !strings.Contains(err.Error(), "stopped at CREATE_ARMED: ") || len(r.world.Calls) != 0 {
		t.Errorf("%v after %q", err, r.world.Calls)
	}
	r.want(t, "no mounts", 4, "CLAIMED ADMITTED")
	r.restart(r.Given)
	r.look(t)
	for name, how := range map[int]string{5: "make", 6: ""} { // its folders can't be made, or a view is there
		p := r.plan(t, name)
		p.View, r.world.Refuse, r.world.Places[workspaces.View(attempttest.ID("att", 6))] = true, how, 0
		if err := r.Launch(ctx, p); err == nil || errors.Is(err, fs.ErrExist) != (how == "") || !strings.Contains(err.Error(), "stopped at CREATE_ARMED: ") {
			t.Errorf("%q: %v", how, err)
		}
		r.want(t, "no folders", name, "CLAIMED ADMITTED")
	}
}
