package saved

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

var range5 = Users{20001, 20005}

// admitted is a published database whose attempts 3 to 22 are ADMITTED, 23 is cancelled too, and 1 and 2 run.
func admitted(t *testing.T) *rig {
	t.Helper()
	r := begin(t)
	var w store.Write
	for n := 3; n <= 23; n++ {
		rec := fixture(t, "worker_attempt", 0, tid("att", n), map[string]any{"state": "ADMITTED", "terminal_result": nil, "cancellation": nil, "superseded_by": nil, "predecessor": nil,
			"route": map[string]any{"kind": "route", "id": tid("rte", 9)}, "work_item": at("work_item", "wi"), "inputs": []any{}, "outputs": []any{}, "evidence": []any{}})
		if n == 23 {
			rec["cancellation"] = map[string]any{"command": at("command_result", "cmd"), "reason": "test"}
		}
		w.Records = append(w.Records, rec)
		w.Events = append(w.Events, store.Event{ID: newID("evt"), Type: "test.imported", TypeVersion: 1, Subject: store.Ref{Kind: "worker_attempt", ID: tid("att", n), Revision: 1}})
	}
	w.Proofs = w.Needs()
	c := command(2)
	c.Type, c.TypeVersion = BindType, 1
	if a, err := r.Lane.Submit(ctx, c, func(*store.View) (store.Write, error) { return w, nil }); err != nil || a.Disposition != publication.Released {
		t.Fatal(a, err)
	}
	return r
}

// claim claims attempt n as command 100+n.
func (r *rig) claim(t *testing.T, n int, users Users) ([]byte, error) {
	secret, b := attempts.Bind(r.who(t, n), start.Add(time.Hour), attempts.Result)
	a, err := r.Claim(ctx, command(100+n), "work_item", b, users)
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("%+v", a)
	}
	return secret.Bytes(), err
}

func TestOneOfManyClaimsHolds(t *testing.T) {
	r := admitted(t)
	type claimed struct {
		secret []byte
		err    error
	}
	results := make(chan claimed)
	for n := range 20 {
		go func() {
			secret, b := attempts.Bind(r.who(t, 3), start.Add(time.Hour), attempts.Result)
			_, err := r.Claim(ctx, command(10+n), "work_item", b, range5)
			results <- claimed{secret.Bytes(), err}
		}()
	}
	var won [][]byte
	for range 20 {
		if c := <-results; c.err == nil {
			won = append(won, c.secret)
		} else if !errors.Is(c.err, ErrClaimed) {
			t.Error(c.err)
		}
	}
	l, _, err := r.Launch(ctx, tid("att", 3))
	if err != nil || len(won) != 1 || l.User != 20001 || l.Generation != 7 || l.Revision != 1 || l.Step != "CLAIMED" {
		t.Fatalf("%d claims, %+v, %v", len(won), l, err)
	}
	m := bytes.ReplaceAll(r.message(t, 40, `1`), []byte(tid("att", 1)), []byte(tid("att", 3)))
	if reply, _, err := r.Accept(ctx, tid("att", 3), won[0], m, true); err != nil || reply.Outcome != attempts.Released { // its binding was saved with it
		t.Errorf("%+v %v", reply, err)
	}
	files, _ := filepath.Glob(filepath.Join(r.dir, "*"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err != nil || bytes.Contains(b, won[0]) {
			t.Errorf("%s holds the secret (%v)", f, err)
		}
	}
}

func TestWhatIsNotClaimed(t *testing.T) {
	r := admitted(t)
	_, b := attempts.Bind(r.who(t, 3), start.Add(time.Hour), attempts.Result)
	for _, b.Generation = range []int64{6, 8} {
		if _, err := r.Claim(ctx, command(10), "work_item", b, range5); !errors.Is(err, ErrGeneration) {
			t.Errorf("generation %d: %v", b.Generation, err)
		}
	}
	b.Generation = 7
	if _, err := r.Bind(ctx, command(11), "work_item", b); err != nil {
		t.Fatal(err)
	}
	for n, name := range map[int]string{1: "a running attempt", 3: "a bound one", 23: "a cancelled one"} {
		if _, err := r.claim(t, n, range5); !errors.Is(err, ErrClaimed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := r.claim(t, 99, range5); err == nil || errors.Is(err, ErrClaimed) {
		t.Errorf("an attempt that isn't stored: %v", err)
	}
	if _, found, err := r.Launch(ctx, tid("att", 3)); found || err != nil {
		t.Error("a refused claim left a launch", err)
	}
	for _, users := range []Users{{0, 5}, {6, 5}, {1, 4294967295}} {
		if _, err := r.claim(t, 4, users); !errors.Is(err, ErrRange) {
			t.Errorf("the range %v: %v", users, err)
		}
	}
	if _, err := r.claim(t, 5, Users{4294967294, 4294967294}); err != nil {
		t.Errorf("the last user: %v", err)
	}
	_, b = attempts.Bind(r.who(t, 4), start.Add(time.Hour), attempts.Result)
	for range 2 {
		if a, err := r.Claim(ctx, command(12), "work_item", b, range5); err != nil || a.Disposition != publication.Released {
			t.Errorf("the same command: %+v %v", a, err)
		}
	}
	if _, err := r.Claim(ctx, command(12), "work_item", b, Users{1, 2}); !errors.Is(err, publication.ErrConflict) {
		t.Errorf("another range under the same command: %v", err)
	}
	_, b = attempts.Bind(r.who(t, 6), start.Add(time.Hour), attempts.Result)
	if _, err := r.Claim(ctx, command(12), "work_item", b, range5); !errors.Is(err, publication.ErrConflict) {
		t.Errorf("another attempt under the same command: %v", err)
	}
}

// A launch is only read from the record of this attempt's launch.
func TestADamagedLaunchIsRefused(t *testing.T) {
	r := admitted(t)
	if _, err := r.claim(t, 3, range5); err != nil {
		t.Fatal(err)
	}
	for name, sql := range map[string]string{
		"gone":    "DELETE FROM record_content WHERE kind = 'attempt_launch'",
		"cut":     "UPDATE record_content SET bytes = x'78' WHERE kind = 'attempt_launch'",
		"binding": "UPDATE record_content SET bytes = (SELECT bytes FROM record_content WHERE kind = 'attempt_binding' AND instr(bytes, '" + tid("att", 3) + "')) WHERE kind = 'attempt_launch'",
		"moved":   "UPDATE attempt_launch SET worker_attempt_id = '" + tid("att", 5) + "'",
	} {
		n := 3
		if name == "moved" {
			n = 5
		}
		k := &Keeper{Published: query.New(r.changed(t, name, sql))}
		if l, found, err := k.Launch(ctx, tid("att", n)); err == nil || !strings.Contains(err.Error(), tid("att", n)) || found || l != (Launch{}) {
			t.Errorf("%s: %+v %t %v", name, l, found, err)
		}
	}
}

// Every attempt has a number of its own, however many claims come at once.
func TestNoTwoAttemptsHoldOneUser(t *testing.T) {
	r := admitted(t)
	errs := make(chan error)
	for n := range 20 {
		go func() { _, err := r.claim(t, 3+n, range5); errs <- err }()
	}
	won := 0
	for range 20 {
		if err := <-errs; err == nil {
			won++
		} else if !errors.Is(err, ErrNoUser) {
			t.Error(err)
		}
	}
	var users []int64
	last := 0
	for n := 3; n < 23; n++ {
		l, found, err := r.Launch(ctx, tid("att", n))
		_, bound, err2 := r.Load(ctx, tid("att", n))
		if err != nil || err2 != nil || bound != found {
			t.Errorf("attempt %d: claimed %t, bound %t, %v %v", n, found, bound, err, err2)
		}
		if found {
			users = append(users, l.User)
		} else {
			last = n
		}
	}
	if slices.Sort(users); won != 5 || !slices.Equal(users, []int64{20001, 20002, 20003, 20004, 20005}) {
		t.Errorf("%d of 20 claims, users %v", won, users)
	}
	_, b := attempts.Bind(r.who(t, last), start.Add(time.Hour), attempts.Result)
	if _, err := r.Claim(ctx, command(200), "work_item", b, Users{20001, 20006}); err != nil {
		t.Error(err)
	}
}

type reader func()

func (r reader) Read(b []byte) (int, error) { r(); return len(b), nil }

// A killed controller finds each step whole, or not there. Its first random ID is made just before the commit.
func TestAKilledLaunch(t *testing.T) {
	way := []string{"CLAIMED ADMITTED", "CREATE_ARMED ADMITTED", "CREATE_OBSERVED ADMITTED", "START_ARMED ADMITTED", "SEEN_RUNNING RUNNING", "ENDED DRAINING"}
	take := func(r *rig, last int) error {
		if last == 0 {
			_, err := r.claim(t, 3, range5)
			return err
		}
		step, _, _ := strings.Cut(way[last], " ")
		steps = 300 + last // the same command in both processes
		return r.step(3, step, said(3, step))
	}
	kill := func() { _ = syscall.Kill(os.Getpid(), syscall.SIGKILL) }
	if dir := os.Getenv("LAUNCH_KILLED"); dir != "" {
		r := open(t, dir, "before")
		if os.Getenv("LAUNCH_AFTER") == "" {
			rand.Reader = io.Reader(reader(kill))
		}
		r.port.fail.Store((*context.CancelFunc)(&kill))
		last, _ := strconv.Atoi(os.Getenv("LAUNCH_STEP"))
		_ = take(r, last)
		os.Exit(0) // it was not killed
	}
	for _, after := range []string{"", "yes"} {
		r, was := admitted(t), " ADMITTED"
		for last, want := range way {
			_ = os.Remove(filepath.Join(r.dir, "before"))
			if err := errors.Join(r.db.Copy(ctx, filepath.Join(r.dir, "before")), r.db.Close()); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestAKilledLaunch$")
			cmd.Env = append(os.Environ(), "LAUNCH_KILLED="+r.dir, "LAUNCH_AFTER="+after, fmt.Sprint("LAUNCH_STEP=", last))
			if out, err := cmd.CombinedOutput(); err == nil || err.Error() != "signal: killed" {
				t.Fatalf("the child ended with %v: %s", err, out)
			}
			r = open(t, r.dir, "before")
			if _, _, pending := r.Lane.Pending(); pending != (after != "") {
				t.Fatalf("%s, after %q: pending %t", want, after, pending)
			}
			if err := r.Lane.Retry(ctx); err != nil {
				t.Fatal(err)
			}
			if after != "" {
				was = want
			}
			_, bound, err := r.Load(ctx, tid("att", 3))
			if got := r.at(t, 3); got != was || err != nil || bound != (was != " ADMITTED") {
				t.Fatalf("after %q: %q, want %q; bound %t, %v", after, got, was, bound, err)
			}
			if err := take(r, last); (err == nil) != (after == "" || last > 0) { // a claim has a new secret, so it isn't the same command
				t.Fatalf("%s, after %q: %v", want, after, err)
			}
			was = want
		}
	}
}
