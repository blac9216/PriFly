//go:build linux

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/arms"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/store"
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
}

func begin(t *testing.T) *rig {
	t.Helper()
	r := &rig{World: &attempttest.World{Is: herdr.StateRunning, Step: func() string { return "" }}, db: attempttest.Admitted(t, saved.Types()), launcher: &service{build: "v1"}, panes: &service{build: "v1"}, given: t.TempDir()}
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
	r.Attempts = &Attempts{Keeper: k, Services: Services{r.launcher, r.panes, "v1"},
		Arms: &arms.Arms{Keeper: k, Launcher: r.World, Panes: attempttest.Terminals{World: r.World}, Users: saved.Users{First: 20001, Last: 20002}, Actor: k.Actor, Now: now, Given: r.given, Folders: attempttest.Folders}}
	if err := r.Arms.Look(ctx); err != nil { // until then nobody knows which containers are there
		t.Fatal(err)
	}
}

func (r *rig) plan(t *testing.T, n int) arms.Plan {
	return arms.Plan{Identity: r.db.Who(t, n+2), Kind: "work_item", Expires: attempttest.Start.Add(time.Hour), Allowed: []attempts.Kind{attempts.Result, attempts.Progress},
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

// end is what a cleanup does at its end.
func (r *rig) end(t *testing.T, n int) {
	t.Helper()
	c := store.Command{ID: attempttest.ID("cmd", 1000+n), Type: saved.StepType, TypeVersion: 1, Actor: r.Keeper.Actor, Correlation: "test", RequestDigest: strings.Repeat("a", 64)}
	if _, err := r.db.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		b, _, err := v.Record(ctx, att(n))
		var a map[string]any
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := errors.Join(err, d.Decode(&a)); err != nil {
			return store.Write{}, err
		}
		was, _ := a["revision"].(json.Number).Int64()
		delete(a, "provenance")
		a["revision"], a["state"], a["terminal_result"] = was+1, "TERMINATED", "CANCELLED"
		return store.Write{Records: []map[string]any{a}, Events: []store.Event{{ID: attempttest.ID("evt", 1000+n), Type: "worker_attempt.ended", TypeVersion: 1,
			Subject: store.Ref{Kind: "worker_attempt", ID: att(n), Revision: was + 1}}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestNothingIsClaimedWhileAnythingIsMissing(t *testing.T) {
	r := begin(t)
	names := func(r *rig, want string) {
		t.Helper()
		if err, why := r.Arms.Look(ctx), strings.Join(r.Missing(ctx), "; "); err != nil || !strings.Contains(why, want) {
			t.Errorf("%q, %v, want %q", why, err, want)
		}
	}
	for _, c := range []struct{ launcher, panes, why string }{
		{"v1", "", "the terminal server does not answer: no reply"},
		{"", "v1", "the launcher does not answer: no reply"},
		{"v1", "v2", `the terminal server is "v2", and the controller "v1"`},
		{"", "v2", "the launcher does not answer: no reply; the terminal server is"},
	} {
		r.launcher.set(c.launcher)
		r.panes.set(c.panes)
		if err := r.Launch(ctx, r.plan(t, 1)); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), c.why) || r.claimed(t, 1) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	r.launcher.set("v1")
	r.panes.set("v1")
	if err := r.Launch(ctx, r.plan(t, 1)); err != nil {
		t.Fatal(err)
	}
	r.launcher.set("")
	if err := r.Launch(ctx, r.plan(t, 2)); !errors.Is(err, ErrMissing) || r.claimed(t, 2) {
		t.Error(err)
	}
	r.launcher.set("v1")
	if err := r.Launch(ctx, r.plan(t, 2)); err != nil {
		t.Fatal(err)
	}
	const full = "attempts hold every Linux user from 20001 to 20002; 0 of them have ended"
	if err := r.Launch(ctx, r.plan(t, 3)); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), full) || r.claimed(t, 3) {
		t.Error(err)
	}
	r.Containers[0].State, r.Containers[0].Finished = launcher.Ended, attempttest.Start.Add(2*time.Second)
	names(r, "1 of them have ended and wait for their cleanup")
	r.Containers = append(r.Containers, launcher.Container{ID: "stray"})
	names(r, "no saved step allows these containers: stray")
	r.end(t, 2)
	names(r, "2 of them have ended and wait for their cleanup")
	r.start(t, 7)
	r.Arms.Users = saved.Users{First: 20003, Last: 20004}
	if why := strings.Join(r.Missing(ctx), "; "); strings.Contains(why, "Linux user") {
		t.Error("another range's users are counted:", why)
	}
}

// Stopping waits for a launch that goes on, but not for ever.
func TestStoppingWaitsForALaunch(t *testing.T) {
	r := begin(t)
	at, goOn, launched := make(chan struct{}), make(chan struct{}), make(chan error)
	r.At = func(call string) {
		if call == "create" {
			close(at)
			<-goOn
		}
	}
	go func() { launched <- r.Launch(ctx, r.plan(t, 1)) }()
	<-at
	brief, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := r.Stop(brief); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	close(goOn)
	if err := <-launched; err != nil {
		t.Error(err)
	}
	if err := r.Stop(ctx); err != nil {
		t.Error(err)
	}
	if err := r.Launch(ctx, r.plan(t, 2)); !errors.Is(err, ErrStopping) || r.claimed(t, 2) {
		t.Error(err)
	}
}
