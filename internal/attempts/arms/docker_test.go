//go:build linux

package arms

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/workerdocker"
)

// docker stands in for the doors. Its calls are noted among the World's, with the step that is published by then.
type docker struct {
	*rig
	fail string
	open map[string]workerdocker.Access
	held map[string][]string // at the last Settle
}

func (d *docker) note(call string) error {
	step := d.world.Step()
	d.world.Change(func() { d.world.Calls = append(d.world.Calls, step+" "+call) })
	if name, _, _ := strings.Cut(call, " "); name == d.fail || call == d.fail {
		return lost
	}
	return nil
}

func (d *docker) Load(_ context.Context, digest string, open func() (io.ReadCloser, error)) error {
	r, err := open()
	if err != nil {
		return err
	}
	b, err := io.ReadAll(r)
	return errors.Join(err, d.note("load "+digest+" "+string(b)))
}

func (d *docker) Open(_ context.Context, a workerdocker.Access) error {
	if _, is := d.open[a.Attempt]; is {
		return nil
	} else if err := d.note("open " + a.Attempt); err != nil {
		return err
	}
	d.open[a.Attempt] = a
	return nil
}

func (d *docker) Retire(_ context.Context, attempt string) error {
	delete(d.open, attempt)
	return d.note("strip " + attempt)
}

func (d *docker) Settle(_ context.Context, held workerdocker.Held) (err error) {
	d.held, err = held()
	return errors.Join(err, d.note("settle"))
}

// equipped is a rig with an engine for the Workers.
func equipped(t *testing.T) (*rig, *docker) {
	r := begin(t)
	d := &docker{rig: r, open: map[string]workerdocker.Access{}}
	r.Docker = d
	return r, d
}

// again is a new controller: no way to the engine is open any more.
func (d *docker) again() {
	d.restart(d.Given)
	d.Docker, d.open = d, map[string]workerdocker.Access{}
}

// with is attempt n's plan, with Docker and two images.
func (d *docker) with(t *testing.T, n int) Plan {
	p := d.plan(t, n)
	archive := func(what string) func() (io.ReadCloser, error) {
		return func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(what)), nil }
	}
	p.Docker, p.Images = true, map[string]func() (io.ReadCloser, error){"sha256:bb": archive("second"), "sha256:aa": archive("first")}
	return p
}

// did checks what the world was asked since the last time, but for what only looks. Of its own calls the names will do.
func (d *docker) did(t *testing.T, name, want string) {
	t.Helper()
	got := ""
	for _, c := range d.world.Calls {
		switch f := strings.Fields(c); f[1] {
		case "list", "panes", "look", "settle":
		case "load", "strip":
			got += c + ", "
		default:
			got += f[0] + " " + f[1] + ", "
		}
	}
	if d.world.Calls = nil; got != want {
		t.Errorf("%s: %s\nwant %s", name, got, want)
	}
}

// An attempt has its images and its way to the engine once its launch is saved and before its container may start, and
// again after a restart. All that it had there is gone before its folders are given back.
func TestAnAttemptWithDocker(t *testing.T) {
	for n, place := range map[int]string{3: "work/" + attempttest.ID("wi", 3), 4: "view/" + attempttest.ID("att", 4), 25: ""} {
		r, d := equipped(t)
		p, id := d.with(t, n), attempttest.ID("att", n)
		p.View = n == 4
		if err := r.Launch(ctx, p); err != nil {
			t.Fatal(err)
		}
		want := workerdocker.Access{Attempt: id, User: 20001, Images: []string{"sha256:aa", "sha256:bb"}}
		keeps, made, back := []string{"docker", "image/sha256:aa", "image/sha256:bb"}, "", ""
		if place != "" {
			want.Tree, want.Cache = "/srv/pf/"+place+"/tree", "/srv/pf/"+place+"/cache"
			keeps, made, back = append([]string{place}, keeps...), "CLAIMED make, ", "SEEN_RUNNING back, "
		}
		d.did(t, "launched", made+"CREATE_ARMED create, CREATE_OBSERVED load sha256:aa first, CREATE_OBSERVED load sha256:bb second, CREATE_OBSERVED open, START_ARMED permit, START_ARMED pane, ")
		if env := fmt.Sprint(r.world.Containers[0].Config["Env"]); env != "[HOME=/tmp DOCKER_HOST=unix:///run/prifly/given/docker.sock]" || len(p.Spec.Env) != 1 {
			t.Error(env, p.Spec.Env)
		}
		for range 2 {
			if got := d.open[id]; fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
				t.Errorf("%+v, want %+v", got, want)
			}
			d.again()
			r.retire(t) // before a look has seen it run, and after
			r.look(t)
		}
		r.cancel(t, n)
		d.again()
		r.world.Calls, d.fail = nil, "strip"
		if err := r.Retire(ctx); !errors.Is(err, lost) || !slices.Equal(d.held[id], keeps) {
			t.Error(err, d.held)
		}
		d.did(t, "not proved", "SEEN_RUNNING remove, SEEN_RUNNING strip "+id+", ")
		r.want(t, "not proved", n, "SEEN_RUNNING DRAINING")
		d.fail = "settle" // which holds up nobody's cleanup
		_ = r.Retire(ctx)
		d.did(t, "proved", "SEEN_RUNNING remove, SEEN_RUNNING strip "+id+", SEEN_RUNNING close, "+back+"SEEN_RUNNING delete, ")
		r.ended(t, "proved", n, "RELEASED", "CANCELLED")
		if d.fail = "settle"; !errors.Is(r.Retire(ctx), lost) || len(d.held) != 0 {
			t.Error("nobody is told what is left, or it is still held:", d.held)
		}
		d.did(t, "released", "")
	}
}

// A launch that doesn't get its images or its way to the engine starts no container, and nothing of it is left. While it
// goes on, nobody else opens the way: its images may still be missing. Without an engine it isn't even claimed.
func TestNoDockerNoContainer(t *testing.T) {
	r, d := equipped(t)
	for i, fail := range []string{"load", "open", "archive"} {
		n, p := 3+i, d.with(t, 3+i)
		if d.fail = fail; fail == "archive" {
			p.Images["sha256:bb"] = func() (io.ReadCloser, error) {
				if r.retire(t); len(d.held[r.attempt]) != 4 || len(d.open) != 0 {
					t.Error("its images aren't kept, or it is open:", d.held, d.open)
				}
				return nil, lost
			}
		}
		if err := r.Launch(ctx, p); !errors.Is(err, lost) || !strings.Contains(err.Error(), "stopped at its Docker: ") {
			t.Error(fail, err)
		}
		r.world.Calls, d.fail = nil, ""
		d.again() // a new controller knows it too
		r.retire(t)
		r.look(t)
		d.did(t, fail, "CREATE_OBSERVED remove, CREATE_OBSERVED strip "+r.attempt+", CREATE_OBSERVED back, CREATE_OBSERVED delete, ")
		if r.ended(t, fail, n, "RELEASED", "INTERRUPTED"); len(r.world.Containers)+len(d.open) != 0 {
			t.Error(fail, r.world.Containers, d.open)
		}
	}
	r.Docker = nil
	err := r.Launch(ctx, d.with(t, 9))
	if l, _, err2 := r.keeper.Launch(ctx, r.attempt); !errors.Is(err, errNoEngine) || err2 != nil || l.Step != "" {
		t.Error("it is claimed:", l, err, err2)
	}
}

// One that doesn't ask for Docker gets none, and what is wrong with the engine doesn't hold it up. One that has it goes
// on without an engine, or when its way can't be opened again, but it isn't ended without one.
func TestWithoutDocker(t *testing.T) {
	r, d := equipped(t)
	p := d.with(t, 3)
	p.Docker = false
	if err := errors.Join(r.Launch(ctx, p), r.Launch(ctx, d.with(t, 4))); err != nil {
		t.Error(err)
	}
	if env := fmt.Sprint(r.world.Containers[0].Config["Env"]); env != "[HOME=/tmp]" || len(d.open) != 1 {
		t.Error(env, d.open)
	}
	d.again()
	r.look(t)
	root := attempttest.Folders
	if attempttest.Folders.Root = ""; r.Retire(ctx) == nil {
		t.Error("nobody knows its folders, and it is opened")
	}
	attempttest.Folders = root
	if r.retire(t); len(d.open) != 1 {
		t.Error("after a restart:", d.open)
	}
	r.cancel(t, 3)
	delete(d.open, r.attempt)
	d.fail, r.world.Refuse = "open", "list"
	if err := r.Retire(ctx); strings.Count(err.Error(), lost.Error()) != 2 {
		t.Error(err)
	}
	r.world.Refuse = ""
	if err := r.Retire(ctx); !errors.Is(err, lost) {
		t.Error(err)
	}
	r.ended(t, "without", 3, "RELEASED", "CANCELLED")
	r.Docker, d.fail = nil, ""
	r.retire(t)
	r.want(t, "it goes on", 4, running)
	r.cancel(t, 4)
	if err := r.Retire(ctx); !errors.Is(err, errNoEngine) || !strings.Contains(err.Error(), "the cleanup of "+r.attempt+" waits") {
		t.Error(err)
	}
	r.want(t, "no engine", 4, "SEEN_RUNNING DRAINING")
	r.Docker = d
	r.retire(t)
	r.ended(t, "with its engine again", 4, "RELEASED", "CANCELLED")
}

// A way that can't be opened again is said, and the others are opened.
func TestOneWayStaysClosed(t *testing.T) {
	r, d := equipped(t)
	err := errors.Join(r.Launch(ctx, d.with(t, 3)), r.Launch(ctx, d.with(t, 4)))
	for _, n := range []int{3, 4} {
		d.again()
		d.fail = "open " + attempttest.ID("att", n)
		if got := r.Retire(ctx); err != nil || !errors.Is(got, lost) || len(d.open) != 1 {
			t.Error(n, err, got, d.open)
		}
	}
}
