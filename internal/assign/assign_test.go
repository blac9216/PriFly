//go:build linux

package assign

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/correction"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/internal/store"
)

// table is one Route in each harness.
const table = `{"policy":"p1","accounts":{"a":{"harness":"claude-code","auth":"subscription","overage":"off","refresh":"not proved","concurrent":1},
 "b":{"harness":"codex-cli","auth":"subscription","overage":"off","refresh":"not proved","concurrent":1}},
 "routes":{"claude":{"id":"rte_7b1e4c9a2d5f4e60b8a3f7c1d9e2065b","harness":"claude-code","version":"2.1.346","image":"sha256:%[1]s","model":"claude-opus-5-6","effort":"high","account":"a","evidence":"e"},
 "codex":{"id":"rte_c5f0d0a4e1b24a7f9d3c6b8e7a2f1093","harness":"codex-cli","version":"0.177.4","image":"sha256:%[1]s","model":"gpt-6-luna","effort":"high","account":"b","evidence":"e"}},
 "jobs":{"implementer.implementation/v1":["claude","codex"]}}`

type world struct {
	*testing.T
	*attempttest.DB
	Filler
	step    correction.Step
	route   string
	without string // the record that isn't saved
	ctx     context.Context
}

func (w *world) ok(err error) {
	w.Helper()
	if err != nil {
		w.Fatal(err)
	}
}

func begin(t *testing.T) *world {
	w := &world{T: t, DB: attempttest.Begin(t, map[string]publication.Type{"test.save": {}}), route: "claude", ctx: ctx}
	routing, err := routes.Read(fmt.Appendf(nil, table, strings.Repeat("a", 64)))
	w.ok(err)
	pin := packets.Pin{ID: "evd", Revision: 1, Digest: strings.Repeat("b", 64)}
	w.Filler = Filler{Factory: tid("fac", 1), Table: routing, Generation: 7, Lasting: 90 * time.Minute, Fixtures: map[string]*packets.Pin{},
		Plan: func(_ context.Context, _ *store.View, s correction.Step) ([]store.Ref, string, error) {
			return []store.Ref{at("verification_plan", tid("vpl", 1)), at("delivery_baseline", tid("dbl", 1)), at("planning_record", tid("plr", 1)), at("phase_release", tid("phr", 1)), at("phase_release", tid("phr", 3)), at("phase_release", tid("phr", 2))}, map[string]string{tid("wi", 1): commit("e")}[s.Item], nil
		},
		Allowance: func(_ context.Context, _ *store.View, item string) (string, error) {
			return map[string]string{tid("wi", 1): "3 of 8 attempts are left."}[item], nil
		},
		Exact: func(ctx context.Context, v *store.View, r store.Ref) ([]byte, bool, error) {
			if r.ID == w.without {
				return nil, false, nil
			}
			b, err := v.Revision(ctx, r)
			if errors.Is(err, sql.ErrNoRows) { // the sample records have no such release or Design Baseline
				return fmt.Appendf(nil, `{"phase":%q,"stands_in_for":%q}`, map[bool]string{true: "ARCHITECTURE", false: "EXECUTION"}[r.ID == tid("phr", 3)], r.ID), true, nil
			}
			return b, err == nil, err
		}}
	for job := range deliver {
		w.Fixtures[job] = &pin
	}
	_, err = w.Lane.Submit(ctx, store.Command{ID: tid("cmd", 100), Type: "test.save", TypeVersion: 1, Actor: tid("act", 1), Correlation: "x", RequestDigest: strings.Repeat("0", 64)}, func(v *store.View) (to store.Write, err error) {
		item, err := candidate.Record(ctx, v, tid("wi", 1))
		candidate.Save(&to, item) // its second revision
		to.Proofs = to.Needs()
		return to, err
	})
	w.ok(err)
	w.step = correction.Step{Item: tid("wi", 1), Job: correction.Again, After: tid("att", 1), Lacks: []string{"nothing was run"}}
	return w
}

func (w *world) built() (a packets.Assignment, err error) {
	w.Helper()
	err = w.Published.Read(func(v *store.View) (err error) {
		a, err = w.Assign(w.ctx, v, tid("att", 2), w.step, routes.Choice{Name: w.route, Route: w.Table.ID(w.route)})
		return err
	})
	return a, err
}

func (w *world) must() packets.Assignment {
	w.Helper()
	a, err := w.built()
	w.ok(err)
	return a
}

func TestWhatAnotherAttemptLeft(t *testing.T) {
	w := begin(t)
	a := w.must()
	if a.Subject.ID != tid("wi", 1) || a.Subject.Revision != 2 || !slices.Equal(ids(a.Given, "authority.release"), []string{tid("phr", 2)}) || !slices.Equal(ids(a.Given, "continuation.checkpoints"), []string{tid("att", 1)}) || !strings.Contains(a.Given["environment.expected_state"].Text, "left it") ||
		a.Given["continuation.remaining_allowance"].Text != "3 of 8 attempts are left." || !slices.Equal(ids(a.Given, "inputs.task.implementation_envelope"), []string{tid("ien", 1)}) || len(a.Given["inputs.common.evaluations"].References) != 7 {
		t.Errorf("%+v", a.Given)
	}
	if a.Harness.ID != w.Table.Routes["claude"].ID || len(a.Harness.Digest) != 64 || a.Subject.Digest != a.Given["assignment.subject"].References[0].Digest || a.Fixtures == nil || !strings.Contains(string(a.Given["inputs.common.evaluations"].References[0].Attached.Bytes), "- IM-03: ") ||
		!slices.Equal(ids(a.Given, "inputs.task.delivery_baseline"), []string{tid("dbl", 1)}) || !slices.Equal(ids(a.Given, "inputs.task.design_baseline"), []string{tid("dbl", 1)}) || a.Given["authority.execution_allowance"].Text != "This attempt: 1h30m0s, then it is stopped. The Work Item: 3 of 8 attempts are left." {
		t.Errorf("%+v", a)
	}
	w.route = "codex"
	a = w.must()
	for field, want := range map[string]string{"identity.generation": "7", "identity.factory": tid("fac", 1), "identity.attempt": tid("att", 2), "authority.allowed_actions": "change files in", "authority.cancellation": "after 1h30m0s",
		"environment.runtime": "codex-cli 0.177.4 with the model gpt-6-luna, in the image sha256:aaa", "tools.given.exposed_name": "exec_command"} {
		if !strings.Contains(a.Given[field].Text, want) {
			t.Errorf("%s: %q, want %q", field, a.Given[field].Text, want)
		}
	}
	for _, field := range []string{"inputs.common.governing", "inputs.common.evaluations", "inputs.task.implementation_envelope", "inputs.task.workspace_handoff"} {
		for _, r := range a.Given[field].References {
			if r.Authority != "governing" {
				t.Errorf("%s: %s is only %s", field, r.ID, r.Authority)
			}
		}
	}
	if handoff := string(a.Given["inputs.task.workspace_handoff"].References[0].Attached.Bytes); !strings.Contains(handoff, "left it") {
		t.Error(handoff)
	}
	w.step = correction.Step{Item: tid("wi", 1), Job: correction.Again} // a first attempt
	if a = w.must(); a.Given["continuation"].Empty == "" || a.Given["continuation.completed_work"].Text != "" || strings.Contains(a.Given["environment.expected_state"].Text, "left it") || a.Given["environment.baseline_and_head"].Text != "base "+commit("e")+"\nhead "+commit("e") {
		t.Errorf("%+v", a.Given["environment.expected_state"])
	}
	// The tree of whoever goes on from a candidate is at its commit. The base is the plan's answer, not the candidate's own: a Rebaser has a newer one.
	w.step = correction.Step{Item: tid("wi", 1), Job: correction.Correct, Of: candidate.Candidate{Ref: at("worker_attempt", tid("att", 1)), Base: commit("b"), Commit: commit("a")}}
	w.step.Review, w.step.Of.Evidence = w.step.Of.Ref, w.step.Of.Ref // what is in them doesn't matter here
	if a = w.must(); a.Given["environment.baseline_and_head"].Text != "base "+commit("e")+"\nhead "+commit("a") || a.Given["inputs.task.workspace_handoff"].References[0].Commit != commit("a") {
		t.Errorf("%+v", a.Given)
	}
}

// failsOnce is a context that is over only when it is asked the nth time. The one in it is over.
type failsOnce struct {
	context.Context
	n atomic.Int32
}

func (c *failsOnce) Done() <-chan struct{} {
	return map[bool]<-chan struct{}{true: c.Context.Done()}[c.n.Add(-1) == 0]
}

// Whichever read fails, no packet leaves something out because of it.
func TestAReadThatFails(t *testing.T) {
	w := begin(t)
	whole := w.must().Given
	over, cancel := context.WithCancel(ctx)
	cancel()
	for c, n := (&failsOnce{Context: over}), int32(1); c.n.Load() <= 0; n++ { // until it isn't asked that often
		c.n.Store(n)
		w.ctx = c
		if a, err := w.built(); err == nil && !reflect.DeepEqual(a.Given, whole) {
			t.Error("after failure", n, a.Given)
		}
	}
}

func TestAPlanWithADesignBaseline(t *testing.T) {
	w := begin(t)
	plan := w.Plan
	w.Plan = func(ctx context.Context, v *store.View, s correction.Step) ([]store.Ref, string, error) {
		refs, base, err := plan(ctx, v, s)
		return append(refs, at("design_baseline", tid("dsb", 1))), base, err
	}
	if a := w.must(); !slices.Equal(ids(a.Given, "inputs.task.design_baseline"), []string{tid("dsb", 1)}) {
		t.Error(ids(a.Given, "inputs.task.design_baseline"))
	}
}

func TestNothingIsLeftOut(t *testing.T) {
	for _, id := range []string{tid("phr", 2), tid("vpl", 1), tid("plr", 1), tid("ien", 1), tid("cst", 1), tid("req", 1), tid("dbl", 1), tid("pol", 1)} {
		w := begin(t)
		w.without = id
		if _, err := w.built(); !errors.Is(err, candidate.ErrNotYet) || !strings.Contains(err.Error(), w.without) {
			t.Error(id, err)
		}
	}
	for n, want := range []string{"no release allows this work", "is a release for DELIVERY_PLANNING", "is a release for ARCHITECTURE"} {
		w := begin(t) // its Delivery Baseline names that one
		w.Plan = func(context.Context, *store.View, correction.Step) ([]store.Ref, string, error) {
			return []store.Ref{at("phase_release", tid("phr", 1)), at("phase_release", tid("phr", 3))}[:n], commit("e"), nil
		}
		if _, err := w.built(); !errors.Is(err, candidate.ErrNotYet) || !strings.Contains(err.Error(), want) {
			t.Error("a release for another phase allows a start:", err)
		}
	}
	away := errors.New("away")
	for name, breaks := range map[string]func(*world){
		"the plan": func(w *world) {
			w.Plan = func(context.Context, *store.View, correction.Step) ([]store.Ref, string, error) { return nil, "", away }
		},
		"the allowance": func(w *world) {
			w.Allowance = func(context.Context, *store.View, string) (string, error) { return "", away }
		},
		"the records": func(w *world) {
			w.Exact = func(context.Context, *store.View, store.Ref) ([]byte, bool, error) { return nil, false, away }
		},
	} {
		w := begin(t)
		breaks(w)
		if _, err := w.built(); !errors.Is(err, away) {
			t.Error(name, err)
		}
	}
	w := begin(t)
	w.step.Job = correction.Review
	if _, err := w.built(); err == nil || !strings.Contains(err.Error(), "a Reviewer") {
		t.Error("a Reviewer starts without its instructions", err)
	}
}
