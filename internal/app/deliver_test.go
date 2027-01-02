//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// hub is a stand-in for the part that takes commits and publishes branches. A commit in a tree goes to the real one,
// which doesn't take it.
type hub struct {
	real   gittransport.Hub
	before []string // what each new obligation says that the branch held
	sent   int
	got    providerops.Outcome
	stale  error
	during func()   // what happens while it looks
	away   error    // why the target can't be read
	read   []string // each branch that was read
	pushed func(commit string)
}

func (h *hub) Publish(ctx context.Context, b *providerops.Book, cmd store.Command, identity, item string, source store.Ref, tree string, k gittransport.Candidate) (string, error) {
	h.before = append(h.before, k.Before)
	if tree != "" {
		return h.real.Publish(ctx, b, cmd, identity, item, source, tree, k)
	}
	time.Sleep(10 * time.Millisecond) // so that others can come in between
	payload, _ := json.Marshal(map[string]string{"branch": gittransport.Branch(item), "commit": k.Commit})
	return b.Prepare(ctx, cmd, providerops.Operation{Profile: gittransport.Branches, Identity: identity, Target: h.real.Remote, Conflict: gittransport.Scope(h.real.Remote, item), Source: source, Payload: string(payload)})
}
func (h *hub) Allowed(context.Context, *store.View, providerops.Obligation) error { return h.stale }
func (h *hub) Refresh(_ context.Context, branch string) (string, error) {
	h.read = append(h.read, branch)
	return "", h.away
}
func (h *hub) Send(_ context.Context, o providerops.Obligation) providerops.Outcome {
	h.sent++
	if h.pushed != nil && h.got.Evidence == "it holds it" {
		var p struct{ Commit string }
		json.Unmarshal([]byte(o.Payload), &p)
		h.pushed(p.Commit)
	}
	return h.got
}
func (h *hub) Look(context.Context, providerops.Obligation) providerops.Outcome {
	if h.during != nil {
		h.during()
	}
	return h.got
}

type delivery struct {
	*testing.T
	*Deliveries
	h     *hub
	db    *attempttest.DB
	begin func() *Deliveries // as after a restart
}

func deliveries(t *testing.T) *delivery {
	db := attempttest.Admitted(t, providerops.Types())
	h := &hub{real: gittransport.Hub{Copy: gittransport.Copy{Dir: t.TempDir() + "/copy"}, Remote: "https://example.com/one"}, got: providerops.Outcome{Done: true, Evidence: "it holds it"}}
	k := &delivery{T: t, h: h, db: db, begin: func() *Deliveries {
		b := &providerops.Broker{Book: &providerops.Book{Lane: db.Lane, Published: db.Published, Generation: 7, Actor: attempttest.ID("act", 1)},
			Profiles: map[providerops.ProfileID]providerops.Profile{gittransport.Branches: h}}
		return &Deliveries{Broker: b, Hub: h, Remote: h.real.Remote, Identity: "app", Every: time.Millisecond, Log: func(s string) { t.Error(s) },
			Later: func(_ context.Context, _ *store.View, a, b store.Ref) (bool, error) {
				return a.ID > b.ID, nil
			}}
	}}
	k.Deliveries = k.begin()
	return k
}

// accepted is result n of a Work Item. Its commit is letter n. Any record can stand for the one that says so.
func accepted(n int) Accepted {
	return Accepted{Item: attempttest.ID("wi", 1), Source: store.Ref{Kind: "work_item", ID: attempttest.ID("wi", n), Revision: 1}, Candidate: gittransport.Candidate{Commit: strings.Repeat(string(rune('a'+n-1)), 40)}}
}

// want asks for a result's branch, and says what must come of it and how many changes were sent by then.
func (k *delivery) want(what string, a Accepted, fails error, sent int) error {
	k.Helper()
	o, err := k.Branch(k.Context(), a)
	good := fails == nil && err == nil && o.Source == a.Source && o.Step == providerops.Succeeded && o.Identity == "app" || fails != nil && errors.Is(err, fails)
	if !good || k.h.sent != sent {
		k.Errorf("%s: %+v %v; %d were sent, not %d", what, o, err, k.h.sent, sent)
	}
	return err
}

func (k *delivery) ok(err error) {
	k.Helper()
	if err != nil {
		k.Fatal(err)
	}
}

// prepared is what is there if the controller stops between saving a change and arming it.
func (k *delivery) prepared(n int, a Accepted) {
	k.Helper()
	_, err := k.h.Publish(k.Context(), k.Broker.Book, store.Command{ID: attempttest.ID("cmd", n), Actor: k.Broker.Actor, Correlation: "x"}, "app", a.Item, a.Source, "", a.Candidate)
	k.ok(err)
}

func TestACandidateGetsItsBranch(t *testing.T) {
	k := deliveries(t)
	a, b, good := accepted(2), accepted(3), k.h.got
	k.h.got = providerops.Outcome{Why: "no reply"}
	k.want("no answer", a, ErrWaits, 1)
	k.want("again", a, ErrWaits, 1)
	k.want("a later one", b, ErrWaits, 1)
	k.Deliveries = k.begin()
	k.want("after a restart", a, ErrWaits, 1)
	k.h.got = good
	ctx, stop := context.WithCancel(t.Context())
	k.Every = time.Hour // the first look is at once
	ended := make(chan bool)
	go func() { k.Deliveries.Run(ctx); close(ended) }()
	for open, late := []providerops.Obligation{{}}, time.Now().Add(20*time.Second); len(open) > 0 && time.Now().Before(late); time.Sleep(time.Millisecond) { // until Run has found it
		var err error
		if open, err = k.Broker.Open(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	<-ended
	k.want("found", a, nil, 1)
	k.want("a correction", b, nil, 2)
	if got := strings.Join(k.h.before, " "); got != " "+a.Commit {
		t.Errorf("what the branch held: %q", got)
	}
	k.want("the old one is asked for again", a, nil, 2)
	k.want("an old one that never was there", accepted(1), ErrOld, 2)
	other := accepted(1)
	other.Item = attempttest.ID("wi", 2)
	k.want("another Work Item", other, nil, 3)
}

// Run looks again after an interval, and goes on if a look fails.
func TestItLooksAgain(t *testing.T) {
	k := deliveries(t)
	good := k.h.got
	k.h.got = providerops.Outcome{Why: "no reply"}
	k.want("no answer", accepted(1), ErrWaits, 1)
	k.h.got = good
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	looks := 0
	k.Broker.Generation = 6 // so what it finds can't be saved
	k.Log = func(s string) {
		if looks++; !strings.Contains(s, providerops.ErrGeneration.Error()) || looks == 2 {
			stop()
		}
	}
	k.Deliveries.Run(ctx)
	if looks != 2 {
		t.Error(looks)
	}
	ctx, k.h.during = context.WithCancel(t.Context())
	k.Log = func(s string) { t.Error("the end is no failure:", s) }
	k.Deliveries.Run(ctx)
}

func TestTwoAskAtOnce(t *testing.T) {
	k := deliveries(t)
	var all sync.WaitGroup
	for range 3 {
		all.Go(func() { k.want("at once", accepted(1), nil, 1) })
	}
	all.Wait()
}

func TestPreparedAndNeverSent(t *testing.T) {
	k := deliveries(t)
	k.prepared(900, accepted(3))
	k.want("an older one doesn't replace it", accepted(2), ErrOld, 0)
	k.Deliveries = k.begin()
	if k.want("it is sent after a restart", accepted(3), nil, 1); len(k.h.before) != 1 {
		t.Error("another one was sent")
	}
	k.prepared(901, accepted(4))
	k.want("a later one replaces it", accepted(5), nil, 2)
	k.want("the replaced one is asked for", accepted(4), ErrOld, 2)
	k.h.stale = errors.New("not taken\xff")
	for range tries + 1 { // it gives way each time, and that is no failure
		k.want("it may not be sent", accepted(6), k.h.stale, 2)
		if open, err := k.Broker.Open(t.Context()); err != nil || len(open) != 0 {
			t.Error("it still holds the branch:", open, err)
		}
	}
	k.h.stale = nil
	k.want("it may be sent again", accepted(6), nil, 3)
}

func TestARefusalStops(t *testing.T) {
	k := deliveries(t)
	good := k.h.got
	for i, why := range []string{providerops.Unsent + "no sign-in", "GitHub says no"} {
		times := tries + 1 - i // an outage stops nothing
		k.h.sent, k.h.got = 0, providerops.Outcome{Evidence: why}
		for range times {
			if _, err := k.Branch(t.Context(), accepted(1)); err == nil || errors.Is(err, ErrStopped) || !strings.Contains(err.Error(), why) {
				t.Error(err)
			}
		}
		if k.h.sent != times {
			t.Error(why, k.h.sent)
		}
	}
	k.Deliveries = k.begin()
	if err := k.want("once more", accepted(1), ErrStopped, tries); err == nil || strings.Count(err.Error(), "GitHub says no") != tries || strings.Contains(err.Error(), "no sign-in") {
		t.Error("it doesn't say why:", err)
	}
	k.h.got = good
	k.want("it stays stopped", accepted(1), ErrStopped, tries)
	k.want("a later result", accepted(2), nil, tries+1)
}

func TestACommitThatIsNotTaken(t *testing.T) {
	k := deliveries(t)
	tree := t.TempDir()
	for _, dir := range []string{tree + "/.git", k.h.real.Dir} {
		if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	k.h.real.Scanner = tree + "/scan" // it finds nothing
	if err := os.WriteFile(k.h.real.Scanner, []byte("#!/bin/sh\n/bin/cat >/dev/null; echo []\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, b := accepted(1), accepted(2)
	a.Base, a.Tree = a.Commit, tree // it isn't there
	k.want("it is refused", a, gittransport.ErrRefused, 0)
	k.want("again", a, ErrStopped, 0)
	b.Base, b.Tree = b.Commit, tree+"\xff" // it isn't there, and the error that says so is no valid text
	for range tries {
		if _, err := k.Branch(t.Context(), b); err == nil || errors.Is(err, ErrStopped) || errors.Is(err, gittransport.ErrRefused) {
			t.Error(err)
		}
	}
	if err := k.want("once more", b, ErrStopped, 0); err == nil || strings.Count(err.Error(), gittransport.NotChecked) != tries || !strings.Contains(err.Error(), "\ufffd") || len(k.h.before) != 1+tries {
		t.Error("it doesn't say why:", err, len(k.h.before))
	}
	k.want("a later result", accepted(3), nil, 1)
}
