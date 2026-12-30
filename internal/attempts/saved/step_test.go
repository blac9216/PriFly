package saved

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	east   = time.FixedZone("east", 3600)
	ran    = start.Add(time.Second).In(east)
	pane   = &Pane{Server: Process{7, "boot 1"}, Pane: "w1:p1", Terminal: "t1", Process: Process{70, "boot 2"}, Argv: []string{"attach"}}
	exit   = &Exit{Finished: start.Add(time.Minute).In(east), Code: 137}
	create = &Create{Name: "prifly-1", Labels: []string{"attempt=1"}, Settings: strings.Repeat("a", 64)}
	// says is what each step has to say.
	says = map[string]Said{"CREATE_ARMED": {Create: create}, "LAUNCH_UNKNOWN": {Unknown: "no answer"},
		"SEEN_RUNNING": {Started: ran}, "PANE_KNOWN": {Pane: pane}, "PANE_LOST": {PaneLost: "LOST"}, "ENDED": {Started: ran, Exit: exit}}
	steps   = 200 // the last command
	started = []string{"CREATE_ARMED", "CREATE_OBSERVED", "START_ARMED"}
)

func said(n int, step string) Said {
	if step == "CREATE_OBSERVED" || step == "START_ARMED" {
		return Said{Container: fmt.Sprintf("%064x", n)}
	}
	return says[step]
}

// step saves a step of attempt n as a command of its own.
func (r *rig) step(n int, step string, said Said) error {
	steps++
	a, err := r.Step(ctx, command(steps), tid("att", n), step, said)
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("%+v", a)
	}
	return err
}

// goes claims attempt n and saves the steps, as they have to be.
func (r *rig) goes(t *testing.T, n int, steps ...string) {
	t.Helper()
	if _, found, _ := r.Launch(ctx, tid("att", n)); !found {
		if _, err := r.claim(t, n, range5); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range steps {
		if err := r.step(n, s, said(n, s)); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// at is the last step of attempt n, and the attempt's own state.
func (r *rig) at(t *testing.T, n int) (s string) {
	t.Helper()
	if err := r.Published.Read(func(v *store.View) error {
		l, _, err := launched(ctx, v, tid("att", n))
		a, err2 := look(ctx, v, tid("att", n))
		s = l.Step + " " + a.State
		return errors.Join(err, err2)
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAnAttemptBecomesOnlyWhatWasSeen(t *testing.T) {
	r := admitted(t)
	read := func() (rec map[string]any) {
		_ = r.Published.Read(func(v *store.View) error {
			raw, _, _ := v.Record(ctx, tid("att", 3))
			rec, _ = members(raw)
			return nil
		})
		delete(rec, "provenance")
		return rec
	}
	whole := read()
	for n, way := range [][]string{
		{"SEEN_RUNNING RUNNING", "PANE_KNOWN RUNNING", "PANE_LOST RUNNING", "ENDED DRAINING"},
		{"LAUNCH_UNKNOWN ADMITTED", "SEEN_RUNNING RUNNING", "ENDED DRAINING"},
		{"LAUNCH_UNKNOWN ADMITTED", "ENDED DRAINING"},
		{"ENDED DRAINING"},
	} {
		for _, want := range append([]string{"CREATE_ARMED ADMITTED", "CREATE_OBSERVED ADMITTED", "START_ARMED ADMITTED"}, way...) {
			step, _, _ := strings.Cut(want, " ")
			r.goes(t, n+3, step)
			if got := r.at(t, n+3); got != want {
				t.Fatalf("%s, want %s", got, want)
			}
		}
	}
	if whole["state"], whole["revision"] = "DRAINING", 3; digest(read()) != digest(whole) {
		t.Errorf("%v\nwant %v", read(), whole)
	}
	var events [][]byte
	_ = r.Published.Read(func(v *store.View) (err error) { events, err = v.Events(ctx, v.Sequence()-1, 9); return err })
	if all := string(bytes.Join(events, nil)); len(events) != 2 || !strings.Contains(all, `"attempt_launch.ended"`) || !strings.Contains(all, `"worker_attempt.draining"`) {
		t.Errorf("%s", all)
	}
}

func TestARefusedStepSavesNothing(t *testing.T) {
	r := admitted(t)
	refuse := func(name, step string, said Said, want error) {
		t.Helper()
		before := r.sequence(t)
		if err := r.step(3, step, said); err == nil || want != nil && !errors.Is(err, want) || want == nil && !strings.Contains(err.Error(), "jsonschema") {
			t.Errorf("%s: %v", name, err)
		}
		if r.sequence(t) != before {
			t.Errorf("%s left a trace", name)
		}
	}
	refuse("a step before the claim", "CREATE_ARMED", says["CREATE_ARMED"], store.ErrStep)
	r.goes(t, 3)
	refuse("a step too far", "CREATE_OBSERVED", Said{Create: create, Container: said(3, "START_ARMED").Container}, store.ErrStep)
	refuse("the claim again", "CLAIMED", Said{}, nil)
	refuse("no such step", "STARTED", says["CREATE_ARMED"], nil)
	for _, r.Generation = range []int64{6, 8} {
		refuse(fmt.Sprint("a create armed by generation ", r.Generation), "CREATE_ARMED", says["CREATE_ARMED"], ErrGeneration)
	}
	r.Generation = 7
	r.goes(t, 3, "CREATE_ARMED")
	refuse("the same step again", "CREATE_ARMED", says["CREATE_ARMED"], store.ErrStep)
	r.Generation = 8 // may say what it saw
	r.goes(t, 3, "CREATE_OBSERVED")
	refuse("a start armed by a later generation", "START_ARMED", Said{}, ErrGeneration)
	r.Generation = 7
	refuse("another container", "START_ARMED", Said{Container: strings.Repeat("c", 64)}, store.ErrBound)
	r.goes(t, 3, "START_ARMED")
	refuse("an end with no start time", "ENDED", Said{Exit: exit}, nil)
	refuse("a pane with no program", "SEEN_RUNNING", Said{Started: ran, Pane: &Pane{Server: pane.Server, Pane: "p", Terminal: "t", Process: pane.Process}}, nil)
	refuse("gone, and never seen", "ENDED", Said{Exit: &Exit{Gone: true}}, nil)
	refuse("gone, and never seen, with a start time", "ENDED", Said{Started: ran, Exit: &Exit{Gone: true}}, store.ErrStep)
	r.Generation = 6
	refuse("what an older generation saw", "SEEN_RUNNING", says["SEEN_RUNNING"], ErrGeneration)
	r.Generation = 8
	r.goes(t, 3, "SEEN_RUNNING")
	refuse("another start time", "ENDED", Said{Started: ran.Add(1), Exit: exit}, store.ErrBound)
	gone := &Exit{Gone: true}
	if err := r.step(3, "ENDED", Said{Exit: gone}); err != nil {
		t.Fatal(err)
	}
	// The same command again gives the first answer, and nothing else can use it.
	again := func(n int, step string, e *Exit) error {
		_, err := r.Step(ctx, command(steps), tid("att", n), step, Said{Exit: e})
		return err
	}
	for i, err := range []error{again(3, "ENDED", gone), again(4, "ENDED", gone), again(3, "PANE_LOST", gone), again(3, "ENDED", exit)} {
		if i == 0 && err != nil || i > 0 && !errors.Is(err, publication.ErrConflict) {
			t.Errorf("request %d under the same command: %v", i, err)
		}
	}
}

// The first look finds no usable pane, and the next step says why.
func TestNoPaneCanBeLost(t *testing.T) {
	r := admitted(t)
	for n, why := range []string{"ABSENT", "LOST", "ENDED"} {
		r.goes(t, n+3, started...)
		if err := r.step(n+3, "SEEN_RUNNING", Said{Started: ran, Pane: &Pane{None: true}}); err != nil {
			t.Fatal(err)
		}
		if err := r.step(n+3, "PANE_KNOWN", Said{Pane: pane}); !errors.Is(err, store.ErrStep) {
			t.Errorf("a pane is known after there was none: %v", err)
		}
		if err := r.step(n+3, "PANE_LOST", Said{PaneLost: why}); err != nil {
			t.Fatal(err)
		}
		if l, _, err := r.Launch(ctx, tid("att", n+3)); err != nil || l.Pane == nil || !l.Pane.None || l.PaneLost != why {
			t.Errorf("%+v %v", l, err)
		}
	}
}

// An attempt keeps its Linux user whatever became of it, and its launch reads back as it was said.
func TestALaunchReadsBackAsItWasSaid(t *testing.T) {
	r := admitted(t)
	for n, c := range []struct {
		way  string
		want Said
	}{
		{"LAUNCH_UNKNOWN", Said{Unknown: "no answer"}},
		{"SEEN_RUNNING", Said{Started: ran}},
		{"LAUNCH_UNKNOWN SEEN_RUNNING PANE_LOST ENDED", Said{Unknown: "no answer", Started: ran, Pane: pane, PaneLost: "LOST", Exit: exit}},
		{"SEEN_RUNNING ENDED", Said{Started: ran, Pane: &Pane{None: true}, Exit: &Exit{Gone: true}}},
		{"ENDED", Said{Started: ran, Exit: exit}},
	} {
		r.goes(t, n+3, started...)
		way := strings.Fields(c.way)
		for _, step := range way {
			if err := r.step(n+3, step, map[string]Said{"LAUNCH_UNKNOWN": {Unknown: c.want.Unknown}, "SEEN_RUNNING": {Started: ran, Pane: c.want.Pane},
				"PANE_LOST": {PaneLost: c.want.PaneLost}, "ENDED": {Started: ran, Exit: c.want.Exit}}[step]); err != nil {
				t.Fatal(step, err)
			}
		}
		c.want.Create, c.want.Container, c.want.Started = create, said(n+3, "START_ARMED").Container, c.want.Started.UTC()
		if l, _, err := r.Launch(ctx, tid("att", n+3)); err != nil || digest(l.Said) != digest(c.want) || l.Revision != int64(4+len(way)) || l.User != int64(20001+n) || l.Generation != 7 {
			t.Errorf("%+v %v\nwant %+v", l, err, c.want)
		}
	}
	if _, err := r.claim(t, 8, range5); !errors.Is(err, ErrNoUser) {
		t.Errorf("a sixth claim: %v", err)
	}
}

// A step stands on records that are whole.
func TestADamagedRecordStopsAStep(t *testing.T) {
	for _, kind := range []string{"attempt_launch", "worker_attempt"} {
		r := admitted(t)
		r.goes(t, 3, started...)
		r.changed(t, "cut", "UPDATE record_content SET bytes = x'78' WHERE kind = '"+kind+"'")
		_ = r.db.Store.Close()
		r = open(t, r.db.Dir, "cut")
		before := r.sequence(t)
		if err := r.step(3, "SEEN_RUNNING", says["SEEN_RUNNING"]); err == nil || !strings.Contains(err.Error(), tid("att", 3)) {
			t.Errorf("%s: %v", kind, err)
		}
		if err := r.does(3, "end", ""); err == nil || !strings.Contains(err.Error(), tid("att", 3)) {
			t.Errorf("%s, at the end: %v", kind, err)
		}
		if _, err := r.Launches(ctx); err == nil || !strings.Contains(err.Error(), tid("att", 3)) {
			t.Errorf("%s, among all launches: %v", kind, err)
		}
		if _, err := r.claim(t, 4, range5); err == nil || kind == "attempt_launch" && !strings.Contains(err.Error(), tid("att", 3)) || r.sequence(t) != before {
			t.Errorf("%s, for another claim: %v", kind, err)
		}
	}
}

// Nothing is created or started for a closed attempt, but what is seen of its container is saved, and it stays closed.
func TestAClosedAttemptIsNeverArmed(t *testing.T) {
	way := append(slices.Clone(started), "SEEN_RUNNING", "ENDED")
	r, n := admitted(t), 2
	for name, closed := range map[string]map[string]any{"DRAINING": {"state": "DRAINING"}, "TERMINATED": {"state": "TERMINATED", "terminal_result": "CANCELLED"},
		"superseded": {"superseded_by": ref{"worker_attempt", tid("att", 2)}},
		"cancelled":  {"cancellation": map[string]any{"command": ref{"command_result", tid("cmd", 1)}, "reason": "enough"}}} {
		for last := range 4 { // how many steps it had taken
			n++
			if _, err := r.claim(t, n, Users{1, 99}); err != nil {
				t.Fatal(err)
			}
			r.goes(t, n, way[:last]...)
			steps++
			c := command(steps)
			c.Type, c.TypeVersion = StepType, 1
			if _, err := r.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
				a, err := next(ctx, v, tid("att", n))
				if err != nil {
					return store.Write{}, err
				}
				maps.Copy(a, closed)
				return written(nil, change{"worker_attempt.closed", a})
			}); err != nil {
				t.Fatal(err)
			}
			for _, step := range way[last:] {
				before, err := r.sequence(t), r.step(n, step, said(n, step))
				if strings.HasSuffix(step, "_ARMED") {
					if !errors.Is(err, ErrClosed) || r.sequence(t) != before {
						t.Errorf("%s: %s after %d steps: %v", name, step, last, err)
					}
					break
				}
				if step == "ENDED" && closed["state"] != nil { // its cleanup may have stopped it
					if !errors.Is(err, ErrClosed) || r.sequence(t) != before {
						t.Errorf("%s: an exit after %d steps: %v", name, last, err)
					}
					break
				}
				want := step + " " + map[string]string{"CREATE_OBSERVED": "ADMITTED", "SEEN_RUNNING": "RUNNING", "ENDED": "DRAINING"}[step]
				if closed["state"] != nil {
					want = step + " " + name
				}
				if got := r.at(t, n); err != nil || got != want {
					t.Errorf("%s: %s, want %s: %v", name, got, want, err)
				}
			}
		}
	}
}

// inLane is a context that calls first when a command begins to wait for the lane.
type inLane struct {
	context.Context
	first func()
}

func (c inLane) Done() <-chan struct{} { c.first(); return c.Context.Done() }

// A result that was received before the container was seen to have ended is judged before the attempt stops running.
func TestAReceivedResultIsJudgedBeforeTheEnd(t *testing.T) {
	r := admitted(t)
	for n, seen := range map[int]bool{3: true, 4: false} {
		secret, err := r.claim(t, n, range5)
		if err != nil {
			t.Fatal(err)
		}
		send := func(command int) attempts.Reply {
			raw := bytes.ReplaceAll(r.message(t, command, `1`), []byte(tid("att", 1)), []byte(tid("att", n)))
			reply, _, err := r.Accept(ctx, tid("att", n), secret, raw, true, 0)
			if err != nil {
				t.Fatal(err)
			}
			return reply
		}
		r.goes(t, n, started...)
		if seen {
			r.goes(t, n, "SEEN_RUNNING")
		}
		answered, other := r.Received(tid("att", n)), r.Received(tid("att", n))
		other()
		other() // counts once
		if err := r.step(n, "ENDED", says["ENDED"]); !errors.Is(err, ErrWaiting) {
			t.Fatal(err)
		}
		if !seen {
			r.goes(t, n, "SEEN_RUNNING")
		}
		if got := r.at(t, n); got != "SEEN_RUNNING RUNNING" {
			t.Fatal(got)
		}
		judged := 0
		r.Now = func() time.Time {
			if r.mu.TryLock() { // else the message was only just noted
				r.mu.Unlock()
				answered() // a result that is being judged counts by itself
				if judged++; !r.waits(tid("att", n)) || r.waits(tid("att", 5)) {
					t.Error("a result that is being judged doesn't count as received")
				}
			}
			return start
		}
		if reply := send(30 + n); reply.Outcome != attempts.Released || judged == 0 {
			t.Fatalf("%+v, judged %d times", reply, judged)
		}
		steps++
		if _, err := r.Step(inLane{ctx, sync.OnceFunc(func() { answered = r.Received(tid("att", n)) })}, command(steps), tid("att", n), "ENDED", says["ENDED"]); !errors.Is(err, ErrWaiting) {
			t.Fatal("a message came while the end waited for the lane:", err)
		}
		answered()
		r.goes(t, n, "ENDED")
		if reply := send(40 + n); reply.Outcome != attempts.Rejected || len(r.received) != 0 {
			t.Fatalf("%+v, still counted: %v", reply, r.received)
		}
	}
}
