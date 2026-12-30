//go:build linux

package arms

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/store"
)

const unknown, running = "LAUNCH_UNKNOWN ADMITTED", "SEEN_RUNNING RUNNING"

// want checks an attempt's published step, and its state.
func (r *rig) want(t *testing.T, name string, n int, want string) saved.Launch {
	t.Helper()
	l, _, err := r.keeper.Launch(ctx, attempttest.ID("att", n))
	var a struct{ State string }
	err2 := r.db.Published.Read(func(v *store.View) error {
		b, _, err := v.Record(ctx, attempttest.ID("att", n))
		return errors.Join(err, json.Unmarshal(b, &a))
	})
	if err := errors.Join(err, err2); err != nil || l.Step+" "+a.State != want {
		t.Errorf("%s: %s %s, want %s, %v", name, l.Step, a.State, want, err)
	}
	return l
}

func (r *rig) look(t *testing.T) {
	t.Helper()
	if err := r.Look(ctx); err != nil {
		t.Error(err)
	}
}

func (r *rig) launch(t *testing.T, n int) {
	t.Helper()
	if err := r.Launch(ctx, r.plan(t, n)); err != nil {
		t.Error(err)
	}
}

// Whatever stops a launch, a restart after it or not: no call is sent again, and one look says what became of it.
func TestAStoppedLaunch(t *testing.T) {
	r, n := begin(t), 3
	for _, c := range []struct{ step, refuse, lose, want string }{
		{"CREATE_ARMED", "", "", "CLAIMED ADMITTED"},
		{"", "create", "", "CREATE_ARMED ADMITTED"},
		{"", "", "create", "CREATE_OBSERVED ADMITTED"},
		{"CREATE_OBSERVED", "", "", "CREATE_OBSERVED ADMITTED"},
		{"START_ARMED", "", "", "CREATE_OBSERVED ADMITTED"},
		{"", "permit", "", unknown},
		{"", "", "permit", unknown},
		{"", "pane", "", unknown},
		{"", "", "pane", running},
		{"", "", "", running},
	} {
		for _, again := range []bool{false, true} {
			r.Keeper, r.world.refuse, r.world.lose = stopping{r.keeper, r.db, c.step, "refused"}, c.refuse, c.lose
			if err := r.Launch(ctx, r.plan(t, n)); (err == nil) != (c.step+c.refuse+c.lose == "") {
				t.Errorf("%+v: %v", c, err)
			}
			r.Keeper, r.world.refuse, r.world.lose, r.world.calls = r.keeper, "", "", nil
			if again {
				r.restart(r.Given)
			}
			r.look(t)
			r.want(t, "after "+c.step+c.refuse+c.lose, n, c.want)
			before := r.sequence(t)
			if r.look(t); r.sequence(t) != before || len(r.world.calls) != 2 || !strings.HasSuffix(r.world.calls[0], " list") || !strings.HasSuffix(r.world.calls[1], " list") {
				t.Errorf("%+v: calls %q, and the second look saved %d", c, r.world.calls, r.sequence(t)-before)
			}
			n++
		}
	}
}

func (r *rig) sequence(t *testing.T) (n int64) {
	t.Helper()
	if err := r.db.Published.Read(func(v *store.View) error { n = v.Sequence(); return nil }); err != nil {
		t.Fatal(err)
	}
	return n
}

// Every row of the table about containers, from the start on and after the container was seen running.
func TestWhatBecameOfAContainer(t *testing.T) {
	r, n := begin(t), 3
	ends := func(c *launcher.Container) { // it was started once more before it ended
		c.State, c.Started, c.Finished, c.Code = launcher.Ended, start.Add(2*time.Second), start.Add(3*time.Second), 3
	}
	for _, c := range []struct {
		name         string
		change       func(*launcher.Container)
		first, later string // the step from START_ARMED, and from SEEN_RUNNING
	}{
		{"running", func(*launcher.Container) {}, running, running},
		{"ended", ends, "ENDED DRAINING", "ENDED DRAINING"},
		{"gone", func(c *launcher.Container) { *c = launcher.Container{} }, unknown, "ENDED DRAINING"},
		{"another one has its settings", func(c *launcher.Container) { c.ID = strings.Repeat("e", 64) }, unknown, "ENDED DRAINING"},
		{"never started", func(c *launcher.Container) { c.State, c.Started = launcher.NeverStarted, time.Time{} }, unknown, ""},
		{"the engine can't be asked", nil, unknown, running},
	} {
		for _, ran := range []bool{false, true} {
			want := map[bool]string{false: c.first, true: c.later}[ran]
			if want == "" {
				continue
			}
			r.launch(t, n)
			if ran {
				r.look(t)
				r.want(t, c.name+", first", n, running)
			}
			r.restart(r.Given)
			if c.change == nil {
				r.world.refuse = "list"
			} else {
				c.change(&r.world.there[len(r.world.there)-1])
			}
			if err := r.Look(ctx); errors.Is(err, lost) != (c.change == nil) || c.change != nil && err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			l := r.want(t, c.name, n, want)
			if e := l.Exit; e != nil && *e != (saved.Exit{Gone: true}) && (c.name != "ended" || e.Code != 3 || !e.Finished.Equal(start.Add(3*time.Second))) || c.name == "ended" && e.Gone {
				t.Errorf("%s: %+v", c.name, e)
			}
			if ran && !l.Started.Equal(seen) {
				t.Errorf("%s: started %s", c.name, l.Started)
			}
			before := r.sequence(t)
			_ = r.Look(ctx)
			if r.sequence(t) != before {
				t.Errorf("%s: a second look saved more", c.name)
			}
			r.world.refuse = ""
			n++
		}
	}
}

// What nobody knew is saved once it is seen.
func TestAfterAnUnknownLaunch(t *testing.T) {
	r := begin(t)
	r.world.lose = "permit"
	for i, c := range []struct {
		is   launcher.State
		want string
	}{{launcher.Running, running}, {launcher.Ended, "ENDED DRAINING"}} {
		if err := r.Launch(ctx, r.plan(t, 3+i)); !errors.Is(err, lost) {
			t.Error(err)
		}
		r.look(t)
		r.want(t, "not started yet", 3+i, unknown)
		r.world.there[i].State, r.world.there[i].Started, r.world.there[i].Code = c.is, seen, 3
		r.look(t)
		if l := r.want(t, "started late", 3+i, c.want); !l.Started.Equal(seen) || (l.Exit != nil) != (c.is == launcher.Ended) || l.Exit != nil && l.Exit.Code != 3 {
			t.Errorf("%s: started %s, %+v", c.is, l.Started, l.Exit)
		}
	}
}

// A create can finish after its caller has gone, and is seen only by a later list. Nothing is said to be absent.
func TestACreateThatFinishesLate(t *testing.T) {
	r := begin(t)
	for i, again := range []bool{false, true} {
		n := 3 + i
		r.world.lose = "create"
		if err := r.Launch(ctx, r.plan(t, n)); !errors.Is(err, lost) {
			t.Error(err)
		}
		late := r.world.there
		r.world.there = nil
		for range 2 {
			r.look(t)
			r.want(t, "a list finds nothing", n, "CREATE_ARMED ADMITTED")
		}
		if again {
			r.restart(r.Given)
		}
		name, user := late[i], late[i]
		name.Name, user.ID, user.Config = "other", strings.Repeat("e", 64), maps.Clone(user.Config)
		user.Config["User"] = "20009:20009"
		for what, other := range map[string]launcher.Container{"another name": name, "another user": user} {
			r.world.there = append(slices.Clone(late[:i]), other)
			r.look(t)
			r.want(t, "one with "+what, n, "CREATE_ARMED ADMITTED")
		}
		late[i].State, late[i].Started = launcher.Running, seen // whoever started it: no step allowed that
		r.world.there, r.world.calls = append([]launcher.Container{user}, late...), nil
		r.look(t)
		r.look(t)
		r.world.there = late
		if l := r.want(t, "it is there", n, "CREATE_OBSERVED ADMITTED"); l.Container != container(r.attempt) || l.User != int64(20001+i) || len(r.world.calls) != 2 {
			t.Errorf("%+v after %q", l, r.world.calls)
		}
	}
}

// free says whether whoever wants the lock gets it now.
func free(m *sync.Mutex) bool {
	got := m.TryLock()
	if got {
		m.Unlock()
	}
	return got
}

type locked struct {
	*saved.Keeper
	r *rig
	t *testing.T
}

func (k locked) Launches(ctx context.Context) ([]saved.Held, error) {
	if free(&k.r.looking) {
		k.t.Error("another look is let in")
	}
	return k.Keeper.Launches(ctx)
}

func TestALookGoesOnAlone(t *testing.T) {
	r := begin(t)
	r.Keeper = locked{r.keeper, r, t}
	r.world.at = func() {
		if free(&r.looking) {
			t.Error("another look is let in")
		}
	}
	r.look(t)
	r.Keeper, r.world.at = r.keeper, func() { // a whole launch, just before the containers are listed
		r.world.at = nil
		r.launch(t, 3)
	}
	r.look(t)
	r.want(t, "launched during the look", 3, running)
	r.Keeper = unread{r.keeper}
	if err := r.Look(ctx); !errors.Is(err, lost) {
		t.Error(err)
	}
}

// What can't be saved for one attempt keeps nothing from the others.
func TestOneThatCannotBeSaved(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.launch(t, 4)
	r.world.there[0].State = launcher.Ended
	answered := r.keeper.Received(attempttest.ID("att", 3))
	if err := r.Look(ctx); !errors.Is(err, saved.ErrWaiting) {
		t.Error(err)
	}
	r.want(t, "a message waits", 3, "START_ARMED ADMITTED")
	r.want(t, "another one", 4, running)
	answered()
	r.look(t)
	r.want(t, "it was answered", 3, "ENDED DRAINING")
}
