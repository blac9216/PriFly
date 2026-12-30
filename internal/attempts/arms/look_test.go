//go:build linux

package arms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/store"
)

const unknown, running = "LAUNCH_UNKNOWN ADMITTED", "SEEN_RUNNING RUNNING"

// want checks an attempt's published step, and its state.
// at is attempt n's launch as published, and its last step and state.
func (r *rig) at(t *testing.T, n int) (saved.Launch, string) {
	t.Helper()
	l, _, err := r.keeper.Launch(ctx, attempttest.ID("att", n))
	var a struct{ State string }
	err2 := r.db.Published.Read(func(v *store.View) error {
		b, _, err := v.Record(ctx, attempttest.ID("att", n))
		return errors.Join(err, json.Unmarshal(b, &a))
	})
	if err := errors.Join(err, err2); err != nil {
		t.Error(err)
	}
	return l, l.Step + " " + a.State
}

func (r *rig) want(t *testing.T, name string, n int, want string) saved.Launch {
	t.Helper()
	l, at := r.at(t, n)
	if at != want {
		t.Errorf("%s: %s, want %s", name, at, want)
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
	r, n, spent := begin(t), 3, []string(nil)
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
			r.Keeper, r.world.Refuse, r.world.Lose = stopping{r.keeper, r.db, c.step, "refused"}, c.refuse, c.lose
			if err := r.Launch(ctx, r.plan(t, n)); (err == nil) != (c.step+c.refuse+c.lose == "") {
				t.Errorf("%+v: %v", c, err)
			}
			r.Keeper, r.world.Refuse, r.world.Lose, r.world.Calls = r.keeper, "", "", nil
			if again {
				r.restart(r.Given)
				if err := r.Launch(ctx, r.plan(t, 26)); !errors.Is(err, ErrStopped) || !strings.Contains(err.Error(), "nobody has seen yet") {
					t.Error("a launch before the first look:", err)
				}
				r.plan(t, n)
			}
			r.look(t)
			r.want(t, "after "+c.step+c.refuse+c.lose, n, c.want)
			before := r.sequence(t)
			sends := func(call string) bool { return !regexp.MustCompile(" (list|panes|look.*)$").MatchString(call) }
			if r.look(t); r.sequence(t) != before || slices.ContainsFunc(r.world.Calls, sends) {
				t.Errorf("%+v: calls %q, and the second look saved %d", c, r.world.Calls, r.sequence(t)-before)
			}
			if strings.HasPrefix(c.want, "C") {
				spent = append(spent, r.attempt)
			}
			if got, err := r.Spent(ctx); err != nil || !slices.Equal(got, spent) {
				t.Errorf("%+v: %q are spent, want %q, %v", c, got, spent, err)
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
				r.world.Refuse = "list"
			} else {
				c.change(&r.world.Containers[len(r.world.Containers)-1])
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
			r.world.Refuse, r.world.Containers = "", nil
			r.look(t)
			n++
		}
	}
}

// Every row of the table about panes, from the start on, and after the pane was known.
func TestWhatBecameOfAPane(t *testing.T) {
	r, n := begin(t), 3
	is := func(s herdr.State) func(*herdr.Pane) { return func(*herdr.Pane) { r.world.Is = s } }
	refuse := func(call string) func(*herdr.Pane) { return func(*herdr.Pane) { r.world.Refuse = call } }
	for _, c := range []struct {
		name        string
		change      func(*herdr.Pane)
		first, late string // how it is lost, or "" if it isn't
	}{
		{"lost", is(herdr.StateLost), "LOST", "LOST"},
		{"ended", is(herdr.StateEnded), "ENDED", "ENDED"},
		{"unknown", is(herdr.StateUnknown), "", ""},
		{"it can't be asked", refuse("look"), "", ""},
		{"no pane can be asked", refuse("panes"), "", ""},
		{"none can be read", func(p *herdr.Pane) { *p = herdr.Pane{}; p.State = herdr.StateUnknown }, "", ""},
		{"another one can't be read", func(p *herdr.Pane) {
			r.world.Panes = []herdr.Pane{{Watched: herdr.Watched{Observation: herdr.Observation{State: herdr.StateUnknown}}}, *p}
		}, "", ""},
		{"another program", func(p *herdr.Pane) { p.Attempt, p.ID, p.State = "", "", herdr.StateLost }, "ABSENT", ""},
		{"another attempt", func(p *herdr.Pane) { p.Attempt = attempttest.ID("att", 1) }, "ABSENT", ""},
		{"another container", func(p *herdr.Pane) { p.ID = strings.Repeat("e", 64) }, "ABSENT", ""},
	} {
		for _, late := range []bool{false, true} {
			r.launch(t, n)
			if r.world.Panes = r.world.Panes[len(r.world.Panes)-1:]; late {
				r.look(t)
			}
			mine, how, want := r.world.Panes[0], map[bool]string{false: c.first, true: c.late}[late], running
			if c.change(&r.world.Panes[0]); how != "" {
				want = "PANE_LOST RUNNING"
			}
			refused := r.world.Refuse != ""
			r.world.Calls = nil
			if err := r.Look(ctx); errors.Is(err, lost) != refused || !refused && err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			if asked := strings.Join(r.world.Calls, " "); late && !strings.Contains(asked, "look "+fmt.Sprint(mine.Program)) {
				t.Errorf("%s: %s", c.name, asked)
			}
			l := r.want(t, c.name, n, want)
			listed := late || how != "ABSENT" && c.name != "none can be read" && c.name != "no pane can be asked"
			if known := l.Pane != nil && l.Pane.Process == (saved.Process{PID: 70, Start: "7"}) && l.Pane.Server.PID == 60; l.PaneLost != how || known != listed || how == "ABSENT" && !l.Pane.None {
				t.Errorf("%s, known before: %t: %+v, lost: %q", c.name, late, l.Pane, l.PaneLost)
			}
			before := r.sequence(t)
			if _ = r.Look(ctx); r.sequence(t) != before {
				t.Errorf("%s: a second look saved more", c.name)
			}
			r.world.Is, r.world.Refuse, r.world.Panes[0] = herdr.StateRunning, "", mine
			if r.look(t); how == "" && !listed {
				r.want(t, c.name+", found later", n, "PANE_KNOWN RUNNING")
			}
			n++
		}
	}
}

// A pane that could not be read when its container was first seen: what each later look finds is saved.
func TestAfterAPaneThatCannotBeRead(t *testing.T) {
	r := begin(t)
	for i, looks := range []string{"unread none ended", "unread found over gone", "unread found gone retired"} {
		r.launch(t, 3+i)
		mine := r.world.Panes[len(r.world.Panes)-1:]
		for _, now := range strings.Fields(looks) {
			want, how := running, "" // how the pane was lost, or the container ended
			switch now {
			case "unread":
				r.world.Panes = []herdr.Pane{{Watched: herdr.Watched{Observation: herdr.Observation{State: herdr.StateUnknown}}}}
			case "none":
				r.world.Panes, want, how = nil, "PANE_LOST RUNNING", "ABSENT"
			case "found":
				r.world.Panes, want = mine, "PANE_KNOWN RUNNING"
			case "over":
				r.world.Is, want, how = herdr.StateEnded, "PANE_LOST RUNNING", "ENDED"
			case "ended":
				r.world.Containers[i].State, r.world.Containers[i].Code, want, how = launcher.Ended, 3, "ENDED DRAINING", "false 3"
			case "gone":
				r.world.Containers, r.world.Is, want, how = nil, herdr.StateRunning, "ENDED DRAINING", "true 0"
			case "retired": // its container is proved removed
				if want, how = "RETIRED DRAINING", "true 0"; r.save(ctx, r.attempt, "RETIRED", saved.Said{}) != nil {
					t.Error("not retired")
				}
			}
			r.look(t)
			l := r.want(t, looks+", at "+now, 3+i, want)
			if l.Exit != nil {
				l.PaneLost = fmt.Sprint(l.Exit.Gone, l.Exit.Code)
			}
			if l.PaneLost != how {
				t.Errorf("%s, at %s: %s, want %s", looks, now, l.PaneLost, how)
			}
		}
	}
}

// The container keeps its ID, but not its settings. It isn't gone, and it isn't trusted if nobody saw it run before.
func TestAContainerWithOtherSettings(t *testing.T) {
	r := begin(t)
	for i, ran := range []bool{false, true} {
		n, want := 3+i, []string{unknown, unknown}
		if r.launch(t, n); ran {
			want = []string{running, "ENDED DRAINING"}
			r.look(t)
		}
		r.restart(r.Given)
		c := &r.world.Containers[0]
		c.HostConfig["Memory"] = 1
		r.look(t)
		r.want(t, "it runs", n, want[0])
		c.State, c.Finished, c.Code = launcher.Ended, start.Add(time.Minute), 3
		r.look(t)
		if l := r.want(t, "it has ended", n, want[1]); ran && (l.Exit.Gone || l.Exit.Code != 3) {
			t.Errorf("%+v", l.Exit)
		}
		r.world.Containers = nil
		r.look(t)
	}
}

// What nobody knew is saved once it is seen.
func TestAfterAnUnknownLaunch(t *testing.T) {
	r := begin(t)
	r.world.Lose, r.world.Still = "pane", true
	for i, c := range []struct {
		is   launcher.State
		want string
	}{{launcher.Running, running}, {launcher.Ended, "ENDED DRAINING"}} {
		if err := r.Launch(ctx, r.plan(t, 3+i)); !errors.Is(err, lost) {
			t.Error(err)
		}
		r.look(t)
		r.want(t, "not started yet", 3+i, unknown)
		r.world.Containers[i].State, r.world.Containers[i].Started, r.world.Containers[i].Code = c.is, seen, 3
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
		r.world.Lose = "create"
		if err := r.Launch(ctx, r.plan(t, n)); !errors.Is(err, lost) {
			t.Error(err)
		}
		late := r.world.Containers
		r.world.Containers = nil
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
			r.world.Containers = append(slices.Clone(late[:i]), other)
			r.look(t)
			r.want(t, "one with "+what, n, "CREATE_ARMED ADMITTED")
		}
		late[i].State, late[i].Started = launcher.Running, seen // whoever started it: no step allowed that
		r.world.Containers, r.world.Calls = append([]launcher.Container{user}, late...), nil
		if r.look(t); !strings.Contains(r.Stopped(), attempttest.Container(r.attempt)) {
			t.Error("started before its ID was saved, and no step allowed it")
		}
		r.look(t)
		r.world.Containers = late
		if r.look(t); r.Stopped() == "" {
			t.Error("started, and no step allowed it")
		}
		late[i].State = launcher.NeverStarted
		if r.look(t); r.Stopped() != "" {
			t.Error("it stops others:", r.Stopped())
		}
		if l := r.want(t, "it is there", n, "CREATE_OBSERVED ADMITTED"); l.Container != attempttest.Container(r.attempt) || l.User != int64(20001+i) || strings.Contains(strings.Join(r.world.Calls, " "), "permit") {
			t.Errorf("%+v after %q", l, r.world.Calls)
		}
	}
}

// A start that got every reply has some time to be seen, and what comes later is still seen.
func TestALateStart(t *testing.T) {
	r := begin(t)
	r.world.Still = true
	r.launch(t, 3)
	for _, c := range []struct {
		after time.Duration
		want  string
	}{{0, "START_ARMED ADMITTED"}, {time.Minute - 1, "START_ARMED ADMITTED"}, {time.Minute, unknown}} {
		r.now = start.Add(c.after)
		r.look(t)
		r.want(t, "after "+c.after.String(), 3, c.want)
	}
	r.world.Containers[0].State, r.world.Containers[0].Started = launcher.Running, seen
	r.look(t)
	r.want(t, "it came", 3, running)
}

// While an attempt is launched, a look saves nothing of it that the launch saves, and a second launch changes nothing.
func TestALookDuringALaunch(t *testing.T) {
	r, inside := begin(t), false
	want := map[string]string{"make": "CLAIMED ADMITTED", "create": "CREATE_ARMED ADMITTED", "made": "CREATE_ARMED ADMITTED", "permit": "START_ARMED ADMITTED", "pane": "START_ARMED ADMITTED", "shown": running}
	r.world.At = func(now string) {
		if inside {
			return
		}
		inside, r.now = true, r.now.Add(time.Hour) // it takes longer than Settle
		if err := r.Launch(ctx, r.plan(t, 3)); err == nil || !strings.Contains(err.Error(), "goes on already") {
			t.Errorf("a second launch at %s: %v", now, err)
		}
		r.look(t)
		r.want(t, now, 3, want[now])
		if spent, err := r.Spent(ctx); err != nil || spent != nil || r.Stopped() != "" {
			t.Errorf("spent at %s: %q %v, stopped: %q", now, spent, err, r.Stopped())
		}
		inside = false
	}
	r.launch(t, 3)
	r.world.At = func(now string) { // a whole launch, just after the containers were listed
		if now == "listed" {
			r.world.At = nil
			r.launch(t, 4)
		}
	}
	r.look(t)
	r.want(t, "launched after the list", 4, "START_ARMED ADMITTED")
	r.look(t)
	r.want(t, "the next look", 4, running)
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
	if free(&k.r.looking) || free(&k.r.mu) {
		k.t.Error("another look, or the end of a launch, is let in")
	}
	return k.Keeper.Launches(ctx)
}

func TestALookGoesOnAlone(t *testing.T) {
	r := begin(t)
	r.Keeper = locked{r.keeper, r, t}
	r.world.At = func(string) {
		if free(&r.looking) {
			t.Error("another look is let in")
		}
	}
	r.look(t)
	r.Keeper, r.world.At = r.keeper, func(string) { // a whole launch, just before the containers are listed
		r.world.At = nil
		r.launch(t, 3)
	}
	r.look(t)
	r.want(t, "launched during the look", 3, running)
	r.Keeper = unread{r.keeper}
	_, err := r.Spent(ctx)
	if err2 := r.Look(ctx); !errors.Is(err, lost) || !errors.Is(err2, lost) {
		t.Error(err, err2)
	}
}

// What can't be saved for one attempt keeps nothing from the others.
func TestOneThatCannotBeSaved(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.launch(t, 4)
	r.world.Containers[0].State = launcher.Ended
	answered := r.keeper.Received(attempttest.ID("att", 3))
	r.look(t)
	r.look(t)
	r.want(t, "a message waits", 3, running)
	r.want(t, "another one", 4, running)
	answered()
	r.look(t)
	r.want(t, "it was answered", 3, "ENDED DRAINING")
	r.launch(t, 5)
	r.Keeper, r.world.Panes = stopping{r.keeper, r.db, "SEEN_RUNNING", "refused"}, nil
	if err := r.Look(ctx); err == nil || err.Error() != store.ErrStep.Error() {
		t.Error("a step was tried after one that was not saved:", err)
	}
}

// Of a closed attempt a look saves no end, and it goes on. After its launch is retired nothing is saved, and a container
// of it that is there again stops every launch.
func TestALookAtAClosedAttempt(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.look(t)
	_, err := r.keeper.Cancel(ctx, r.command(r.attempt), r.attempt, "why")
	if err != nil {
		t.Fatal(err)
	}
	closed := r.attempt
	r.launch(t, 4) // each look goes on to this one
	there := slices.Clone(r.world.Containers)
	r.world.Containers = there[1:]
	r.look(t)
	r.want(t, "gone while it is closed", 3, "SEEN_RUNNING DRAINING")
	r.want(t, "beside it", 4, running)
	if _, err := r.keeper.End(ctx, r.command(closed), closed, there[0].ID); err != nil {
		t.Fatal(err)
	}
	r.world.Is = herdr.StateLost
	r.look(t)
	r.want(t, "beside its end", 4, "PANE_LOST RUNNING")
	r.want(t, "after its end", 3, "RETIRED TERMINATED")
	if r.Stopped() != "" {
		t.Error(r.Stopped())
	}
	r.Keeper = stopping{r.keeper, r.db, "CREATE_ARMED", "refused"} // the next one is retired before a create was asked for
	err = r.Launch(ctx, r.plan(t, 5))
	_, err2 := r.keeper.Cancel(ctx, r.command(r.attempt), r.attempt, "why")
	_, err3 := r.keeper.End(ctx, r.command(r.attempt), r.attempt, "")
	if r.Keeper = r.keeper; err == nil || err2 != nil || err3 != nil {
		t.Fatal(err, err2, err3)
	}
	r.world.Containers, there[1].State = there, launcher.Ended
	if r.look(t); !strings.Contains(r.Stopped(), there[0].ID) {
		t.Error("a retired attempt's container is there again, and launches go on")
	}
	r.want(t, "beside a stray", 4, "ENDED DRAINING")
}
