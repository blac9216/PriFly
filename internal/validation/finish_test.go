package validation

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

type object = map[string]any

// running starts a run of targets by attempt 1.
func (r *rig) running(targets ...store.Ref) string {
	r.Helper()
	run := r.queue(targets...)
	r.ends("started", r.b.Start(ctx, r.cmd(), run, tid("att", 1)), nil)
	return run
}

// evidence saves that attempt 1 checked both scenarios of a target with the code of a commit, changed by how.
func (r *rig) evidence(target store.Ref, commit string, how func(e, subject object)) store.Ref {
	r.Helper()
	r.n++
	e := attempttest.Fixture(r.T, "verification_evidence", 2, tid("evd", r.n), object{"revision": zero})
	subject := code(commit)[0].(object)
	subject["validation_targets"], e["subject"] = []any{plain(target)}, subject
	e["producer"].(object)["worker_attempt"] = attempttest.At("worker_attempt", "att", 1)
	delete(e["producer"].(object), "automation")
	e["scope"] = object{"requirements": []any{object{"kind": "requirement", "id": tid("req", 1), "revision": 1}}, "outcomes": []any{"O1"}, "checks": []any{"Fresh host restore", "Restore after a lost primary"}}
	if how != nil {
		how(e, subject)
	}
	return r.put(e)
}

// finding saves a Finding that blocks a target.
func (r *rig) finding(target store.Ref) string {
	r.Helper()
	r.n++
	of := []any{plain(target)}
	return r.put(attempttest.Fixture(r.T, "finding", 1, tid("fnd", r.n), object{"revision": zero, "treatment": "AWAITING_TRIAGE", "hold_reason": nil, "reconsideration": nil,
		"subject": of[0], "validation_targets": of, "blocks": of, "producer": object{"worker_attempt": attempttest.At("worker_attempt", "att", 1), "role": "VALIDATOR"}})).ID
}

// merge gives a target the code of another commit, as an integration does.
func (r *rig) merge(target store.Ref, commit string) store.Ref {
	r.Helper()
	rec := r.now(target.ID)
	rec["version_set"] = code(commit)
	return r.put(rec)
}

func (r *rig) finish(run string, results ...Result) error {
	return r.b.Finish(ctx, r.cmd(), run, results)
}

func pass(target store.Ref, evidence ...store.Ref) Result {
	return Result{Target: target, Outcome: Pass, Evidence: evidence}
}

// is checks a target's current revision and state, and what it names as its evidence and blockers.
func (r *rig) is(what string, target store.Ref, revision, state string, evidence []store.Ref, blockers ...string) {
	r.Helper()
	t, findings := r.now(target.ID), []any{}
	for _, f := range blockers {
		findings = append(findings, object{"kind": "finding", "id": f})
	}
	if t["revision"] != json.Number(revision) || t["state"] != state || !reflect.DeepEqual(t["evidence"], plain(evidence)) || !reflect.DeepEqual(t["blockers"], findings) {
		r.Errorf("%s: %v %v, evidence %v, blockers %v", what, t["revision"], t["state"], t["evidence"], t["blockers"])
	}
}

func TestOnlyAResultOfTheCurrentRevisionCounts(t *testing.T) {
	r := begin(t)
	first := r.target(1, "a", nil)
	old := r.running(first)
	second := r.merge(first, "b")
	r.ends("a pass of the revision before", r.finish(old, pass(first, r.evidence(first, "a", nil))), nil)
	r.is("it", first, "2", Pending, nil)
	if run := r.now(old); run["step"] != Completed || run["results"].([]any)[0].(object)["outcome"] != Pass {
		t.Error("it is not kept:", run)
	}
	run, shows := r.running(second), r.evidence(second, "b", nil)
	r.ends("a pass", r.finish(run, pass(second, shows)), nil)
	r.is("a pass", first, "3", Validated, []store.Ref{shows})
	want := []any{object{"target": plain(second), "outcome": Pass, "evidence": []any{plain(shows)}}}
	if got := r.now(run)["results"]; !reflect.DeepEqual(got, want) {
		t.Error(got)
	}
	r.ends("it is finished", r.finish(run, pass(second, shows)), store.ErrStep)
	again := r.now(first.ID)
	again["state"], again["evidence"] = Pending, nil
	delete(again, "evidence")
	third := r.put(again)
	old = r.running(third)
	r.merge(third, "e")
	r.ends("a failure of the revision before", r.finish(old, Result{Target: third, Outcome: Fail, Evidence: []store.Ref{r.evidence(third, "b", nil)}, Findings: []string{r.finding(third)}}), nil)
	r.is("it", first, "5", Pending, nil)
}

func TestAFailureAndWhatIsNone(t *testing.T) {
	r := begin(t)
	target := r.target(1, "a", nil)
	blocked := r.running(target)
	for _, r1 := range []Result{{Target: target, Outcome: Block}, {Target: target, Outcome: "SKIPPED", Reason: "x"}} { // the record's schema refuses these
		if err := r.finish(blocked, r1); err == nil {
			t.Error("it is saved:", r1)
		}
	}
	r.ends("blocked", r.finish(blocked, Result{Target: target, Outcome: Block, Reason: "a credential is missing"}), nil)
	queued := r.queue(target)
	r.ends("it only waits", r.finish(queued, Result{Target: target, Outcome: Block, Reason: "x"}), store.ErrStep)
	r.ends("interrupted", r.b.Interrupt(ctx, r.cmd(), queued, "the machine went away"), nil)
	r.ends("it was interrupted", r.finish(queued, Result{Target: target, Outcome: Block, Reason: "x"}), store.ErrStep)
	r.is("neither says anything about the product", target, "1", Pending, nil)

	run, command := r.running(target), r.cmd()
	stopped := r.evidence(target, "a", func(e, _ object) { e["scope"].(object)["checks"] = []any{"Fresh host restore"} })
	one, two := r.finding(target), r.finding(target)
	failure := Result{Target: target, Outcome: Fail, Evidence: []store.Ref{stopped}, Findings: []string{one, two}}
	for range 2 { // the first reply was lost
		r.ends("failed", r.b.Finish(ctx, command, run, []Result{failure}), nil)
	}
	r.is("a failure", target, "2", Failed, failure.Evidence, one, two)
	if got := r.now(run)["results"].([]any)[0].(object)["findings"]; !reflect.DeepEqual(got, r.now(target.ID)["blockers"]) {
		t.Error("the run has the Findings", got)
	}
	r.ends("the same command for something else", r.b.Finish(ctx, command, run, nil), publication.ErrConflict)
	r.merge(target, "b")
	r.is("one fix does not clear it", target, "3", Failed, failure.Evidence, one, two)
}

func TestEachTargetOfARunHasOneResult(t *testing.T) {
	r := begin(t)
	one, two, other := r.target(1, "a", nil), r.target(2, "a", nil), r.target(3, "a", nil)
	run, ok, no := r.running(one, two), pass(one, r.evidence(one, "a", nil)), func(target store.Ref) Result { return Result{Target: target, Outcome: Block, Reason: "no time"} }
	for what, results := range map[string][]Result{"one is missing": {ok}, "one twice": {ok, ok}, "one more": {ok, no(two), no(other)}, "of another target": {ok, no(other)},
		"of another revision": {ok, no(store.Ref{Kind: two.Kind, ID: two.ID, Revision: 2})}} {
		r.ends(what, r.finish(run, results...), ErrProof)
	}
	r.is("none is saved", one, "1", Pending, nil)
	r.ends("in another order", r.finish(run, no(two), ok), nil)
	r.is("the one that passed", one, "2", Validated, ok.Evidence)
	r.is("the one that was blocked", two, "1", Pending, nil)
}

func TestWhatShowsNothing(t *testing.T) {
	r := begin(t)
	r.put(attempttest.Fixture(t, "repository", 0, tid("repo", 2), object{"revision": zero, "capabilities": []any{}, "protection_evidence": nil}))
	r.put(attempttest.Fixture(t, "verification_plan", 0, tid("vpl", 1), object{"revision": zero}))
	of := func(n int, commit string) []any {
		c := code(commit)
		c[0].(object)["repository"] = attempttest.At("repository", "repo", n)
		return c
	}
	before, another := r.target(1, "a", nil), r.target(2, "a", nil)
	target := r.merge(before, "a")
	run, shows := r.running(target), []store.Ref{r.evidence(target, "a", nil)}
	for what, how := range map[string]func(e, s object){
		"another commit":     func(_, s object) { s["commit"] = strings.Repeat("b", 40) },
		"another tree":       func(_, s object) { s["tree"] = strings.Repeat("b", 40) },
		"another repository": func(_, s object) { s["repository"] = attempttest.At("repository", "repo", 2) },
		"another target":     func(_, s object) { s["validation_targets"] = []any{plain(another)} },
		"another revision":   func(_, s object) { s["validation_targets"] = []any{plain(before)} },
		"another attempt": func(e, _ object) {
			e["producer"].(object)["worker_attempt"] = attempttest.At("worker_attempt", "att", 2)
		},
		"another origin": func(e, s object) {
			e["origin"] = "IMPLEMENTER"
			s["work_item"], s["base"] = object{"kind": "work_item", "id": tid("wi", 1), "revision": 1}, strings.Repeat("e", 40)
			s["verification_plan"], s["baselines"] = object{"kind": "verification_plan", "id": tid("vpl", 1), "revision": 1}, []any{object{"kind": "delivery_baseline", "id": tid("dbl", 1), "revision": 1}}
		},
		"another configuration": func(e, _ object) {
			c := e["environment"].(object)["configuration"].(object)
			c["digest"], c["location"] = strings.Repeat("7", 64), "r2://another"
		},
		"a scenario left out": func(e, _ object) { e["scope"].(object)["checks"] = []any{"Fresh host restore"} },
		"a scenario skipped": func(e, _ object) {
			e["execution"].(object)["skipped"] = []any{object{"check": "Fresh host restore", "reason": "no time"}}
		},
	} {
		no := r.evidence(target, "a", how)
		r.ends(what, r.finish(run, pass(target, no)), ErrProof)
		if what != "a scenario left out" { // the other evidence has that one
			r.ends("good evidence, and "+what, r.finish(run, pass(target, shows[0], no)), ErrProof)
		}
	}
	blocking := r.finding(target)
	for what, c := range map[string]struct {
		Result
		want error
	}{
		"no evidence":            {Result{Outcome: Pass}, ErrProof},
		"no such evidence":       {Result{Outcome: Pass, Evidence: []store.Ref{{Kind: shows[0].Kind, ID: tid("evd", 1), Revision: 1}}}, ErrNone},
		"no such revision of it": {Result{Outcome: Pass, Evidence: []store.Ref{{Kind: shows[0].Kind, ID: shows[0].ID, Revision: 2}}}, ErrProof},
		"it passes and fails":    {Result{Outcome: Pass, Evidence: shows, Findings: []string{blocking}}, ErrProof},
		"no Finding":             {Result{Outcome: Fail, Evidence: shows}, ErrProof},
		"only a Finding":         {Result{Outcome: Fail, Findings: []string{blocking}}, ErrProof},
		"no such Finding":        {Result{Outcome: Fail, Evidence: shows, Findings: []string{tid("fnd", 1)}}, ErrNone},
		"one of something else":  {Result{Outcome: Fail, Evidence: shows, Findings: []string{blocking, r.finding(before)}}, ErrProof},
	} {
		c.Target = target
		r.ends(what, r.finish(run, c.Result), c.want)
	}
	// Each piece of several counts, and what one of them skipped was not checked.
	checks := func(names ...any) func(e, s object) {
		return func(e, s object) {
			e["scope"].(object)["checks"], s["validation_targets"] = names, []any{plain(another), plain(target)}
		}
	}
	skips := r.evidence(target, "a", func(e, _ object) {
		e["execution"].(object)["skipped"] = []any{object{"check": "any other", "reason": "no time"}, object{"check": "Fresh host restore", "reason": "no time"}}
	})
	half, rest := r.evidence(target, "a", checks("Fresh host restore")), r.evidence(target, "a", checks("Restore after a lost primary"))
	r.ends("one skipped what the next names", r.finish(run, pass(target, skips, shows[0])), ErrProof)
	r.ends("half of the scenarios", r.finish(run, pass(target, rest)), ErrProof)
	r.is("nothing is shown", target, "2", Pending, nil)
	r.ends("each has half of them, and names another target first", r.finish(run, pass(target, half, rest)), nil)
	r.is("all of them", target, "3", Validated, []store.Ref{half, rest})
	// Two repositories may have the same commit.
	both := r.target(3, "a", object{"version_set": append(of(1, "a"), of(2, "a")...)})
	run, one, other := r.running(both), r.evidence(both, "a", nil), r.evidence(both, "a", func(_, s object) { s["repository"] = of(2, "a")[0].(object)["repository"] })
	r.ends("half of the code", r.finish(run, pass(both, one, one)), ErrProof)
	r.ends("all of it", r.finish(run, pass(both, one, other)), nil)
	r.is("all of the code", both, "2", Validated, []store.Ref{one, other})
}
