package admission

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/findings"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

func fnd(n int) string { return bundletest.ID("fnd", n) }

// triage is a plan's work with something that tracks its Findings.
type triage struct {
	*work
	*findings.Tracker
}

func tracked(t *testing.T) *triage {
	w := planned(t)
	return &triage{w, &findings.Tracker{Lane: w.rig.Lane}}
}

// reported saves a Finding about a Work Item, with what more says.
func (r *triage) reported(t *testing.T, n int, about string, more object, others ...map[string]any) {
	t.Helper()
	f := r.finding(t, r.pkg, n, store.Ref{Kind: "work_item", ID: about, Revision: 1})
	f["proposal"], f["treatment"], f["claim"] = "PLANNING_CHANGE", findings.Awaiting, fmt.Sprintf("claim %d", n)
	maps.Copy(f, more)
	maps.DeleteFunc(f, func(_ string, v any) bool { return v == nil })
	r.n++
	r.write(t, r.n, append(others, f)...)
}

func (r *triage) command() store.Command { r.n++; return command(r.n) }

// of names Findings as they are now.
func (r *triage) of(t *testing.T, n ...int) (out []findings.Of) {
	t.Helper()
	for _, i := range n {
		at, _ := r.published(t, fnd(i))["revision"].(json.Number).Int64()
		out = append(out, findings.Of{ID: fnd(i), Revision: at})
	}
	return out
}

// told fails unless the answer is a release, or a refusal that says want.
func told(t *testing.T, want string, a publication.Answer, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if want == "" && a.Disposition != publication.Released || want != "" && (a.Rejection == nil || !strings.Contains(a.Rejection.Reason+": "+a.Rejection.Detail, want)) {
		t.Fatalf("%s %+v, want %q", a.Disposition, a.Rejection, want)
	}
}

// holds fails unless exactly these Findings hold up the Work Item or target.
func (r *triage) holds(t *testing.T, id string, n ...int) {
	t.Helper()
	want, ids := []string{}, ""
	for _, i := range n {
		want = append(want, fnd(i))
	}
	if err := r.rig.Published.Read(func(v *store.View) (err error) {
		ids, err = v.Blocking(ctx, []any{object{"id": id, "revision": 1}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(ids); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("%v hold up %s, want %v", got, id, want)
	}
}

// keeps fails unless exactly this Finding keeps the Work Item from being accepted.
func (r *triage) keeps(t *testing.T, id string, n int) {
	t.Helper()
	if err := r.rig.Published.Read(func(v *store.View) error {
		ids, err := v.Unsettled(ctx, id)
		if string(bytes.Join(ids, nil)) != fnd(n) {
			t.Errorf("%s keep %s from being accepted, want %s", ids, id, fnd(n))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// why fails unless each part of why the Finding is open says what want says at its place.
func (r *triage) why(t *testing.T, n int, want ...string) {
	t.Helper()
	if err := r.rig.Published.Read(func(v *store.View) error {
		got, err := findings.Why(ctx, v, fnd(n))
		if !slices.EqualFunc(got, want, strings.Contains) {
			t.Errorf("%q, want %q", got, want)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// damaged is what is published by now, but that a record can't be read.
func (r *triage) damaged(t *testing.T, id string) *store.View {
	t.Helper()
	path := filepath.Join(t.TempDir(), "damaged")
	err := r.rig.db.Copy(ctx, path)
	raw, _ := sql.Open("sqlite", path)
	_, undamaged := raw.Exec("UPDATE record_content SET bytes = x'7b' WHERE digest IN (SELECT content FROM record_revision WHERE record_id = ?)", id)
	v, unopened := store.OpenView(ctx, path)
	if err = errors.Join(err, undamaged, raw.Close(), unopened); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Discard() })
	return v
}

// plan is the Planning Record that a Finding is about.
func (r *triage) plan(t *testing.T, n int) store.Ref {
	return store.Ref{Kind: "planning_record", ID: text(at(r.published(t, fnd(n))["scopes"].([]any)[0], "id")), Revision: 1}
}

// proof saves Verification Evidence n of this origin about a Work Item, with a file of its own, and returns its ID.
func (r *triage) proof(t *testing.T, n int, about store.Ref, origin string) string {
	t.Helper()
	file := r.published(t, r.pkg)["manifest"]
	a := like(t, "worker_attempt", 0, n, object{"work_item": named("work_item", about.ID), "inputs": []any{}, "outputs": []any{}, "input_artifacts": []any{}, "manifest": file, "state": "TERMINATED",
		"terminal_result": "COMPLETED", "cancellation": nil, "evidence": []any{}, "predecessor": nil})
	e := like(t, "verification_evidence", 0, n, object{"origin": origin, "producer": object{"worker_attempt": named("worker_attempt", bundletest.ID("att", n)), "manifest": file}})
	s := e["subject"].(object)
	plan := store.Ref{Kind: "verification_plan", ID: text(r.owned(t, "verification_plan", about.ID)[0]["id"]), Revision: 1}
	maps.Copy(s, object{"work_item": exact(about), "repository": named("repository", bundletest.ID("repo", 1)), "baselines": []any{r.published(t, about.ID)["delivery_baseline"]}, "verification_plan": exact(plan)})
	delete(s, "validation_targets")
	e["scope"].(object)["requirements"] = []any{}
	r.n++
	r.write(t, r.n, a, stored(e, at(r.published(t, r.pkg)["files"].([]any)[n%5], "artifact")).(object))
	return text(e["id"])
}

// confirmed saves a review of the second Work Item that says that these Findings are so.
func (r *triage) confirmed(t *testing.T, n int, attempt string, findings ...int) {
	t.Helper()
	all := []any{}
	for _, i := range findings {
		all = append(all, named("finding", fnd(i)))
	}
	r.save(t, "review_result", n, object{"work_item": exact(item(2)), "attempt": named("worker_attempt", attempt), "baselines": []any{r.published(t, wi(2))["delivery_baseline"]},
		"profiles": []any{exact(store.Ref{Kind: "policy", ID: bundletest.ID("pol", 1), Revision: 1})}, "quality_results": []any{}, "workflow_results": []any{}, "conformance_results": []any{}, "evidence": object{"accepted": []any{}, "new": []any{}},
		"findings": all, "probes": []any{}, "prior_findings": []any{}})
}

func item(n int) store.Ref { return store.Ref{Kind: "work_item", ID: wi(n), Revision: 1} }

func TestAFindingStaysOpenWhateverIsDecided(t *testing.T) {
	r := tracked(t)
	r.reported(t, 1, wi(2), object{"blocks": []any{exact(item(2))}}) // said once, though it is about it too
	r.reported(t, 2, wi(2), object{"proposal": "FOLLOW_UP", "blocks": []any{exact(item(2))}})
	step := func(want string) func(publication.Answer, error) {
		return func(a publication.Answer, err error) {
			t.Helper()
			told(t, want, a, err)
			r.holds(t, wi(2), 1, 2) // whatever was decided
		}
	}
	r.why(t, 1, "waits for triage", "holds up "+wi(2))
	first := r.published(t, fnd(1))
	step("needs a reason")(r.Hold(ctx, r.command(), r.of(t, 1)[0], " ", "u"))
	step("needs a reason")(r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", ""))
	if f := r.published(t, fnd(1)); !reflect.DeepEqual(f, first) {
		t.Error("a refusal changed it:", f)
	}
	hold, of := r.command(), r.of(t, 1)[0]
	for range 2 { // the first reply was lost
		step("")(r.Hold(ctx, hold, of, "too small", "when more is known"))
	}
	if f := r.published(t, fnd(1)); f["treatment"] != findings.Held || f["hold_reason"] != "too small" || f["reconsideration"] != "when more is known" || f["claim"] != "claim 1" {
		t.Error(f)
	}
	r.why(t, 1, "is held: too small. It comes back: when more is known", "holds up "+wi(2))
	if _, err := r.Hold(ctx, hold, of, "another", "when more is known"); !errors.Is(err, publication.ErrConflict) {
		t.Error("the same command with another reason:", err)
	}
	if _, err := r.Hold(ctx, hold, r.of(t, 2)[0], "too small", "when more is known"); !errors.Is(err, publication.ErrConflict) {
		t.Error("the same command for another Finding:", err)
	}
	another := hold
	another.Actor = bundletest.ID("act", 99)
	if a, err := r.Hold(ctx, another, of, "too small", "when more is known"); !errors.Is(err, publication.ErrConflict) || !reflect.ValueOf(a).IsZero() {
		t.Error("the same command from another actor:", a, err)
	}
	step("can't follow")(r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", "u"))
	step("STALE_REVISION: " + fnd(1) + " is at revision 2, and not at 1")(r.Reconsider(ctx, r.command(), []findings.Of{of}, "r"))
	step("needs a reason")(r.Reconsider(ctx, r.command(), r.of(t, 1), " "))
	step("named twice")(r.Reconsider(ctx, r.command(), r.of(t, 1, 1), "r"))
	step("INVALID_CONTENT: no Finding is named")(r.Reconsider(ctx, r.command(), nil, "r"))
	step("can't follow")(r.Reconsider(ctx, r.command(), r.of(t, 1, 2), "r")) // all or none
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 1), "more is known"))
	if f := r.published(t, fnd(1)); f["treatment"] != findings.Awaiting || f["hold_reason"] != nil || f["reconsideration"] != nil || f["reconsidered"] != "more is known" {
		t.Error(f)
	}
	step("")(r.Hold(ctx, r.command(), r.of(t, 2)[0], "r", "u"))
	step("")(r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", "u"))
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 1, 2), "both")) // at revisions 4 and 2
	for _, now := range r.of(t, 1, 2) {
		if f := r.published(t, now.ID); f["reconsidered"] != "both" || f["treatment"] != findings.Awaiting || now.Revision != map[string]int64{fnd(1): 5, fnd(2): 3}[now.ID] {
			t.Error(f)
		}
	}
	step("there is no Finding")(r.Hold(ctx, r.command(), findings.Of{ID: wi(2), Revision: 1}, "r", "u"))
	step("there is no Finding")(r.Hold(ctx, r.command(), findings.Of{ID: fnd(9), Revision: 1}, "r", "u"))
	said := map[string]int{}
	for _, event := range r.said(t, "finding.") {
		said[event]++
	}
	if want := map[string]int{"finding.hold": 3, "finding.hold.refused": 5, "finding.reconsider": 3, "finding.reconsider.refused": 5}; !maps.Equal(said, want) {
		t.Errorf("events %v, want %v", said, want)
	}
	for name, one := range findings.Types("elsewhere") {
		if !slices.Equal(one.Needs, []string{findings.HoldType, findings.GroupType, findings.PlanType, findings.WorkType, findings.FixedType, findings.SameType, findings.BackType, "elsewhere"}) {
			t.Error(name, "doesn't wait for each of the others:", one.Needs)
		}
	}
}

func TestAGroupMovesTogether(t *testing.T) {
	r := tracked(t)
	r.reported(t, 1, wi(2), object{"blocks": nil}) // only by what it is about
	r.reported(t, 2, wi(2), object{"proposal": "FOLLOW_UP", "blocks": []any{exact(item(3))}})
	step := func(want string) func(publication.Answer, error) {
		return func(a publication.Answer, err error) {
			t.Helper()
			told(t, want, a, err)
			r.holds(t, wi(2), 1) // whatever was decided
			r.holds(t, wi(3), 2)
		}
	}
	plan := r.plan(t, 1)
	step("more than one")(r.Group(ctx, r.command(), r.of(t, 1)))
	step("named twice")(r.Group(ctx, r.command(), r.of(t, 1, 1)))
	step("")(r.Group(ctx, r.command(), r.of(t, 1, 2)))
	r.why(t, 1, "is grouped with "+fnd(2)+",", "holds up "+wi(2))
	r.why(t, 2, "is grouped with "+fnd(1)+",", "holds up "+wi(3))
	step("can't follow")(r.Group(ctx, r.command(), r.of(t, 1, 2)))
	step("move together")(r.Reconsider(ctx, r.command(), r.of(t, 1), "r"))
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 1, 2), "r"))
	step("")(r.Group(ctx, r.command(), r.of(t, 1, 2)))
	step("move together")(r.Plan(ctx, r.command(), r.of(t, 2), plan))
	step("can't follow")(r.Work(ctx, r.command(), r.of(t, 1)[0], []store.Ref{item(3)}))
	step("there is no planning_record")(r.Plan(ctx, r.command(), r.of(t, 1, 2), item(3)))
	step("there is no planning_record")(r.Plan(ctx, r.command(), r.of(t, 1, 2), store.Ref{Kind: "planning_record", ID: wi(3), Revision: 1}))
	step("there is no planning_record")(r.Plan(ctx, r.command(), r.of(t, 1, 2), store.Ref{Kind: "work_item", ID: plan.ID, Revision: 1}))
	step("at revision 2")(r.Plan(ctx, r.command(), r.of(t, 1, 2), store.Ref{Kind: plan.Kind, ID: plan.ID, Revision: 2}))
	step("at revision 0")(r.Plan(ctx, r.command(), r.of(t, 1, 2), store.Ref{Kind: plan.Kind, ID: plan.ID}))
	step("")(r.Plan(ctx, r.command(), r.of(t, 1, 2), plan))
	r.why(t, 1, "no Work Item is linked", "holds up")
	step("none is named")(r.Work(ctx, r.command(), r.of(t, 1)[0], nil))
	step("there is no work_item")(r.Work(ctx, r.command(), r.of(t, 1)[0], []store.Ref{plan}))
	step("")(r.Work(ctx, r.command(), r.of(t, 1)[0], []store.Ref{item(3)}))
	step("linked to these already")(r.Work(ctx, r.command(), r.of(t, 1)[0], []store.Ref{item(3)}))
	step("")(r.Work(ctx, r.command(), r.of(t, 1)[0], []store.Ref{item(3), item(4)})) // it takes two fixes
	r.why(t, 1, wi(3)+" is PROPOSED", wi(4)+" is PROPOSED", "holds up")
	r.state(t, "INTEGRATED", 3)
	r.why(t, 1, wi(4)+" is PROPOSED", "holds up")
	if got, err := findings.Why(ctx, r.damaged(t, wi(4)), fnd(1)); err == nil || got != nil {
		t.Error("a Work Item that can't be read is no reason less:", got, err)
	}
	r.state(t, "CANCELLED", 4)
	r.why(t, 1, wi(4)+" is CANCELLED", "holds up")
	r.state(t, "INTEGRATED", 4)
	r.why(t, 1, "nobody has shown yet", "holds up")
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 1), "it still happens"))
	if f := r.published(t, fnd(1)); f["treatment"] != findings.Awaiting || f["links"] != nil || f["batch"] != nil {
		t.Error(f)
	}
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 2), "it needs no plan")) // planned
	r.set(t, fnd(1), object{"treatment": findings.Resolved, "duplicate_of": named("finding", fnd(2)), "closure": object{"authority": named("actor", command(1).Actor), "rationale": "r", "evidence": r.published(t, fnd(1))["evidence"]}})
	r.why(t, 1, fnd(2)+" waits", "holds up "+wi(3))                      // as the one that stands for it
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 1), "it came back")) // and holds up the same again
	if f := r.published(t, fnd(1)); f["closure"] != nil || f["duplicate_of"] != nil {
		t.Error(f)
	}
}

func TestNoStepIsLeftOut(t *testing.T) {
	r := tracked(t)
	for n := range 3 {
		r.reported(t, n+1, wi(2), nil)
	}
	step := func(want string) func(publication.Answer, error) {
		return func(a publication.Answer, err error) { t.Helper(); told(t, want, a, err) }
	}
	step("can't follow")(r.Work(ctx, r.command(), r.of(t, 1)[0], []store.Ref{item(3)}))
	step("")(r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", "u"))
	step("can't follow")(r.Group(ctx, r.command(), r.of(t, 1, 2)))
	step("can't follow")(r.Plan(ctx, r.command(), r.of(t, 1), r.plan(t, 1)))
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 1), "r"))
	step("")(r.Group(ctx, r.command(), r.of(t, 1, 2, 3)))
	step("move together")(r.Plan(ctx, r.command(), r.of(t, 1, 2), r.plan(t, 1)))
	r.set(t, fnd(1), object{"treatment": findings.Authority})
	r.why(t, 1, "waits for somebody with the authority", "holds up")
}

func TestOnlyFinishedAndProvedWorkSettlesAFinding(t *testing.T) {
	r := tracked(t)
	r.reported(t, 1, wi(2), nil)
	fixed := func(want, rationale string, evidence ...string) {
		t.Helper()
		a, err := r.Fixed(ctx, r.command(), r.of(t, 1)[0], rationale, evidence)
		told(t, want, a, err)
		if want != "" {
			r.holds(t, wi(2), 1)
		}
	}
	fixed("can't follow", "r")
	a, err := r.Plan(ctx, r.command(), r.of(t, 1), r.plan(t, 1))
	told(t, "", a, err)
	a, err = r.Work(ctx, r.command(), r.of(t, 1)[0], []store.Ref{item(3), item(4)})
	told(t, "", a, err)
	third, fourth, own := r.proof(t, 3, item(3), "REVIEWER"), r.proof(t, 4, item(4), "CI"), r.proof(t, 5, item(4), "IMPLEMENTER")
	r.state(t, "INTEGRATED", 3)
	r.state(t, "CANCELLED", 4)
	fixed(wi(4)+" is CANCELLED", "r", third, fourth)
	r.state(t, "INTEGRATED", 4)
	fixed("no evidence is named for "+wi(4), "r", third)
	fixed("no evidence is named for "+wi(4), "r", third, own)
	fixed("there is no evidence", "r", third, fourth, fnd(1))
	fixed("there is no evidence", "r", third, fourth, "ev")
	fixed("needs a reason", " ", third, fourth)
	c, of := r.command(), r.of(t, 1)[0]
	a, err = r.Fixed(ctx, c, of, "both are in", []string{third, fourth})
	told(t, "", a, err)
	if _, err := r.Fixed(ctx, c, of, "both are in", []string{third}); !errors.Is(err, publication.ErrConflict) {
		t.Error("the same command with other evidence:", err)
	}
	r.holds(t, wi(2))
	r.why(t, 1)
	f := r.published(t, fnd(1))
	if c := f["closure"].(object); f["treatment"] != findings.Resolved || c["rationale"] != "both are in" || at(c, "authority", "id") != command(1).Actor || !reflect.DeepEqual(c["evidence"], []any{r.published(t, third)["artifact"], r.published(t, fourth)["artifact"]}) || len(f["links"].([]any)) != 3 {
		t.Error(f)
	}
	a, err = r.Fixed(ctx, r.command(), r.of(t, 1)[0], "r", []string{third, fourth})
	told(t, "can't follow", a, err)
	a, err = r.Reconsider(ctx, r.command(), r.of(t, 1), "it still happens")
	told(t, "", a, err)
	r.holds(t, wi(2), 1) // the same again
	if f := r.published(t, fnd(1)); f["closure"] != nil || f["links"] != nil {
		t.Error(f)
	}
}

// same closes Finding n for another one.
func (r *triage) same(t *testing.T, want string, n, survivor int) {
	t.Helper()
	a, err := r.Duplicate(ctx, r.command(), r.of(t, n)[0], r.of(t, survivor)[0], "the same defect")
	told(t, want, a, err)
}

func TestADuplicateGoesOnHoldingWhatItHeld(t *testing.T) {
	r := tracked(t)
	vt, record := store.Ref{Kind: "validation_target", ID: bundletest.ID("vt", 1), Revision: 1}, store.Ref{Kind: "planning_record", ID: bundletest.ID("plr", 9), Revision: 1}
	r.reported(t, 1, wi(2), object{"blocks": []any{exact(vt)}, "validation_targets": []any{exact(vt)}, "scopes": []any{exact(record)}, "violated": []any{exact(item(5))}}, like(t, "planning_record", 0, 9, nil))
	r.reported(t, 2, wi(3), object{"proposal": "FOLLOW_UP", "blocks": nil, "validation_targets": nil})
	r.holds(t, wi(2), 1)
	r.holds(t, vt.ID, 1)
	r.same(t, "named twice", 1, 1)
	a, err := r.Duplicate(ctx, r.command(), r.of(t, 1)[0], findings.Of{ID: fnd(2), Revision: 2}, "the same")
	told(t, "and not at 2", a, err)
	r.same(t, "keeps "+wi(2)+" from being accepted", 1, 2) // what comes later keeps nothing from it
	r.reported(t, 7, wi(3), nil)
	r.same(t, "keeps "+wi(2)+" from being accepted", 1, 7) // nor does one about other work
	r.reported(t, 9, wi(3), object{"treatment": findings.InWork, "links": []any{exact(item(3))}})
	r.same(t, "keeps "+wi(3)+" from being accepted", 7, 9) // nor one that the same work is to settle
	r.reported(t, 8, wi(2), nil)
	r.same(t, "", 8, 1)
	r.keeps(t, wi(2), 1)
	r.state(t, "MERGE_PENDING", 2)
	r.same(t, "keeps "+wi(2)+" from being accepted", 1, 7)
	r.state(t, "INTEGRATED", 2) // where nothing is left to keep
	a, err = r.Duplicate(ctx, r.command(), r.of(t, 1)[0], r.of(t, 2)[0], "")
	told(t, "needs a reason", a, err)
	r.holds(t, wi(2), 1)
	a, err = r.Hold(ctx, r.command(), r.of(t, 2)[0], "r", "u")
	told(t, "", a, err)
	r.same(t, "can't follow", 2, 1) // only one that awaits triage is closed so
	r.same(t, "", 1, 2)             // for whichever is open
	r.holds(t, wi(2), 2)
	r.holds(t, vt.ID, 2)
	f, s := r.published(t, fnd(1)), r.published(t, fnd(2))
	if f["treatment"] != findings.Resolved || at(f, "duplicate_of", "id") != fnd(2) || at(f, "closure", "rationale") != "the same defect" || s["treatment"] != findings.Held || s["proposal"] != "FOLLOW_UP" ||
		len(s["scopes"].([]any)) != 2 || len(s["validation_targets"].([]any)) != 1 || !slices.Contains(listed(s["violated"]), wi(5)) {
		t.Error(f, s)
	}
	r.why(t, 1, fnd(2)+" is held", fnd(2)+" holds up "+vt.ID, fnd(2)+" holds up "+wi(2))
	a, err = r.Reconsider(ctx, r.command(), r.of(t, 2), "r")
	told(t, "", a, err)
	r.reported(t, 3, wi(2), nil)
	r.same(t, "can't follow", 3, 1) // which is resolved
	r.same(t, "", 2, 3)
	r.holds(t, wi(2), 3)
	r.why(t, 1, fnd(3)+" waits", "holds up "+vt.ID, "holds up "+wi(2))
	// What a Finding is about is held up too, and only another one about it does the same.
	about := store.Ref{Kind: "review_package", ID: r.pkg, Revision: 1}
	r.reported(t, 4, wi(4), object{"subject": exact(about)})
	r.same(t, "holds up "+r.pkg+", and "+fnd(3)+" wouldn't", 4, 3)
	r.reported(t, 5, wi(4), object{"subject": exact(about), "proposal": "FOLLOW_UP"})
	r.same(t, "holds up "+r.pkg, 4, 5)
	r.reported(t, 6, wi(4), object{"subject": exact(about)})
	r.same(t, "", 4, 6)
	r.holds(t, r.pkg, 6)
}

// listed are the IDs in a list of references.
func listed(refs any) (out []string) {
	for _, ref := range refs.([]any) {
		out = append(out, text(at(ref, "id")))
	}
	return out
}

func TestACorrectionNeverWaitsInTriage(t *testing.T) {
	r := tracked(t)
	r.reported(t, 1, wi(2), object{"proposal": "CURRENT_CORRECTION", "work_item": named("work_item", wi(2))})
	r.reported(t, 2, wi(2), nil)
	a, err := r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", "u")
	told(t, "can't be held", a, err)
	a, err = r.Group(ctx, r.command(), r.of(t, 2, 1))
	told(t, "can't be grouped", a, err)
	a, err = r.Plan(ctx, r.command(), r.of(t, 1), r.plan(t, 1))
	told(t, "can't be planned", a, err)
	r.same(t, "has to be corrected", 1, 2)
	r.reported(t, 3, wi(2), object{"work_item": named("work_item", wi(2))}) // which only has to be planned
	r.same(t, "has to be corrected", 1, 3)
	r.reported(t, 4, wi(2), object{"proposal": "CURRENT_CORRECTION", "work_item": named("work_item", wi(3))}) // with other work
	r.reported(t, 6, wi(3), nil)
	r.same(t, "has to be corrected", 1, 4)
	r.state(t, "CANCELLED", 3)
	r.same(t, "", 6, 2) // whose work is given up
	r.reported(t, 5, wi(2), object{"proposal": "CURRENT_CORRECTION", "work_item": named("work_item", wi(2))})
	r.same(t, "", 1, 5)
}

// What an Implementer says about its own work holds up nothing, and isn't lost, until a Reviewer has judged it.
func TestAnImplementersOwnWord(t *testing.T) {
	r := tracked(t)
	r.proof(t, 20, item(2), "REVIEWER")
	by := named("worker_attempt", bundletest.ID("att", 20))
	mine := func(n, about int, role string, more object) {
		t.Helper()
		more["work_item"], more["producer"] = named("work_item", wi(about)), object{"worker_attempt": by, "role": role}
		r.reported(t, n, wi(about), more)
	}
	for n, role := range []string{"IMPLEMENTER", "REBASER"} {
		mine(n+1, 2, role, object{"proposal": "CURRENT_CORRECTION", "blocks": nil})
		a, err := r.Hold(ctx, r.command(), r.of(t, n+1)[0], "r", "u")
		told(t, "", a, err)
		r.why(t, n+1, "is held", "only an Implementer's word")
	}
	r.holds(t, wi(2))
	mine(3, 2, "REVIEWER", object{})
	mine(4, 2, "IMPLEMENTER", object{"blocks": []any{exact(item(3))}})
	r.holds(t, wi(2), 3)
	r.holds(t, wi(3), 4) // what it names itself
	r.same(t, "only an Implementer's word", 3, 4)
	mine(5, 3, "REVIEWER", object{})
	mine(6, 2, "REVIEWER", object{"proposal": "FOLLOW_UP"})
	r.same(t, "no Reviewer has judged", 4, 5)
	r.same(t, "no Reviewer has judged", 4, 6)
	mine(7, 2, "IMPLEMENTER", object{})
	mine(10, 2, "IMPLEMENTER", object{"treatment": findings.InWork, "links": []any{exact(item(2))}})
	r.same(t, "", 7, 10)                                       // the same Reviewer is given that one
	mine(8, 2, "IMPLEMENTER", object{"proposal": "FOLLOW_UP"}) // which no Reviewer is given
	r.why(t, 8, "waits for triage")
	r.same(t, "", 8, 5)
	mine(9, 3, "IMPLEMENTER", object{})
	r.state(t, "ACCEPTED", 3)
	r.same(t, "", 9, 6) // it was judged, and goes on as something for later
	r.confirmed(t, 1, bundletest.ID("att", 20), 1, 4)
	r.holds(t, wi(2), 1, 3, 4)
	r.why(t, 4, "waits for triage", "holds up "+wi(3), "holds up "+wi(2))
	r.same(t, "", 3, 4)
	a, err := r.Reconsider(ctx, r.command(), r.of(t, 1), "a Reviewer says so too")
	told(t, "", a, err)
	a, err = r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", "u")
	told(t, "can't be held", a, err)
}

func TestNothingIsDecidedUnderAReview(t *testing.T) {
	r := tracked(t)
	mine := object{"work_item": named("work_item", wi(2))}
	r.reported(t, 1, wi(2), mine)
	r.reported(t, 2, wi(3), object{"work_item": named("work_item", wi(3))})
	r.reported(t, 3, wi(2), object{"work_item": named("work_item", wi(2)), "proposal": "FOLLOW_UP"})
	r.reported(t, 4, wi(2), mine)
	r.reported(t, 5, wi(2), nil) // which belongs to what it is about
	hold := func(want string, n int) {
		t.Helper()
		a, err := r.Hold(ctx, r.command(), r.of(t, n)[0], "r", "u")
		told(t, want, a, err)
	}
	attempt := func(n int, role, contract string) string {
		r.save(t, "worker_attempt", n, object{"work_item": named("work_item", wi(2)), "inputs": []any{}, "outputs": []any{}, "input_artifacts": []any{}, "manifest": r.published(t, r.pkg)["manifest"], "state": "ADMITTED",
			"role": role, "role_contract": "role." + strings.ToLower(role) + "/v2", "job_contract": contract, "terminal_result": nil, "cancellation": nil, "evidence": []any{}, "predecessor": nil})
		return bundletest.ID("att", n)
	}
	attempt(20, "IMPLEMENTER", "implement.change/v2") // who isn't asked about Findings
	first := attempt(21, "REVIEWER", "review.candidate/v2")
	for _, now := range []object{{}, {"state": "RUNNING"}, {"state": "DRAINING"}, {"state": "TERMINATED", "terminal_result": "COMPLETED"}} { // at last nobody judged it yet
		r.set(t, first, now)
		hold("is before a Reviewer", 1)
		hold("is before a Reviewer", 5)
	}
	a, err := r.Group(ctx, r.command(), r.of(t, 2, 1))
	told(t, fnd(1)+" is before a Reviewer", a, err)
	blind := findings.Tracker{Lane: importer(t, r.rig.db, r.damaged(t, first)).Lane}
	if a, err := blind.Hold(ctx, r.command(), r.of(t, 1)[0], "r", "u"); err == nil || a.Disposition != "" {
		t.Error("whether a Reviewer has it can't be read:", a, err)
	}
	hold("", 2)
	hold("", 3)
	r.reported(t, 6, wi(3), nil)
	a, err = r.Duplicate(ctx, r.command(), r.of(t, 6)[0], r.of(t, 1)[0], "the same")
	told(t, fnd(1)+" is before a Reviewer", a, err) // the one that stands for it would change too
	r.confirmed(t, 1, first, 1)
	hold("", 1)
	second := attempt(22, "REVIEWER", "review.candidate/v2")
	r.set(t, second, object{"state": "TERMINATED", "terminal_result": "COMPLETED"})
	hold("is before a Reviewer", 4)
	r.set(t, second, object{"terminal_result": "FAILED"}) // nothing to judge
	hold("", 4)
	third := attempt(23, "REVIEWER", "review.candidate/v2")
	hold("is before a Reviewer", 5)
	of := object{"work_item": exact(item(2)), "attempt": named("worker_attempt", third)}
	r.n++
	r.write(t, r.n, like(t, "candidate", 1, 1, of), like(t, "incomplete_review", 0, 1, of))
	hold("", 5)
}

func TestWhatBelongsTogetherIsOfOneProject(t *testing.T) {
	r := tracked(t)
	r.reported(t, 1, wi(2), nil)
	other := r.published(t, text(at(r.published(t, fnd(1))["project"], "id")))
	other["id"], other["revision"] = bundletest.ID("prj", 9), json.Number("1")
	delete(other, "provenance")
	r.reported(t, 2, wi(2), object{"project": named("project", bundletest.ID("prj", 9))}, other)
	a, err := r.Group(ctx, r.command(), r.of(t, 1, 2))
	told(t, "are of different projects", a, err)
	a, err = r.Plan(ctx, r.command(), r.of(t, 2), r.plan(t, 1))
	told(t, "are of different projects", a, err)
	r.same(t, "are of different projects", 1, 2)
}
