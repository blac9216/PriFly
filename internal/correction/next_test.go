//go:build linux

package correction

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

type (
	object = map[string]any
	list   = []any
)

var (
	ctx        = context.Background()
	tid        = attempttest.ID
	at         = attempttest.At
	wi         = tid("wi", 1)
	att1, att3 = tid("att", 1), tid("att", 3)
	cnd1       = candidate.Candidate{Ref: store.Ref{ID: tid("cnd", 1)}} // its ID is all that is compared
	nothing    = []string{"nothing was run", "and nothing is said"}
)

// rig is a published database, whose Work Item 1 is being implemented. Its attempt 1 is over, and was told the plan.
type rig struct {
	*testing.T
	*attempttest.DB
	*Chooser
	n     int
	owner error  // what the owner's command says
	asked string // the attempt that it was asked about last
}

func begin(t *testing.T) *rig {
	r := &rig{T: t, DB: attempttest.Begin(t, map[string]publication.Type{}), owner: candidate.ErrNotYet}
	r.Chooser = &Chooser{Owner: func(_ context.Context, _ *store.View, attempt string) error { r.asked = attempt; return r.owner }}
	evidence := r.first("verification_evidence", 0, tid("evd", 1), nil)
	of, scope := evidence["subject"].(object), evidence["scope"].(object)
	of["work_item"], of["verification_plan"], of["baselines"], scope["requirements"] = exact("work_item", wi, 1), exact("verification_plan", tid("vpl", 1), 1), list{exact("delivery_baseline", tid("dbl", 1), 1)}, list{exact("requirement", tid("req", 1), 1)}
	r.put(r.first("verification_plan", 0, tid("vpl", 1), nil), evidence)
	r.item("IMPLEMENTING")
	r.put(r.with(tid("att", 1), object{"state": "TERMINATED", "terminal_result": "COMPLETED"}))
	return r
}

// put saves the next revision of each record, all in one command.
func (r *rig) put(recs ...object) {
	r.Helper()
	r.n++
	if _, err := r.Lane.Submit(ctx, attempttest.Command(1000+r.n), func(*store.View) (w store.Write, _ error) {
		for _, rec := range recs {
			candidate.Save(&w, rec)
		}
		w.Proofs = w.Needs()
		return w, nil
	}); err != nil {
		r.Fatal(err)
	}
}

// with is a record as it is now, with set. A nil leaves the member out.
func (r *rig) with(id string, set object) (rec object) {
	r.Helper()
	if err := r.Published.Read(func(v *store.View) (err error) { rec, err = candidate.Record(ctx, v, id); return err }); err != nil {
		r.Fatal(err)
	}
	maps.Copy(rec, set)
	maps.DeleteFunc(rec, func(_ string, v any) bool { return v == nil })
	return rec
}

// first is the store's fixture n of a kind, to be saved with set as its first revision.
func (r *rig) first(kind string, n int, id string, set object) object {
	rec := attempttest.Fixture(r.T, kind, n, id, set)
	rec["revision"] = json.Number("0")
	return rec
}

func exact(kind, id string, revision any) object {
	return object{"kind": kind, "id": id, "revision": revision}
}

func (r *rig) item(state string) {
	r.Helper()
	r.put(r.with(wi, object{"state": state}))
}

// attempt saves another attempt for Work Item 1, which is over with this result.
func (r *rig) attempt(n int, result string, set object) {
	r.Helper()
	rec := r.with(tid("att", 1), object{"id": tid("att", n), "revision": json.Number("0"), "terminal_result": result})
	maps.Copy(rec, set)
	r.put(rec)
}

// judged saves candidate n, with this verdict on attempt n.
func (r *rig) judged(n int, verdict string) {
	r.Helper()
	fixture := map[string]int{candidate.Admitted: 0, candidate.Incomplete: 1, candidate.Unchecked: 2}[verdict]
	set := object{"work_item": exact("work_item", wi, 1), "attempt": at("worker_attempt", "att", n)}
	if verdict != candidate.Admitted {
		set["missing"] = list{"nothing was run", "and nothing is said"}
	}
	r.put(r.first("candidate", fixture, tid("cnd", n), set))
}

func (r *rig) next(item string) (step Step, withdraw []string, err error) {
	_ = r.Published.Read(func(v *store.View) error { step, withdraw, err = r.Next(ctx, v, item); return nil })
	return step, withdraw, err
}

// gives wants this step next, and that these merges are withdrawn first.
func (r *rig) gives(want Step, withdraw ...string) {
	r.Helper()
	want.Item = wi
	step, merges, err := r.next(wi)
	if of := step.Of.ID; of != want.Of.ID || of != "" && step.Of.Attempt.ID != step.Pattern {
		r.Errorf("of %+v, want %q", step.Of, want.Of.ID)
	}
	step.Of, want.Of = candidate.Candidate{}, candidate.Candidate{}
	if err != nil || !reflect.DeepEqual(step, want) || !reflect.DeepEqual(merges, withdraw) {
		r.Errorf("%+v, after %q: %v, want\n%+v, after %q", step, merges, err, want, withdraw)
	}
}

// waits wants that nothing starts, for this reason.
func (r *rig) waits(why string) {
	r.Helper()
	step, merges, err := r.next(wi)
	if want := wi + ": " + why + ": " + candidate.ErrNotYet.Error(); !errors.Is(err, candidate.ErrNotYet) || err.Error() != want && err.Error() != why+": "+candidate.ErrNotYet.Error() {
		r.Errorf("%v, want %s", err, want)
	}
	if !reflect.DeepEqual(step, Step{}) || merges != nil {
		r.Errorf("%+v %q beside %v", step, merges, err)
	}
}

func TestAnAttemptThatGaveNothing(t *testing.T) {
	r := begin(t)
	r.waits("the result of " + att1 + " is not judged")
	r.judged(1, candidate.Incomplete)
	again := Step{Job: Again, After: att1, Last: att1, Pattern: att1, Lacks: nothing}
	r.gives(again)

	r = begin(t)
	r.judged(1, candidate.Unchecked)
	if _, _, err := r.next(wi); !errors.Is(err, candidate.ErrNotYet) || r.asked != att1 {
		t.Error(err, r.asked)
	}
	r.owner = nil
	r.gives(again)

	for _, result := range []string{"FAILED", "INTERRUPTED"} {
		r.put(r.with(att1, object{"terminal_result": result}))
		again.Lacks, r.owner = []string{att1 + " ended with no result: it is " + result}, candidate.ErrNotYet
		r.gives(again)
	}
	r.put(r.with(att1, object{"terminal_result": "CANCELLED"}))
	r.asked = ""
	if _, _, err := r.next(wi); !errors.Is(err, candidate.ErrNotYet) || r.asked != att1 {
		t.Error(err, r.asked)
	}
	r.owner = nil
	again.Lacks = []string{att1 + " was cancelled"}
	r.gives(again)
	r.owner = errors.New("lost")
	if step, _, err := r.next(wi); !errors.Is(err, r.owner) || errors.Is(err, candidate.ErrNotYet) || step.Job != "" {
		t.Error(step, err)
	}
}

// The last attempt is the one that was admitted last, whatever its ID.
func TestTheLastAttempt(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Incomplete)
	r.attempt(9, "FAILED", nil)
	r.attempt(3, "INTERRUPTED", nil)
	r.put(r.with(tid("att", 9), nil)) // a later revision of an earlier one
	r.gives(Step{Job: Again, After: att3, Last: att3, Pattern: att3, Lacks: []string{att3 + " ended with no result: it is INTERRUPTED"}})
	r.attempt(4, "FAILED", object{"work_item": at("work_item", "wi", 2)}) // of another Work Item
	r.gives(Step{Job: Again, After: att3, Last: att3, Pattern: att3, Lacks: []string{att3 + " ended with no result: it is INTERRUPTED"}})
	r.put(r.with(tid("att", 9), object{"state": "DRAINING", "terminal_result": nil}))
	r.waits(tid("att", 9) + " is DRAINING")
}

func TestACandidateNeedsAReviewer(t *testing.T) {
	r := begin(t)
	r.item("IN_REVIEW")
	r.waits("it has no candidate")
	r.judged(1, candidate.Admitted)
	fresh := Step{Job: Review, Last: att1, Pattern: att1, Of: cnd1}
	r.gives(fresh)
	r.attempt(3, "FAILED", object{"inputs": list{exact("candidate", tid("cnd", 1), 1)}}) // which isn't a Reviewer's
	fresh.Last = att3
	r.gives(fresh)
	r.item("IMPLEMENTING")
	r.waits("what follows a correction is not decided yet")
	r.item("IN_REVIEW")
	r.attempt(4, "FAILED", object{"role": "REVIEWER", "role_contract": "role.reviewer/v2", "job_contract": "review.candidate/v2", "inputs": list{exact("candidate", tid("cnd", 1), 1)}})
	r.waits("what follows a review is not decided yet")
}

func TestWhatStartsNothing(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Incomplete)
	for _, state := range strings.Fields("PROPOSED READY INTEGRATED CANCELLED") {
		r.item(state)
		r.waits("it is " + state)
	}
	r.item("READY")
	r.put(r.with(att1, object{"work_item": at("work_item", "wi", 2)}))
	r.waits("nobody has worked on it, and its first attempt isn't chosen here")

	if _, _, err := r.next(tid("wi", 9)); err == nil || errors.Is(err, candidate.ErrNotYet) || !strings.Contains(err.Error(), tid("wi", 9)) {
		t.Error(err)
	}
}
