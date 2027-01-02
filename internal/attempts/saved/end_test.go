package saved

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// does takes an action on attempt n as a command of its own. about is the step it stopped at, or the container.
func (r *rig) does(n int, what, about string) error {
	steps++
	c, attempt := command(steps), tid("att", n)
	a, err := map[string]func() (publication.Answer, error){
		"cancel":    func() (publication.Answer, error) { return r.Cancel(ctx, c, attempt, "why") },
		"close":     func() (publication.Answer, error) { return r.Close(ctx, c, attempt, about) },
		"end":       func() (publication.Answer, error) { return r.End(ctx, c, attempt, about) },
		"leave":     func() (publication.Answer, error) { return r.EndLeaving(ctx, c, attempt, about, left) },
		"release":   func() (publication.Answer, error) { return r.Release(ctx, c, attempt) },
		"interrupt": func() (publication.Answer, error) { return r.Interrupt(ctx, c, attempt) },
	}[what]()
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("%+v", a)
	}
	return err
}

// left is what "leave" saves.
var left *Left

var running = append(started[:3:3], "SEEN_RUNNING")

func TestHowAnAttemptEnds(t *testing.T) {
	defer func(was int64) { exit.Code = was }(exit.Code)
	for name, c := range map[string]struct {
		steps  []string
		accept bool
		how    string // what closes it
		result string
	}{
		"claimed only":              {nil, false, "close", "INTERRUPTED"},
		"an unknown create":         {started[:1], false, "close", "INTERRUPTED"},
		"never started":             {started[:2], false, "close", "INTERRUPTED"},
		"unknown":                   {append(started[:3:3], "LAUNCH_UNKNOWN"), false, "close", "INTERRUPTED"},
		"a lost pane":               {append(running[:4:4], "PANE_LOST"), false, "close", "INTERRUPTED"},
		"a lost pane, and a result": {append(running[:4:4], "PANE_LOST"), true, "close", "COMPLETED"},
		"it exited":                 {append(running[:4:4], "ENDED"), false, "", "FAILED"},
		"it exited with 0":          {append(running[:4:4], "PANE_KNOWN", "ENDED"), false, "", "FAILED"},
		"cancelled at its start":    {started, false, "cancel", "CANCELLED"},
		"cancelled while it ran":    {running, false, "cancel", "CANCELLED"},
		"cancelled after it exited": {append(running[:4:4], "ENDED"), false, "cancel", "CANCELLED"},
		"cancelled with a result":   {running, true, "cancel", "COMPLETED"},
	} {
		r := admitted(t)
		does := func(what, about string, want error) { // one write, or none if it's refused
			t.Helper()
			before := r.sequence(t)
			if err := r.does(3, what, about); !errors.Is(err, want) || (r.sequence(t) == before) != (want != nil) {
				t.Errorf("%s: %s %q at %s: %v, want %v", name, what, about, r.at(t, 3), err, want)
			}
		}
		claims := func(want error) { // for the same Work Item, and with the same user
			t.Helper()
			if _, err := r.claim(t, 24, Users{20001, 20001}); !errors.Is(err, want) {
				t.Errorf("%s: claimed at %s: %v, want %v", name, r.at(t, 3), err, want)
			}
		}
		secret, err := r.claim(t, 3, range5)
		if err != nil {
			t.Fatal(err)
		}
		result := func(command int, want attempts.Outcome) {
			t.Helper()
			raw := bytes.ReplaceAll(r.message(t, command, `1`), []byte(tid("att", 1)), []byte(tid("att", 3)))
			if reply, _, err := r.Accept(ctx, tid("att", 3), secret, raw, true, 0); err != nil || reply.Outcome != want {
				t.Errorf("%s: its result %d: %+v %v", name, command, reply, err)
			}
		}
		container, last := said(3, "START_ARMED").Container, append([]string{"CLAIMED"}, c.steps...)[len(c.steps)]
		removed := ""
		for i, step := range c.steps {
			does("end", removed, ErrOpen)
			exit.Code = int64(len(c.steps) % 2) // "with 0" has one step more
			if r.goes(t, 3, step); i > 1 && step != "LAUNCH_UNKNOWN" && step != "PANE_LOST" {
				does("close", step, store.ErrStep) // it may run
			}
			if i > 0 {
				removed = container
			}
		}
		if c.accept {
			result(30, attempts.Released)
		}
		for _, step := range slices.DeleteFunc([]string{"CLAIMED", "CREATE_ARMED", "CREATE_OBSERVED", "LAUNCH_UNKNOWN", "PANE_LOST", "SEEN_RUNNING", "ENDED"}, func(s string) bool { return s == last && s != "ENDED" }) {
			does("close", step, store.ErrStep)
		}
		does("release", "", store.ErrStep)
		if c.how != "" {
			does(c.how, last, nil)
			does(c.how, last, ErrClosed)
		}
		if len(c.steps) > 2 && last != "ENDED" && !errors.Is(r.step(3, "ENDED", says["ENDED"]), ErrClosed) {
			t.Errorf("%s: an exit that the cleanup made isn't refused", name)
		}
		result(31, attempts.Rejected)
		does("end", map[string]string{"": container}[removed], store.ErrStep)
		claims(ErrHeld)
		left = &Left{Unread: "x", Uncommitted: new(bool)}
		if err := r.does(3, "leave", removed); err == nil {
			t.Error("nobody can say, and it is clean")
		}
		left = &Left{Commit: strings.Repeat("d", 40), Uncommitted: new(bool)}
		does("leave", removed, nil)
		claims(ErrNoUser)
		if last == "CREATE_ARMED" { // that create may still finish
			does("release", "", store.ErrStep)
			does("end", "", store.ErrStep)
			r.goes(t, 3, "CREATE_OBSERVED")
			does("end", "", store.ErrStep)
			left = &Left{Unread: "another folder"} // the next attempt may have it by now
			does("leave", container, nil)
			removed = container
		}
		if got := r.at(t, 3); got != "RETIRED TERMINATED" || !strings.Contains(r.raw(t, 3), `"terminal_result":"`+c.result+`"`) || !strings.Contains(r.raw(t, 3), `"left":{"commit":"`+strings.Repeat("d", 40)+`","uncommitted":false}`) {
			t.Errorf("%s: %s, %s", name, got, r.raw(t, 3))
		}
		does("end", removed, store.ErrStep)
		does("cancel", "", ErrClosed)
		claims(ErrNoUser)
		does("release", "", nil)
		does("release", "", store.ErrStep)
		does("end", removed, store.ErrStep)
		claims(nil)
	}
}

// A claim reads only the launches that may still hold something. 2,000 released ones have no records here, so reading
// one of them is an error.
func TestAHistoryDoesNotSlowAClaim(t *testing.T) {
	r := admitted(t)
	r.goes(t, 3)
	if r.does(3, "close", "CLAIMED") != nil || r.does(3, "end", "") != nil {
		t.Fatal("it doesn't end")
	}
	claim := func(n int, launches string) {
		began := time.Now()
		r.goes(t, n)
		t.Logf("a claim with %s released launches took %v", launches, time.Since(began))
		if l, _, err := r.Launch(ctx, tid("att", n)); err != nil || l.User != int64(20001+n-3) { // 20001 is still held
			t.Errorf("with %s released launches: %+v %v", launches, l, err)
		}
	}
	claim(4, "no")
	r.changed(t, "many", `WITH RECURSIVE n (i) AS (SELECT 1000 UNION ALL SELECT i + 1 FROM n WHERE i < 2999)
		INSERT INTO attempt_launch SELECT printf('lch_%032x', i), 3, printf('att_%032x', i), 'RELEASED', 20003, printf('%064x', i) FROM n`)
	_ = r.db.Store.Close()
	r = open(t, r.db.Dir, "many")
	claim(5, "2,000")
}

// raw is attempt n's record.
func (r *rig) raw(t *testing.T, n int) (s string) {
	t.Helper()
	if err := r.Published.Read(func(v *store.View) error { b, _, err := v.Record(ctx, tid("att", n)); s = string(b); return err }); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWhatHoldsAnEnd(t *testing.T) {
	r := admitted(t)
	check := func(name string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	r.goes(t, 3)
	check("the create", r.step(3, "CREATE_ARMED", Said{Create: create, Keeps: []string{"work/i1"}}), nil)
	judged := r.Received(tid("att", 3))
	check("a message is judged", r.does(3, "close", "CREATE_ARMED"), ErrWaiting)
	judged()
	r.Generation = 6
	for _, what := range []string{"cancel", "close", "end", "release"} {
		check(what+" by an earlier generation", r.does(3, what, "CREATE_ARMED"), ErrGeneration)
	}
	r.Generation = 8
	check("a cancel by a later one", r.does(3, "cancel", ""), nil)
	check("a claimed one, as if it weren't", r.does(3, "close", ""), store.ErrStep)
	check("a container that comes late", r.step(3, "CREATE_OBSERVED", said(3, "CREATE_OBSERVED")), nil)
	r.Generation = 7
	check("a start", r.step(3, "START_ARMED", Said{}), ErrClosed)
	check("the end", r.does(3, "end", said(3, "START_ARMED").Container), nil)
	check("the release, with a folder that was given back", r.does(3, "release", ""), nil)

	// Attempt 4 was never claimed, and there is no attempt 99.
	check("an open one", r.does(4, "end", ""), ErrOpen)
	check("a step where it isn't", r.does(4, "close", "CLAIMED"), store.ErrStep)
	check("one that nobody claimed", r.does(9, "close", ""), nil)
	check("its end", r.does(9, "end", ""), nil)
	check("a cancel", r.does(4, "cancel", ""), nil)
	check("its end", r.does(4, "end", ""), nil)
	check("its second end", r.does(4, "end", ""), store.ErrStep)
	check("its user", r.does(4, "release", ""), store.ErrStep)

	r.goes(t, 5, running...)
	check("it is gone", r.step(5, "ENDED", Said{Exit: &Exit{Gone: true}}), nil)
	check("the end of what is gone", r.does(5, "end", said(5, "START_ARMED").Container), nil)
	if never, gone := r.raw(t, 4), r.raw(t, 5); !strings.Contains(never, `"reason":"why"`) || !strings.Contains(never, `"CANCELLED"`) || !strings.Contains(gone, `"INTERRUPTED"`) || strings.Contains(never+gone, `"left"`) || r.does(99, "cancel", "") == nil {
		t.Error("two ends, or the cancel of no attempt:", never, gone)
	}
	// The same command again, and with something else.
	r.goes(t, 7)
	for i, c := range []struct {
		act      func(context.Context, store.Command, string, string) (publication.Answer, error)
		one, two string
	}{{r.Close, "CLAIMED", "CREATE_ARMED"}, {r.Cancel, "one", "two"}, {r.End, "", said(7, "START_ARMED").Container}} {
		for j, want := range []error{nil, nil, publication.ErrConflict, publication.ErrConflict} {
			_, err := c.act(ctx, command(90+i), tid("att", 7+j/3), []string{c.one, c.one, c.two, c.one}[j])
			check(fmt.Sprint("command ", 90+i, ", time ", j), err, want)
		}
	}

	// A result that can't be read may be one.
	r.goes(t, 8)
	check("another cancel", r.does(8, "cancel", ""), nil)
	r.changed(t, "cut", "UPDATE record_content SET bytes = x'78' WHERE kind = 'attempt_binding'")
	_ = r.db.Store.Close()
	r = open(t, r.db.Dir, "cut")
	before := r.sequence(t)
	if err := r.does(8, "end", ""); err == nil || !strings.Contains(err.Error(), "the binding of "+tid("att", 8)) || r.sequence(t) != before {
		t.Error("the end without a binding:", err)
	}
}

// Attempts can be stopped and cleaned up on a full storage, and nothing begins there.
func TestAFullStorageHoldsNoAttempt(t *testing.T) {
	defer func(was int64) { exit.Code = was }(exit.Code)
	r := admitted(t)
	secret, err := r.claim(t, 3, range5)
	if err != nil {
		t.Fatal(err)
	}
	r.goes(t, 3, running...)
	r.goes(t, 4, running...)
	r.goes(t, 5, "CREATE_ARMED") // its reply is lost
	r.db.Port.Full.Store(true)
	before := r.sequence(t)
	raw := bytes.ReplaceAll(r.message(t, 30, `1`), []byte(tid("att", 1)), []byte(tid("att", 3)))
	accept := func() (attempts.Outcome, error) {
		reply, _, err := r.Accept(ctx, tid("att", 3), secret, raw, true, 0)
		return reply.Outcome, err
	}
	if got, err := accept(); !errors.Is(err, publication.ErrStorageFull) || got != "" {
		t.Error("a result without room:", got, err)
	}
	if _, err := r.claim(t, 6, range5); !errors.Is(err, publication.ErrStorageFull) {
		t.Error("a launch without room:", err)
	}
	if taken, err := r.Taken(ctx, tid("att", 3)); r.sequence(t) != before || taken != "" || err != nil {
		t.Error("it is saved:", taken, err)
	}
	r.goes(t, 4, "ENDED") // by itself
	ends := func(n int, how ...string) {
		t.Helper()
		for _, what := range append(how, "end", "release") {
			if err := r.does(n, what, said(n, "START_ARMED").Container); err != nil {
				t.Errorf("%s %d: %v", what, n, err)
			}
		}
	}
	ends(4)
	if err := r.does(5, "cancel", ""); err != nil {
		t.Error(err)
	}
	r.goes(t, 5, "CREATE_OBSERVED")
	ends(5)
	r.db.Port.Full.Store(false)
	for range 2 {
		if got, err := accept(); err != nil || got != attempts.Released {
			t.Error("there is room again:", got, err)
		}
	}
	r.goes(t, 7, running...)
	r.db.Port.Full.Store(true)
	ends(7, "cancel")
	for n, want := range map[int]string{4: "FAILED", 5: "CANCELLED", 7: "CANCELLED"} {
		if !strings.Contains(r.raw(t, n), `"terminal_result":"`+want+`"`) {
			t.Errorf("%d: %s", n, r.raw(t, n))
		}
	}
}

func TestSeen(t *testing.T) {
	r := admitted(t)
	see := func(id, want string) {
		t.Helper()
		s, found, err := r.Seen(ctx, id)
		if got := fmt.Sprintf("%t %s %s %s %s %s %s", found, s.Role, s.State, s.Step, s.Cancelled, s.Result, s.WorkItem); err != nil || strings.TrimRight(got, " ") != want {
			t.Errorf("%s: %q, want %q, %v", id, got, want, err)
		}
	}
	item := " " + tid("wi", 3)
	see(tid("att", 3), "true IMPLEMENTER ADMITTED   "+item)
	see(tid("wi", 1), "false") // another kind of record
	see(tid("att", 99), "false")
	r.goes(t, 3, running...)
	see(tid("att", 3), "true IMPLEMENTER RUNNING SEEN_RUNNING  "+item)
	if err := r.does(3, "cancel", ""); err != nil {
		t.Fatal(err)
	}
	see(tid("att", 3), "true IMPLEMENTER DRAINING SEEN_RUNNING why "+item)
	if err := r.does(3, "end", said(3, "START_ARMED").Container); err != nil {
		t.Fatal(err)
	}
	see(tid("att", 3), "true IMPLEMENTER TERMINATED RETIRED why CANCELLED"+item)
}

// An attempt that can't go on is closed once, by nobody's word, and after what it sent was judged.
func TestInterrupt(t *testing.T) {
	r := admitted(t)
	r.goes(t, 3, running...)
	judged := r.Received(tid("att", 3))
	if err := r.does(3, "interrupt", ""); !errors.Is(err, ErrWaiting) || !strings.Contains(r.raw(t, 3), `"RUNNING"`) {
		t.Error("a message is judged: ", err, r.raw(t, 3))
	}
	judged()
	for n := 3; n <= 4; n++ { // attempt 4 was never claimed
		if err := r.does(n, "interrupt", ""); err != nil || !strings.Contains(r.raw(t, n), `"DRAINING"`) || strings.Contains(r.raw(t, n), "cancel") {
			t.Error(err, r.raw(t, n))
		}
		if err := r.does(n, "interrupt", ""); !errors.Is(err, ErrClosed) {
			t.Error("twice: ", err)
		}
	}
	if err := r.does(3, "end", said(3, "START_ARMED").Container); err != nil || !strings.Contains(r.raw(t, 3), `"INTERRUPTED"`) {
		t.Error(err, r.raw(t, 3))
	}
}
