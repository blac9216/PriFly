//go:build linux

package correction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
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
	r := &rig{T: t, DB: attempttest.Begin(t, Types()), owner: candidate.ErrNotYet}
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
	if _, _, err := r.next(wi); !errors.Is(err, candidate.ErrNotYet) || r.asked != att1 || !strings.HasPrefix(err.Error(), wi+": "+att1+" gave a result that nobody could judge: ") {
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
	if _, _, err := r.next(wi); !errors.Is(err, candidate.ErrNotYet) || r.asked != att1 || !strings.HasPrefix(err.Error(), wi+": "+att1+" was cancelled: ") {
		t.Error(err, r.asked)
	}
	owner := r.Chooser.Owner
	r.Chooser.Owner = nil
	r.waits(att1 + " was cancelled: only the owner can have it go on") // and nobody can ask yet
	r.Chooser.Owner = owner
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

// reviewed has attempt n, a Reviewer's, say this of candidate c: a verdict, or "" for a review that isn't complete.
func (r *rig) reviewed(n, c int, verdict string) {
	r.Helper()
	r.item("IN_REVIEW")
	r.attempt(n, "COMPLETED", object{"role": "REVIEWER", "role_contract": "role.reviewer/v2", "job_contract": "review.candidate/v2", "inputs": list{exact("candidate", tid("cnd", c), 1)}})
	set := object{"work_item": exact("work_item", wi, 1), "attempt": at("worker_attempt", "att", n)}
	switch verdict {
	case "":
		set["candidate"], set["missing"] = exact("candidate", tid("cnd", c), 1), list{"nothing is said of O2"}
		r.put(r.first("incomplete_review", 0, tid("irv", n), set))
	case "CHANGES_REQUESTED", "APPROVED":
		if verdict != "APPROVED" {
			set["findings"] = list{at("finding", "fnd", 1)}
		}
		set["round"], set["verdict"], set["baselines"] = n, verdict, list{exact("delivery_baseline", tid("dbl", 1), 1)}
		r.put(r.first("review_result", 1, tid("rvr", n), set))
	}
}

// found saves Finding n, about Work Item 1.
func (r *rig) found(n int, set object) {
	r.Helper()
	all := object{"validation_targets": nil, "blocks": nil}
	maps.Copy(all, set)
	r.put(r.first("finding", 0, tid("fnd", n), all))
}

func (r *rig) settled(n int) {
	r.Helper()
	r.put(r.with(tid("fnd", n), object{"treatment": "RESOLVED", "closure": r.first("finding", 6, "", nil)["closure"]}))
}

// given has a released plan give Finding n to Work Item 1.
func (r *rig) given(n int) {
	r.Helper()
	r.put(r.with(tid("fnd", n), object{"treatment": "WORK_IN_PROGRESS", "links": list{exact("planning_record", tid("plr", 1), 1), exact("work_item", wi, 1)}}))
}

func finding(n int, revision int64) store.Ref {
	return store.Ref{Kind: "finding", ID: tid("fnd", n), Revision: revision}
}

func said(n int) store.Ref {
	return store.Ref{Kind: "review_result", ID: tid("rvr", n), Revision: 1}
}

func TestARequestForChanges(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Admitted)
	r.reviewed(3, 1, "not judged")
	r.found(1, nil)
	r.found(2, object{"proposal": "FOLLOW_UP"})
	r.waits("the review of " + att3 + " is not judged")
	r.reviewed(5, 1, "CHANGES_REQUESTED")
	want := Step{Job: Correct, After: att1, Last: tid("att", 5), Pattern: att1, Of: cnd1, Review: said(5), Findings: []store.Ref{finding(1, 1)}}
	r.gives(want)
	r.put(r.with(tid("fnd", 1), object{"claim": "said better"}))
	r.found(3, nil)
	want.Findings = []store.Ref{finding(1, 2), finding(3, 1)}
	r.gives(want)
	r.found(4, object{"proposal": "PLANNING_CHANGE", "work_item": nil, "subject": exact("work_item", wi, 1)})
	r.waits(tid("fnd", 4) + " asks for another plan, which no correction can give")
	r.given(4)
	r.gives(want) // and the correction isn't told that one

	r.item("IMPLEMENTING") // and it gives nothing: another correction, not a first implementation
	r.attempt(6, "FAILED", nil)
	want.Last, want.After, want.Lacks = tid("att", 6), tid("att", 6), []string{tid("att", 6) + " ended with no result: it is FAILED"}
	r.gives(want)
	r.attempt(4, "COMPLETED", nil)
	r.waits("the result of " + tid("att", 4) + " is not judged")
	r.judged(4, candidate.Incomplete)
	want.Last, want.After, want.Lacks = tid("att", 4), tid("att", 4), nothing
	r.gives(want)
	r.settled(1)
	r.settled(3)
	r.found(7, object{"proposal": "PLANNING_CHANGE"})
	r.given(7)
	r.waits(tid("rvr", 5) + " was the last review, and a released plan gave this work all that is open: " + tid("fnd", 4) + ", " + tid("fnd", 7) + ". Only a new Finding that asks for a correction starts one")
	r.found(8, nil)
	want.Findings = []store.Ref{finding(8, 1)}
	r.gives(want)
	for _, n := range []int{4, 7, 8} {
		r.settled(n)
	}
	r.waits(tid("rvr", 5) + " was the last review, and no Finding is open any more")
}

func TestAReviewThatGaveNothing(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Admitted)
	r.found(1, nil)
	r.reviewed(3, 1, "")
	want := Step{Job: Review, After: att3, Last: att3, Pattern: att1, Of: cnd1, Lacks: []string{"nothing is said of O2"}}
	r.gives(want)
	for _, result := range []string{"FAILED", "INTERRUPTED"} {
		r.put(r.with(att3, object{"terminal_result": result}))
		want.Lacks = []string{att3 + " ended with no result: it is " + result}
		r.gives(want)
	}
	r.put(r.with(att3, object{"terminal_result": "CANCELLED"}))
	if _, _, err := r.next(wi); !errors.Is(err, candidate.ErrNotYet) || r.asked != att3 {
		t.Error(err, r.asked)
	}
	r.owner, want.Lacks = nil, []string{att3 + " was cancelled"}
	r.gives(want)
}

// A review from the start goes on from nobody: work that was sent back unchanged, and a newer candidate.
func TestAReviewFromTheStart(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Admitted)
	r.found(1, nil)
	r.reviewed(3, 1, "APPROVED")
	want := Step{Job: Review, Last: att3, Pattern: att1, Of: cnd1}
	r.gives(want)
	r.attempt(5, "COMPLETED", nil)
	r.judged(5, candidate.Admitted)
	r.reviewed(6, 1, "CHANGES_REQUESTED") // of the older one
	want.Last, want.Pattern, want.Of = tid("att", 6), tid("att", 5), candidate.Candidate{Ref: store.Ref{ID: tid("cnd", 5)}}
	r.gives(want)
}

// accepted has Work Item 1 accepted after review 3, by certificate 1.
func accepted(t *testing.T) *rig {
	r := begin(t)
	r.judged(1, candidate.Admitted)
	r.reviewed(3, 1, "APPROVED")
	r.put(r.first("acceptance_certificate", 0, tid("crt", 1), object{"work_item": exact("work_item", wi, 1), "review": exact("review_result", tid("rvr", 3), 1)}))
	r.item("ACCEPTED")
	return r
}

// merge saves obligation n, which rests on this certificate.
func (r *rig) merge(n int, step, source string) {
	r.Helper()
	r.put(r.first("provider_obligation", 0, tid("pob", n), object{"source": exact("acceptance_certificate", source, 1), "conflict": fmt.Sprint("merge ", n), "step": "PREPARED", "armed_by": nil, "unknown": nil, "evidence": nil}))
	steps := map[string][]object{"FAILED": {{"evidence": "never sent"}}, "SEND_ARMED": {{"armed_by": 7}}, "UNKNOWN": {{"armed_by": 7}, {"unknown": "no reply"}}, "SUCCEEDED": {{"armed_by": 7}, {"evidence": "merged"}}}[step]
	for i, set := range steps {
		if set["step"] = "SEND_ARMED"; i == len(steps)-1 {
			set["step"] = step
		}
		r.put(r.with(tid("pob", n), set))
	}
}

func TestAcceptedWorkGoesBack(t *testing.T) {
	r := accepted(t)
	r.waits("it is ACCEPTED, and nothing has to change")
	r.item("MERGE_PENDING")
	r.found(9, object{"proposal": "PLANNING_CHANGE"})
	r.given(9)
	r.waits("it is MERGE_PENDING, and nothing has to change")
	r.found(1, nil)
	r.reviewed(5, 1, "") // the last review that said something counts
	r.reviewed(6, 1, "nothing")
	r.put(r.with(tid("att", 6), object{"terminal_result": "FAILED"}))
	want := Step{Job: Correct, After: att1, Last: tid("att", 6), Pattern: att1, Of: cnd1, Review: said(3), Findings: []store.Ref{finding(1, 1)}}
	for _, state := range []string{"ACCEPTED", "MERGE_PENDING"} {
		r.item(state)
		r.gives(want)
	}
	r.merge(2, "PREPARED", tid("crt", 1))
	r.merge(1, "PREPARED", tid("crt", 1))
	r.merge(3, "FAILED", tid("crt", 1))
	other := object{"work_item": exact("work_item", tid("wi", 2), 1), "attempt": at("worker_attempt", "att", 2), "baselines": list{exact("delivery_baseline", tid("dbl", 1), 1)}}
	r.put(r.first("review_result", 1, tid("rvr", 9), other))
	other["review"] = exact("review_result", tid("rvr", 9), 1)
	r.put(r.first("acceptance_certificate", 0, tid("crt", 2), other))
	r.merge(7, "SEND_ARMED", tid("crt", 2)) // of another Work Item
	r.gives(want, tid("pob", 1), tid("pob", 2))
	for n, step := range []string{"SEND_ARMED", "UNKNOWN", "SUCCEEDED"} {
		r := accepted(t)
		r.found(1, nil)
		r.merge(1, "PREPARED", tid("crt", 1))
		r.merge(4+n, step, tid("crt", 1))
		r.waits(fmt.Sprintf("its merge %s is %s", tid("pob", 4+n), step))
	}
}

// Merges and blockers count in every state, and not only for accepted work.
func TestAMergeOrABlockerInReview(t *testing.T) {
	r := accepted(t)
	r.item("IN_REVIEW")
	r.merge(1, "PREPARED", tid("crt", 1))
	want := Step{Job: Review, Last: att3, Pattern: att1, Of: cnd1}
	r.gives(want, tid("pob", 1))
	r.attempt(5, "FAILED", nil) // so no Reviewer was the last to work on it
	want.Last = tid("att", 5)
	r.gives(want, tid("pob", 1))
	r.put(r.first("work_item_blocker", 0, tid("blk", 1), object{"cause": nil, "work_item": at("work_item", "wi", 1)}))
	r.waits(tid("blk", 1) + " blocks it")
	r.put(r.with(tid("blk", 1), object{"state": "CLEARED"}))
	r.merge(2, "SEND_ARMED", tid("crt", 1))
	r.waits("its merge " + tid("pob", 2) + " is SEND_ARMED")

	r = accepted(t)
	r.found(1, nil)
	r.reviewed(5, 1, "not judged")
	r.item("ACCEPTED")
	r.waits("the review of " + tid("att", 5) + " is not judged")
	r.found(4, object{"proposal": "PLANNING_CHANGE"})
	r.waits(tid("fnd", 4) + " asks for another plan, which no correction can give")
}

func TestARebaserIsNotRepeated(t *testing.T) {
	r := accepted(t)
	r.found(1, nil)
	r.item("IMPLEMENTING")
	r.attempt(5, "FAILED", object{"role": "REBASER", "role_contract": "role.rebaser/v2", "job_contract": "rebase.candidate/v2"})
	r.waits(tid("att", 5) + " was a REBASER's, and that isn't repeated here")
}

func TestACandidateThatNobodyReviewed(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Admitted)
	r.found(1, nil)
	r.reviewed(3, 1, "CHANGES_REQUESTED") // of the older one
	r.item("IMPLEMENTING")
	r.attempt(5, "COMPLETED", nil)
	r.judged(5, candidate.Admitted)
	r.waits("nobody has reviewed " + tid("cnd", 5))
}

func TestABlockedWorkItem(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Incomplete)
	again := Step{Job: Again, After: att1, Last: att1, Pattern: att1, Lacks: nothing}
	r.put(r.first("work_item_blocker", 0, tid("blk", 1), object{"cause": nil, "work_item": at("work_item", "wi", 2)}))
	r.gives(again)
	r.put(r.with(tid("blk", 1), object{"work_item": at("work_item", "wi", 1)}))
	r.waits(tid("blk", 1) + " blocks it")
	r.put(r.with(tid("blk", 1), object{"state": "CLEARED"}))
	r.gives(again)
}

// asks is a Work Item whose candidate 1 was reviewed, with two Findings to correct.
func asks(t *testing.T) *rig {
	r := begin(t)
	r.judged(1, candidate.Admitted)
	r.found(1, nil)
	r.found(2, nil)
	r.reviewed(3, 1, "CHANGES_REQUESTED")
	return r
}
