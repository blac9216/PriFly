//go:build linux

package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	ctx = context.Background()
	tid = attempttest.ID
	at  = attempttest.At
	wi  = tid("wi", 1)
	crt = tid("crt", 1)
)

// rig is a published database, and commands that change it.
type rig struct {
	*testing.T
	*attempttest.DB
	n int
}

// put saves the next revision of each record, all in one command.
func (r *rig) put(recs ...object) {
	r.Helper()
	r.n++
	_, err := r.Lane.Submit(ctx, attempttest.Command(1000+r.n), func(*store.View) (w store.Write, _ error) {
		for _, rec := range recs {
			candidate.Save(&w, rec)
		}
		w.Proofs = w.Needs()
		return w, nil
	})
	if err != nil {
		r.Fatal(err)
	}
}

// with is a record as it is now, with set. A nil leaves the member out.
func (r *rig) with(id string, set object) (rec object) {
	r.Helper()
	if err := r.Published.Read(func(v *store.View) (err error) { rec, err = candidate.Record(ctx, v, id); return err }); err != nil {
		r.Fatal(err)
	}
	for k, v := range set {
		if rec[k] = v; v == nil {
			delete(rec, k)
		}
	}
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

// admitted is candidate n, of attempt n for Work Item 1.
func (r *rig) admitted(n int) object {
	return r.first("candidate", 0, tid("cnd", n), object{"work_item": exact("work_item", wi, 1), "attempt": at("worker_attempt", "att", n)})
}

// finding is Finding n, about the evidence, for Work Item 1.
func (r *rig) finding(n int, set object) object {
	rec := r.first("finding", 0, tid("fnd", n), object{"validation_targets": nil, "blocks": nil})
	for k, v := range set {
		if rec[k] = v; v == nil {
			delete(rec, k)
		}
	}
	return rec
}

// planned is Finding n for Work Item 1, which a released plan gave to these Work Items.
func (r *rig) planned(n int, proposal string, items ...int) object {
	links := list{exact("planning_record", tid("plr", 1), 1)}
	for _, i := range items {
		links = append(links, exact("work_item", tid("wi", i), 1))
	}
	return r.finding(n, object{"proposal": proposal, "treatment": "WORK_IN_PROGRESS", "links": links})
}

// accept accepts Work Item 1 after review n, by certificate n, which names the revision that was reviewed.
func (r *rig) accept(n int) {
	r.Helper()
	item := r.with(wi, object{"state": "ACCEPTED", "returned": nil})
	reviewed := exact("work_item", wi, item["revision"])
	r.put(r.first("review_result", 1, tid("rvr", n), object{"round": n, "work_item": reviewed, "baselines": list{exact("delivery_baseline", tid("dbl", 1), 1)}}), item, r.first("acceptance_certificate", 0, tid("crt", n),
		object{"work_item": reviewed, "review": exact("review_result", tid("rvr", n), 1)}))
}

// submit has candidate 1 of Work Item 1 in review.
func (r *rig) submit() {
	r.Helper()
	evidence := r.first("verification_evidence", 0, tid("evd", 1), nil)
	of, scope := evidence["subject"].(object), evidence["scope"].(object)
	of["work_item"], of["verification_plan"], of["baselines"], scope["requirements"] = exact("work_item", wi, 1), exact("verification_plan", tid("vpl", 1), 1), list{exact("delivery_baseline", tid("dbl", 1), 1)}, list{exact("requirement", tid("req", 1), 1)}
	r.put(r.first("verification_plan", 0, tid("vpl", 1), nil), evidence, r.with(wi, object{"state": "IN_REVIEW"}))
	r.put(r.admitted(1))
}

// begin has Work Item 1 accepted, with candidate 1, which came back to review once before.
func begin(t *testing.T) *rig {
	r := &rig{T: t, DB: attempttest.Begin(t, map[string]publication.Type{})}
	r.submit()
	r.accept(3)
	r.put(r.with(wi, object{"state": "IN_REVIEW", "returned": object{"certificate": exact("acceptance_certificate", tid("crt", 3), 1), "reason": "a test"}}))
	r.accept(1)
	return r
}

var (
	commit = strings.Repeat("a", 40)
	asked  = []store.Ref{{Kind: "rubric_profile", ID: tid("rbp", 1), Revision: 1}, {Kind: "policy", ID: tid("pol", 1), Revision: 1}}
)

func (r *rig) usable(certificate, commit string, asked []store.Ref) (err error) {
	r.Published.Read(func(v *store.View) error { err = Usable(ctx, v, certificate, commit, asked); return nil })
	return err
}

func TestWhatKeepsACertificateFromBeingUsed(t *testing.T) {
	t.Parallel()
	state := func(s string) func(*rig) { return func(r *rig) { r.put(r.with(wi, object{"state": s})) } }
	for name, one := range map[string]struct {
		how  func(r *rig)
		want string
	}{
		"nothing":            {func(*rig) {}, ""},
		"its merge is saved": {state("MERGE_PENDING"), ""},
		"nobody could judge one": {func(r *rig) {
			r.put(r.first("candidate", 2, tid("cnd", 2), object{"work_item": exact("work_item", wi, 1)}))
		}, ""},
		"another is accepted":   {func(r *rig) { r.accept(2) }, tid("crt", 2) + " came after it"},
		"another candidate":     {func(r *rig) { r.put(r.admitted(2)) }, "another candidate came after it: " + tid("cnd", 2)},
		"it is in review again": {state("IN_REVIEW"), wi + " is IN_REVIEW"},
		"it is merged":          {state("INTEGRATED"), wi + " is INTEGRATED"},
		"another goal":          {func(r *rig) { r.put(r.with(wi, object{"goal": "another"})) }, wi + " asks for something else since"},
		"a blocker":             {func(r *rig) { r.put(r.first("work_item_blocker", 1, tid("blk", 1), object{"state": "ACTIVE"})) }, tid("blk", 1) + " blocks it"},
		"a cleared blocker":     {func(r *rig) { r.put(r.first("work_item_blocker", 1, tid("blk", 1), nil)) }, ""},
		"another item's blocker": {func(r *rig) {
			r.put(r.first("work_item_blocker", 1, tid("blk", 1), object{"state": "ACTIVE", "work_item": at("work_item", "wi", 2)}))
		}, ""},
		"a Finding": {func(r *rig) { r.put(r.finding(9, nil)) }, tid("fnd", 9) + " is open"},
		"a plan is wrong": {func(r *rig) {
			r.put(r.finding(9, object{"proposal": "PLANNING_CHANGE", "work_item": nil, "subject": exact("work_item", wi, 1)}))
		}, tid("fnd", 9) + " is open"},
		"a plan gave it to this item": {func(r *rig) { r.put(r.planned(9, "PLANNING_CHANGE", 2, 1)) }, ""},
		"a plan gave it to another":   {func(r *rig) { r.put(r.planned(9, "PLANNING_CHANGE", 2)) }, tid("fnd", 9) + " is open"},
		"a plan gave a correction":    {func(r *rig) { r.put(r.planned(9, "CURRENT_CORRECTION", 1)) }, tid("fnd", 9) + " is open"},
		"a follow-up":                 {func(r *rig) { r.put(r.finding(9, object{"proposal": "FOLLOW_UP"})) }, ""},
		"another item's Finding": {func(r *rig) {
			r.put(r.finding(9, object{"work_item": at("work_item", "wi", 2), "subject": exact("work_item", wi, 1)}))
		}, ""},
		"a Finding that is settled": {func(r *rig) {
			r.put(r.finding(9, object{"treatment": "RESOLVED", "closure": r.first("finding", 6, "", nil)["closure"]}))
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := begin(t)
			one.how(r)
			if err := r.usable(crt, commit, asked); one.want == "" && err != nil || one.want != "" && (!errors.Is(err, ErrUnusable) || err.Error() != ErrUnusable.Error()+": "+one.want) {
				t.Errorf("%v, want %q", err, one.want)
			}
		})
	}
}

func TestEveryReasonIsSaid(t *testing.T) {
	t.Parallel()
	r := begin(t)
	r.put(r.with(wi, object{"state": "IN_REVIEW", "goal": "another"}), r.finding(8, nil), r.finding(9, nil), r.first("work_item_blocker", 1, tid("blk", 1), object{"state": "ACTIVE"}))
	r.put(r.admitted(2))
	r.accept(2)
	r.put(r.with(wi, object{"state": "IN_REVIEW"}))
	b := strings.Repeat("b", 40)
	want := []string{"it is for " + commit, tid("crt", 2) + " came after it", "another candidate came after it: " + tid("cnd", 2), wi + " is IN_REVIEW", wi + " asks for something else since",
		tid("rbp", 1) + " in revision 2 is asked now, and wasn't then", tid("rbp", 2) + " in revision 1 is asked now, and wasn't then", tid("blk", 1) + " blocks it", tid("fnd", 8) + " is open", tid("fnd", 9) + " is open"}
	now := append([]store.Ref{{Kind: "rubric_profile", ID: tid("rbp", 1), Revision: 2}, {Kind: "rubric_profile", ID: tid("rbp", 2), Revision: 1}}, asked...)
	if err := r.usable(crt, b, now); !errors.Is(err, ErrUnusable) || err.Error() != ErrUnusable.Error()+": "+strings.Join(want, "; ") {
		t.Errorf("%v\nwant %s", err, strings.Join(want, "; "))
	}
	r.put(r.planned(7, "PLANNING_CHANGE", 1))
	if err := r.Published.Read(func(v *store.View) error { // a Reviewer is given that one too
		if all, err := v.Open(ctx, wi); err != nil || string(bytes.Join(all, []byte(" "))) != strings.Join([]string{tid("fnd", 7), tid("fnd", 8), tid("fnd", 9)}, " ") {
			t.Errorf("%s %v", all, err)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
	for _, id := range []string{tid("crt", 9), tid("rvr", 1)} { // nobody knows
		if err := r.usable(id, commit, asked); err == nil || errors.Is(err, ErrUnusable) || !strings.Contains(err.Error(), id) {
			t.Error(id, err)
		}
	}
}
