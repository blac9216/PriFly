package validation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	ctx      = context.Background()
	tid      = attempttest.ID
	contract = []byte(`{"scenarios":["a"]}`)
	zero     = json.Number("0") // before the first revision
)

type rig struct {
	*testing.T
	b    *Book
	port *attempttest.Port
	n    int
}

func begin(t *testing.T) *rig {
	types := Types()
	types["test.save"] = publication.Type{}
	db := attempttest.Begin(t, types)
	return &rig{T: t, b: &Book{Lane: db.Lane, Published: db.Published, Actor: tid("act", 1)}, port: db.Port, n: 100}
}

func (r *rig) ends(what string, err, want error) {
	r.Helper()
	if !errors.Is(err, want) {
		r.Fatalf("%s: %v, want %v", what, err, want)
	}
}

func (r *rig) cmd() string { r.n++; return tid("cmd", r.n) }

func (r *rig) now(id string) (rec map[string]any) {
	r.Helper()
	r.ends(id, r.b.Published.Read(func(v *store.View) (err error) { rec, err = record(ctx, v, id); return err }), nil)
	return rec
}

// put saves the next revision of a record as it is, as an integration will do for a target.
func (r *rig) put(rec map[string]any) (ref store.Ref) {
	r.Helper()
	r.ends("saved", r.b.submit(ctx, r.cmd(), "test.save", nil, func(*store.View) (w store.Write, _ error) {
		save(&w, rec)
		w.Proofs, ref = w.Needs(), w.Events[0].Subject
		return w, nil
	}), nil)
	return ref
}

// target saves a target with the code of a commit, and with set.
func (r *rig) target(n int, commit string, set map[string]any) store.Ref {
	r.Helper()
	rec := attempttest.Fixture(r.T, "validation_target", 0, tid("vt", n), map[string]any{"revision": zero, "version_set": code(commit)})
	maps.Copy(rec, set)
	return r.put(rec)
}

func code(commit string) []any {
	return []any{map[string]any{"repository": attempttest.At("repository", "repo", 1), "commit": strings.Repeat(commit, 40), "tree": strings.Repeat("d", 40)}}
}

// queue queues a run of targets, and is its ID.
func (r *rig) queue(targets ...store.Ref) string {
	r.Helper()
	r.ends("queued", r.b.Queue(ctx, r.cmd(), targets, contract), nil)
	return r.testing(targets[0])
}

func (r *rig) testing(target store.Ref) string {
	r.Helper()
	run, err := r.b.Testing(ctx, target)
	r.ends("read", err, nil)
	return run
}

func TestARunAndItsSteps(t *testing.T) {
	r := begin(t)
	target := r.target(1, "a", nil)
	of, first, start, sum := r.now(target.ID), r.cmd(), r.cmd(), digest(contract)
	for range 2 { // the second time it changes nothing
		r.ends("queued", r.b.Queue(ctx, first, []store.Ref{target}, contract), nil)
	}
	r.ends("the same command with another contract", r.b.Queue(ctx, first, []store.Ref{target}, []byte("{}")), publication.ErrConflict)
	r.ends("the same command for another target", r.b.Queue(ctx, first, []store.Ref{{ID: tid("vt", 2), Revision: 1}}, contract), publication.ErrConflict)
	run := r.testing(target)
	r.ends("one is queued already", r.b.Queue(ctx, r.cmd(), []store.Ref{target}, contract), ErrTarget)
	r.ends("started", r.b.Start(ctx, start, run, tid("att", 1)), nil)
	r.ends("one is running already", r.b.Queue(ctx, r.cmd(), []store.Ref{target}, contract), ErrTarget)
	r.ends("started twice", r.b.Start(ctx, r.cmd(), run, tid("att", 2)), store.ErrStep)
	want := map[string]any{"kind": "validation_run", "schema_version": json.Number("1"), "id": run, "revision": json.Number("2"), "step": Running, "attempt": attempttest.At("worker_attempt", "att", 1),
		"project": of["project"], "version_set": of["version_set"], "configuration": of["configuration"], "targets": []any{map[string]any{"kind": "validation_target", "id": target.ID, "revision": json.Number("1")}},
		"contract": map[string]any{"digest": sum, "size": json.Number(fmt.Sprint(len(contract))), "media_type": "application/json", "location": "sqlite:artifact_blob/" + sum, "access": "Factory", "requirement": "REQUIRED", "retention": "for as long as the run's record"}}
	if is := r.now(run); !reflect.DeepEqual(is, want) {
		t.Errorf("got  %v\nwant %v", is, want)
	}
	var saved []byte
	err := r.b.Published.Read(func(v *store.View) (err error) { saved, err = v.Body(ctx, sum); return err })
	if string(saved) != string(contract) {
		t.Errorf("the contract is %q: %v", saved, err)
	}
	r.ends("interrupted", r.b.Interrupt(ctx, r.cmd(), run, "the machine went away"), nil)
	next := r.queue(target)
	r.ends("the same command for another run", r.b.Start(ctx, start, next, tid("att", 1)), publication.ErrConflict)
	r.ends("the same command for another step", r.b.Interrupt(ctx, start, run, tid("att", 1)), publication.ErrConflict)
	r.ends("no such attempt", r.b.Start(ctx, r.cmd(), next, tid("att", 9)), store.ErrReference)
	stop := r.cmd()
	r.ends("interrupted before it started", r.b.Interrupt(ctx, stop, next, "not needed"), nil)
	r.ends("the same command with another reason", r.b.Interrupt(ctx, stop, next, "x"), publication.ErrConflict)
	for id, reason := range map[string]string{run: "the machine went away", next: "not needed"} {
		r.ends("started after its end", r.b.Start(ctx, r.cmd(), id, tid("att", 1)), store.ErrStep)
		r.ends("interrupted twice", r.b.Interrupt(ctx, r.cmd(), id, "x"), store.ErrStep)
		if is := r.now(id); is["step"] != Interrupted || is["reason"] != reason {
			t.Error(is)
		}
	}
	if now := r.now(target.ID); !reflect.DeepEqual(now, of) {
		t.Error("an interrupted run changed its target:", now)
	}
	failing, cancel := context.WithCancel(ctx)
	r.port.Fail.Store(&cancel)
	if err := r.b.Queue(failing, r.cmd(), []store.Ref{target}, contract); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Error("nobody knows whether it is published:", err)
	}
}

func TestEachTargetRevisionHasItsOwnRun(t *testing.T) {
	r := begin(t)
	one, other := r.target(1, "a", nil), r.target(2, "a", nil)
	older, old := r.queue(one), r.target(3, "a", nil)
	r.put(r.now(old.ID))
	r.queue(other) // with the same number of its revision
	merged := r.now(one.ID)
	merged["version_set"] = code("b")
	next := r.put(merged)
	r.ends("the revision before", r.b.Queue(ctx, r.cmd(), []store.Ref{old}, contract), ErrTarget)
	if newer := r.queue(next); newer == "" || r.testing(one) != older {
		t.Error("the two don't go on beside each other")
	}
	again := begin(t)
	if again.target(1, "a", nil); again.queue(again.target(2, "a", nil)) == older { // by the same command
		t.Error("its ID isn't random")
	}
}

// failsOnce is a context that is over only when it is asked the nth time.
type failsOnce struct {
	context.Context // is over
	n               atomic.Int32
}

func (c *failsOnce) Done() <-chan struct{} {
	return map[bool]<-chan struct{}{true: c.Context.Done()}[c.n.Add(-1) == 0]
}

// Whichever read fails, that is never taken for "no run goes on".
func TestAReadThatFails(t *testing.T) {
	r := begin(t)
	target := r.target(1, "a", nil)
	r.queue(target)
	over, cancel := context.WithCancel(ctx)
	cancel()
	_, err := r.b.Testing(over, target)
	r.ends("no answer", err, context.Canceled)
	for c, n := (&failsOnce{Context: over}), int32(1); c.n.Load() <= 0; n++ { // until it isn't asked that often
		c.n.Store(n)
		if r.b.Queue(c, r.cmd(), []store.Ref{target}, contract) == nil {
			t.Fatal("a second run, after failure", n)
		}
	}
}

func TestWhatOneRunCovers(t *testing.T) {
	r := begin(t)
	exact := func(kind, prefix string) map[string]any {
		return map[string]any{"kind": kind, "id": tid(prefix, 1), "revision": 1}
	}
	one, two, none := r.target(1, "a", nil), r.target(2, "a", nil), r.target(3, "a", map[string]any{"version_set": []any{}})
	r.put(attempttest.Fixture(t, "project", 0, tid("prj", 2), map[string]any{"revision": zero, "documentation_locations": []any{}, "baseline_policy": exact("policy", "pol")}))
	evidence := attempttest.Fixture(t, "verification_evidence", 2, tid("evd", 1), map[string]any{"revision": zero})
	evidence["subject"].(map[string]any)["validation_targets"] = []any{exact("validation_target", "vt")}
	evidence["scope"].(map[string]any)["requirements"] = []any{exact("requirement", "req")}
	r.put(evidence)
	r.put(attempttest.Fixture(t, "finding", 0, tid("fnd", 1), map[string]any{"revision": zero, "validation_targets": []any{exact("validation_target", "vt")}, "blocks": []any{exact("work_item", "wi")}}))
	configuration := r.now(one.ID)["configuration"].(map[string]any)
	configuration["location"] = "r2://another"
	busy, free := r.target(8, "a", nil), r.target(9, "a", nil)
	r.queue(busy)
	for what, targets := range map[string][]store.Ref{
		"no target": nil, "nothing integrated": {none}, "one of them not": {one, none}, "a later revision": {two, {ID: one.ID, Revision: 2}},
		"validated already":     {one, r.target(4, "a", map[string]any{"state": "VALIDATED", "evidence": []any{exact("verification_evidence", "evd")}})},
		"other code":            {one, r.target(5, "b", nil)},
		"another configuration": {one, r.target(6, "a", map[string]any{"configuration": configuration})},
		"another project":       {one, r.target(7, "a", map[string]any{"project": attempttest.At("project", "prj", 2)})},
		"one that has a run":    {one, busy}, "the middle one has it": {one, busy, two},
		"failed":       {one, r.target(10, "a", map[string]any{"state": "VALIDATION_FAILED", "blockers": []any{attempttest.At("finding", "fnd", 1)}})},
		"not required": {one, r.target(11, "a", map[string]any{"state": "NOT_REQUIRED", "basis": "x", "policy": exact("policy", "pol")})},
	} {
		r.ends(what, r.b.Queue(ctx, r.cmd(), targets, contract), ErrTarget)
		slices.Reverse(targets)
		r.ends(what+", in the other order", r.b.Queue(ctx, r.cmd(), targets, contract), ErrTarget)
	}
	r.ends("no such target", r.b.Queue(ctx, r.cmd(), []store.Ref{{ID: tid("vt", 99), Revision: 1}}, contract), ErrNone)
	r.ends("no such run", r.b.Start(ctx, r.cmd(), tid("vrn", 9), tid("att", 1)), ErrNone)
	r.ends("a contract that is no JSON", r.b.Queue(ctx, r.cmd(), []store.Ref{one}, []byte("x")), ErrTarget)
	if run := r.queue(one, two); r.testing(two) != run { // it is refused if anything was saved above
		t.Error("the second target has no run")
	}
	if err := r.b.Queue(ctx, r.cmd(), []store.Ref{free, free}, contract); err == nil || r.testing(free) != "" {
		t.Error("one target twice in a run:", err)
	}
	if !slices.Contains(Types()[RunType].Needs, RunType) {
		t.Error("a command doesn't wait for one that may queue a run of the same target")
	}
}
