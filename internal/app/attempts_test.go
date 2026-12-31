//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/arms"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/internal/workspaces"
)

var (
	// The first three attempts that wait to be launched are 1 to 3 here.
	att = func(n int) string { return attempttest.ID("att", n+2) }
)

type rig struct {
	*Attempts
	*attempttest.World
	db              *attempttest.DB
	launcher, panes *service
	given           string
	mu              sync.Mutex
	log             []string
	got             []attempts.Message
}

func (r *rig) logged(s string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Contains(strings.Join(r.log, "\n"), s)
}

func begin(t *testing.T) *rig {
	t.Helper()
	r := &rig{World: &attempttest.World{Is: herdr.StateRunning, Places: map[workspaces.Place]int64{}, Step: func() string { return "" }}, db: attempttest.Admitted(t, saved.Types()), launcher: &service{build: "v1"}, panes: &service{build: "v1"}, given: t.TempDir()}
	if err := os.Chmod(r.given, 0o700); err != nil {
		t.Fatal(err)
	}
	r.start(t, 7)
	return r
}

// start is a new controller, of this generation, on what is published.
func (r *rig) start(t *testing.T, generation int64) {
	t.Helper()
	now := func() time.Time { return attempttest.Start.Add(2 * time.Second) }
	k := &saved.Keeper{Lane: r.db.Lane, Published: r.db.Published, Generation: generation, Actor: attempttest.ID("act", 1), Now: now}
	r.Attempts = &Attempts{Keeper: k, Services: Services{r.launcher, r.panes, "v1"}, Every: 5 * time.Millisecond,
		Arms:    &arms.Arms{Keeper: k, Launcher: r.World, Panes: attempttest.Terminals{World: r.World}, Users: saved.Users{First: 20001, Last: 20002}, Actor: k.Actor, Now: now, Given: r.given, Folders: attempttest.Files{World: r.World}},
		Deliver: func(_ string, m attempts.Message) { r.mu.Lock(); r.got = append(r.got, m); r.mu.Unlock() },
		Log:     func(s string) { r.mu.Lock(); r.log = append(r.log, s); r.mu.Unlock() }}
}

// run runs it until the test calls stop.
func (r *rig) run(t *testing.T) (stop func()) {
	t.Helper()
	ran, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { r.Run(ran); close(done) }()
	until(t, "it says that attempts can start, or why not", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.log) > 0 })
	return func() {
		cancel()
		<-done
		if err := r.Stop(ctx); err != nil {
			t.Error(err)
		}
	}
}

func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); {
		if is() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func (r *rig) plan(t *testing.T, n int) arms.Plan {
	return arms.Plan{Identity: r.db.Who(t, n+2), Kind: "work_item", Repo: "/repo", Commit: strings.Repeat("c", 40), Expires: attempttest.Start.Add(time.Hour), Allowed: []attempts.Kind{attempts.Result, attempts.Progress},
		Spec: launcher.Spec{Image: "sha256:" + strings.Repeat("b", 64), Argv: []string{"/worker"}, Env: []string{"HOME=/tmp"}}}
}

func (r *rig) claimed(t *testing.T, n int) bool {
	t.Helper()
	_, found, err := r.Keeper.Launch(ctx, att(n))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// send sends one message to attempt n's socket, with the credentials that attempt as was given.
func (r *rig) send(t *testing.T, n, as, command int, kind attempts.Kind) string {
	t.Helper()
	c, err := channel.ReadCredentials(filepath.Join(r.given, att(as), "credentials"))
	if err != nil {
		t.Fatal(err)
	}
	m := attempts.Message{SchemaVersion: 1, Kind: kind, CommandID: attempttest.ID("cmd", command), Identity: c.Identity, Body: json.RawMessage("1")}
	if kind == attempts.Result {
		m.Status = "completed"
	} else {
		m.Number = int64(command)
	}
	b, _ := json.Marshal(m)
	a, err := channel.Ask(ctx, filepath.Join(r.given, att(n), "socket"), channel.Request{Secret: c.Secret, Message: b})
	if err != nil {
		return "no answer"
	} else if a.NotKnown {
		return "not known"
	}
	return strings.TrimSpace(fmt.Sprint(a.Outcome, " ", a.Reason))
}

func TestAnAttemptFromItsLaunchToItsResult(t *testing.T) {
	r := begin(t)
	early := "nothing was sent"
	r.At = func(call string) {
		if call == "create" && early == "nothing was sent" {
			early = r.send(t, 1, 1, 5, attempts.Progress)
		}
	}
	stop := r.run(t)
	defer func() { stop() }()
	if err := r.Launch(ctx, r.plan(t, 1)); err != nil {
		t.Fatal(err)
	}
	if early != "not known" { // the socket is there before the container is, and nothing is known yet
		t.Errorf("a message before the container: %q", early)
	}
	if err := r.Launch(ctx, r.plan(t, 2)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		n, as, command int
		kind           attempts.Kind
		want           string
	}{
		{1, 1, 10, attempts.Progress, "released"},
		{1, 2, 11, attempts.Progress, "rejected refused"}, // the file of another attempt
		{2, 2, 12, attempts.Progress, "released"},
		{1, 1, 13, attempts.Result, "released"},
		{1, 1, 14, attempts.Progress, "rejected already_ended"},
	} {
		if got := r.send(t, c.n, c.as, c.command, c.kind); got != c.want {
			t.Errorf("message %d: %q, want %q", c.command, got, c.want)
		}
	}
	if !r.logged("a message of " + att(1) + " is rejected: already_ended") {
		t.Error("a rejected message is not logged")
	}
	// A new controller: the sockets are there again, and what runs goes on.
	stop()
	if got := r.send(t, 2, 2, 20, attempts.Progress); got != "no answer" {
		t.Errorf("a stopped controller: %q", got)
	}
	if err := r.Launch(ctx, r.plan(t, 3)); !errors.Is(err, ErrStopping) || r.claimed(t, 3) {
		t.Error(err)
	}
	r.start(t, 7) // one that is stopped before its first look has ended
	if err := errors.Join(r.Stop(ctx), r.serve(ctx)); err != nil || r.send(t, 2, 2, 20, attempts.Progress) != "no answer" {
		t.Error("a socket is opened after the stop:", err)
	}
	if len(r.Containers) != 2 || len(r.World.Panes) != 2 {
		t.Error("stopping changed what runs")
	}
	r.start(t, 7)
	stop = r.run(t)
	until(t, "the socket is there again", func() bool { return r.send(t, 2, 2, 21, attempts.Progress) == "released" })
	if got := r.send(t, 1, 1, 13, attempts.Result); got != "released" { // the same result again
		t.Error(got)
	}
	// Another generation took over: this secret proves nothing any more.
	stop()
	r.start(t, 8)
	r.Arms.Users = saved.Users{First: 20003, Last: 20004}
	stop = r.run(t)
	until(t, "another range of users is free", func() bool { return len(r.Missing(ctx)) == 0 })
	until(t, "it is refused", func() bool { return r.send(t, 2, 2, 22, attempts.Progress) == "rejected refused" })
	if len(r.got) != 3 {
		t.Errorf("%d messages were passed on", len(r.got))
	}
}

// A socket stays while its launch waits to be published, and until its attempt is over.
func TestASocketLastsAsLongAsItsAttempt(t *testing.T) {
	r := begin(t)
	socket := func(n int) bool { _, err := os.Stat(filepath.Join(r.given, att(n), "socket")); return err == nil }
	var missed atomic.Bool
	var once sync.Once
	before := func() {
		once.Do(func() { // the same launch again changes nothing
			if err := r.Launch(ctx, r.plan(t, 1)); err == nil || !strings.Contains(err.Error(), "goes on already") {
				t.Error(err)
			}
		})
		if time.Sleep(50 * time.Millisecond); !socket(1) {
			missed.Store(true)
		}
	}
	r.db.Port.Before.Store(&before)
	stop := r.run(t)
	defer func() { stop() }()
	if err := r.Launch(ctx, r.plan(t, 1)); err != nil || missed.Load() {
		t.Errorf("its socket was closed: %t, %v", missed.Load(), err)
	}
	if err := r.Launch(ctx, r.plan(t, 2)); err != nil {
		t.Fatal(err)
	}
	if err := r.Cancel(ctx, att(1), "why"); err != nil {
		t.Fatal(err)
	}
	left := func() bool { _, err := os.Stat(filepath.Join(r.given, att(1))); return !os.IsNotExist(err) }
	until(t, "nothing of it is left", func() bool { return !left() })
	// A controller that starts between the cleanup and the end opens the socket once more.
	until(t, "it is open again", func() bool {
		r.Attempts.mu.Lock()
		defer r.Attempts.mu.Unlock()
		return r.sockets[att(1)] == nil && r.listen(att(1)) == nil
	})
	until(t, "nothing of it is left again", func() bool { return !left() })
	until(t, "its user is given again", func() bool { return r.Launch(ctx, r.plan(t, 3)) == nil }) // there are two
	if got := r.send(t, 2, 2, 10, attempts.Progress); got != "released" {
		t.Error("the other one:", got)
	}
	time.Sleep(20 * r.Every)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(slices.Compact(slices.Clone(r.log))) != len(r.log) {
		t.Errorf("the same is logged again: %q", r.log)
	}
}

// The Worker's command waits 45 seconds. Its result has an answer by then, whatever the lane does, and the same bytes
// get the real one later.
func TestAResultIsAnsweredInTime(t *testing.T) {
	if readFor+answerIn >= 45*time.Second {
		t.Errorf("an answer takes up to %v", readFor+answerIn)
	}
	was := answerIn
	defer func() { answerIn = was }()
	answerIn = 200 * time.Millisecond
	r := two(t)
	held := make(chan struct{})
	hold := func() { <-held }
	r.db.Port.Before.Store(&hold)
	until(t, "it is saved, and not published", func() bool { return r.send(t, 1, 1, 10, attempts.Result) == "unresolved" })
	if got := r.send(t, 2, 2, 11, attempts.Result); got != "not known" {
		t.Errorf("one that waits behind it: %q", got)
	}
	r.db.Port.Before.Store(nil)
	close(held)
	for n := range 2 {
		until(t, "its real answer", func() bool { return r.send(t, n+1, n+1, 10+n, attempts.Result) == "released" })
	}
}

// After a restart a running attempt has its socket, though another's can't be opened and the look waits to save its end.
func TestARestartWhileTheLaneIsHeld(t *testing.T) {
	defer func(was time.Duration) { readFor = was }(readFor)
	readFor = 200 * time.Millisecond
	r := begin(t)
	stop := r.run(t)
	defer func() { stop() }()
	block := func(n int) { os.MkdirAll(filepath.Join(r.given, att(n), "socket", "x"), 0o700) }
	block(3)
	if err := r.Launch(ctx, r.plan(t, 3)); err == nil || r.claimed(t, 3) {
		t.Error("launched without a socket:", err)
	}
	if err := errors.Join(r.Launch(ctx, r.plan(t, 1)), r.Launch(ctx, r.plan(t, 2))); err != nil {
		t.Fatal(err)
	}
	until(t, "the second is seen", func() bool { return r.send(t, 2, 2, 1, attempts.Progress) == "released" })
	stop()
	r.Containers[0].State, r.Containers[0].Finished = launcher.Ended, attempttest.Start.Add(2*time.Second)
	block(1)
	held := make(chan struct{})
	hold, goOn := func() { <-held }, sync.OnceFunc(func() { close(held) })
	defer goOn()
	r.db.Port.Before.Store(&hold)
	r.start(t, 7)
	stop = r.run(t)
	until(t, "the other one is answered", func() bool { return r.send(t, 2, 2, 10, attempts.Progress) == "released" })
	goOn()
	until(t, "why the first has none is logged", func() bool { return r.logged(att(1) + "/socket: directory not empty") })
	c, err := net.Dial("unix", filepath.Join(r.given, att(2), "socket"))
	if err == nil {
		c.SetReadDeadline(time.Now().Add(time.Minute))
		_, err = c.Read(make([]byte, 1))
	}
	if err != io.EOF {
		t.Error("one that sends nothing is not cut off:", err)
	}
}

// two is a controller whose attempts 1 and 2 work.
func two(t *testing.T) *rig {
	r := begin(t)
	t.Cleanup(r.run(t))
	for n := 1; n <= 2; n++ {
		if err := r.Launch(ctx, r.plan(t, n)); err != nil {
			t.Fatal(err)
		}
		until(t, "it is seen", func() bool { return r.send(t, n, n, n, attempts.Progress) == "released" })
	}
	return r
}

// result is an attempt's terminal result, or "" while it has none.
func (r *rig) result(t *testing.T, n int) string {
	t.Helper()
	var a struct {
		Result string `json:"terminal_result"`
	}
	if err := r.db.Published.Read(func(v *store.View) error {
		b, _, err := v.Record(ctx, att(n))
		return errors.Join(err, json.Unmarshal(b, &a))
	}); err != nil {
		t.Fatal(err)
	}
	return a.Result
}

// A cancelled attempt is cleaned up while another one works. What that waits for is said once.
func TestCancel(t *testing.T) {
	r := two(t)
	r.World.Change(func() { r.Refuse = "remove" })
	if err := r.Cancel(ctx, att(1), "why"); err != nil {
		t.Fatal(err)
	}
	if got := r.send(t, 1, 1, 10, attempts.Result); got != "rejected not_running" {
		t.Error("a result after the cancel:", got)
	}
	waits := "the cleanup of " + att(1) + " waits: "
	until(t, "the cleanup waits", func() bool { return r.logged(waits) })
	if got := r.send(t, 2, 2, 11, attempts.Result); got != "released" {
		t.Error("another attempt's result:", got)
	}
	if time.Sleep(20 * r.Every); r.result(t, 1) != "" {
		t.Error("ended without a proof")
	}
	r.World.Change(func() { r.Refuse = "" })
	if err := r.Cancel(ctx, att(2), "it is done"); err != nil {
		t.Fatal(err)
	}
	until(t, "both are ended", func() bool { return r.result(t, 1) == "CANCELLED" && r.result(t, 2) == "COMPLETED" })
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := strings.Count(strings.Join(r.log, "\n"), waits); n != 1 || slices.Contains(r.log, "") {
		t.Errorf("it says %d times what it waits for: %q", n, r.log)
	}
}

func TestNothingIsClaimedWhileAnythingIsMissing(t *testing.T) {
	r := begin(t)
	r.panes.set("")
	stop := r.run(t)
	defer func() { stop() }()
	for _, c := range []struct{ launcher, panes, why string }{
		{"v1", "", "the terminal server does not answer: no reply"},
		{"", "v1", "the launcher does not answer: no reply"},
		{"v0", "v1", `the launcher is "v0", and the controller "v1"`},
		{"v1", "v2", `the terminal server is "v2", and the controller "v1"`},
		{"", "v2", "the launcher does not answer: no reply; the terminal server is"},
	} {
		r.launcher.set(c.launcher)
		r.panes.set(c.panes)
		if err := r.Launch(ctx, r.plan(t, 1)); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), c.why) || r.claimed(t, 1) {
			t.Errorf("%+v: %v", c, err)
		}
		until(t, c.why+" is logged", func() bool { return r.logged(strings.Split(c.why, ";")[0]) })
	}
	r.launcher.set("v1")
	r.panes.set("v1")
	until(t, "all is there again", func() bool { return r.logged("attempts can start") })
	r.Change(func() { r.Refuse = "list" })
	until(t, "a look that failed is logged", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.log[len(r.log)-1] == "no reply" })
	r.Change(func() { r.Refuse = "" })
	if err := r.Launch(ctx, r.plan(t, 1)); err != nil {
		t.Fatal(err)
	}
	r.launcher.set("") // it goes away while one runs: that one goes on
	if err := r.Launch(ctx, r.plan(t, 2)); !errors.Is(err, ErrMissing) || r.claimed(t, 2) {
		t.Error(err)
	}
	if got := r.send(t, 1, 1, 10, attempts.Progress); got != "released" {
		t.Error(got)
	}
	r.launcher.set("v1")
	if err := r.Launch(ctx, r.plan(t, 2)); err != nil {
		t.Fatal(err)
	}
	const full = "attempts hold every Linux user from 20001 to 20002; 0 of them have ended"
	if err := r.Launch(ctx, r.plan(t, 3)); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), full) || r.claimed(t, 3) {
		t.Error(err)
	}
	r.Change(func() {
		r.Containers[0].State, r.Containers[0].Finished = launcher.Ended, attempttest.Start.Add(2*time.Second)
	})
	until(t, "an ended attempt is counted", func() bool { return r.logged("1 of them have ended and wait for their cleanup") })
	r.Change(func() { r.Containers = append(r.Containers, launcher.Container{ID: "stray"}) })
	until(t, "a strange container is named", func() bool { return r.logged("no saved step allows these containers: stray") })
}

// Stopping waits for a launch that goes on, here one that still asks what is missing, but not for ever.
func TestStoppingWaitsForALaunch(t *testing.T) {
	r := begin(t)    // it doesn't run: only the launch itself can open the socket
	r.Arms.Look(ctx) // without it nothing starts
	socket := func() bool { _, err := os.Stat(filepath.Join(r.given, att(1), "socket")); return err == nil }
	r.At = func(call string) {
		if call == "create" && !socket() {
			t.Error("the container comes before the socket")
		}
	}
	at, goOn, launched := make(chan struct{}), make(chan struct{}), make(chan error)
	r.launcher.asked = func() { close(at); <-goOn }
	go func() { launched <- r.Launch(ctx, r.plan(t, 1)) }()
	<-at
	brief, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := r.Stop(brief); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	close(goOn)
	err := <-launched
	until(t, "its socket is closed", func() bool { return !socket() })
	if err := errors.Join(err, r.Stop(ctx)); err != nil {
		t.Error(err)
	}
}

// Stopping waits for a message that came.
func TestStoppingWaitsForAMessage(t *testing.T) {
	r := begin(t)
	at, goOn, answered := make(chan struct{}), make(chan struct{}), make(chan string)
	r.Deliver = func(string, attempts.Message) { close(at); <-goOn }
	stop := r.run(t)
	if err := r.Launch(ctx, r.plan(t, 1)); err != nil {
		t.Fatal(err)
	}
	go func() { answered <- r.send(t, 1, 1, 10, attempts.Progress) }()
	<-at
	brief, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := r.Stop(brief); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	close(goOn)
	if got := <-answered; got != "released" {
		t.Error(got)
	}
	stop()
}
