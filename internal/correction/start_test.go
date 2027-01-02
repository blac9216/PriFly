//go:build linux

package correction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/review"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/prompts"
)

// starting starts attempts of Work Item 1. Its functions answer with these errors, and say what they were asked.
type starting struct {
	*rig
	*Starter
	mend, afford, lane error
	silent             bool     // the lane doesn't say that it is published
	did, ids           []string // ids is every attempt that a function was told of
	plan               list     // what attempt 1 was given, and its successors are given too
}

// Submit is the lane, for which what an attempt is given is stored already.
func (s *starting) Submit(ctx context.Context, c store.Command, d publication.Decide) (publication.Answer, error) {
	if s.silent {
		return publication.Answer{}, nil
	}
	return s.DB.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		if s.lane != nil {
			s.afford = s.lane
		}
		w, err := d(v)
		w.Proofs = w.Needs()
		return w, err
	})
}

// planned is what a step's attempt would be given.
func (r *rig) planned(step Step) (plan []store.Ref, on string, err error) {
	_ = r.Published.Read(func(v *store.View) error { plan, on, err = Plan(ctx, v, step); return nil })
	return plan, on, err
}

func starts(r *rig, baseline object) *starting {
	s := &starting{rig: r, plan: list{exact("verification_plan", tid("vpl", 1), 1), baseline, exact("phase_release", tid("phr", 1), 1), exact("planning_record", tid("plr", 1), 1)}}
	r.put(r.with(att1, object{"base": begun, "inputs": append(slices.Clone(s.plan), exact("requirement", tid("req", 1), 1))}))
	note := func(what string, all ...string) { s.did = append(s.did, what+" "+strings.Join(all, " ")) }
	s.Starter = &Starter{Chooser: *r.Chooser, Lane: s, Published: r.Published, Actor: tid("act", 1),
		Withdraw: func(_ context.Context, id, _ string) error { note("withdraw", id); return nil },
		Equip: func(_ context.Context, id string, step Step) (Equipment, error) {
			note("equip", step.Job)
			s.ids = append(s.ids, id)
			return Equipment{Route: store.Ref{ID: tid("rte", 1)}, Manifest: r.with(att1, nil)["manifest"].(object), Grants: []string{"ReadSource"}, Scope: "one"}, nil
		},
		Mendable: func(_ context.Context, _ *store.View, item string) error { note("mendable", item); return s.mend },
		Afford: func(_ context.Context, _ *store.View, _ *store.Write, id string, _ Step) error {
			s.ids = append(s.ids, id)
			return s.afford
		}}
	return s
}

// begins wants a new attempt that goes on from after, is given these beside the plan, and has another job, or that of same.
func (s *starting) begins(job, after, same string, given ...object) string {
	s.Helper()
	s.ids = nil
	id, err := s.Start(ctx, wi)
	if err != nil || !slices.Equal(s.ids, []string{id, id, id}) { // the look, Equip and the save
		s.Fatal(id, err, s.ids)
	}
	a, was := s.with(id, nil), s.with(att1, nil)
	j, err := prompts.ForJob(job)
	if err != nil {
		s.Fatal(err)
	}
	inputs := slices.Clone(s.plan)
	for _, one := range given {
		inputs = append(inputs, one)
	}
	role, state := "IMPLEMENTER", "IMPLEMENTING"
	if job == Review {
		role, state = "REVIEWER", "IN_REVIEW"
	}
	if a["role"] != role || a["role_contract"] != j.Role.Name || a["job_contract"] != j.Module.Name || a["state"] != "ADMITTED" || a["terminal_result"] != nil || candidate.ID(a["work_item"]) != wi ||
		candidate.ID(a["predecessor"]) != after || candidate.ID(a["route"]) != tid("rte", 1) || !reflect.DeepEqual(a["manifest"], was["manifest"]) || !reflect.DeepEqual(a["grants"], list{"ReadSource"}) || a["scope"] != "one" {
		s.Errorf("%+v", a)
	}
	if fmt.Sprint(a["inputs"]) != fmt.Sprint(inputs) {
		s.Errorf("it is given %v, want %v", a["inputs"], inputs)
	}
	for _, other := range []string{att1, same} {
		if other != "" && (candidate.ID(a["job"]) == candidate.ID(s.with(other, nil)["job"])) != (other == same) {
			s.Errorf("its job is %v, beside that of %s", a["job"], other)
		}
	}
	if is := s.with(wi, nil); is["state"] != state || is["returned"] != nil {
		s.Errorf("%+v", is)
	}
	return id
}

// refuses wants that nothing is saved, and that these were done before.
func (s *starting) refuses(want error, did ...string) error {
	s.Helper()
	before := s.with(wi, nil)
	s.did = nil
	id, err := s.Start(ctx, wi)
	if id != "" || !errors.Is(err, want) || !slices.Equal(s.did, did) || !reflect.DeepEqual(s.with(wi, nil), before) {
		s.Errorf("%q %v, after %q", id, err, s.did)
	}
	_ = s.Published.Read(func(v *store.View) error {
		if all, err := v.Attempts(ctx, wi); err != nil || slices.ContainsFunc(all, func(id []byte) bool { return s.with(string(id), nil)["state"] == "ADMITTED" }) {
			s.Errorf("%q %v", all, err)
		}
		return nil
	})
	return err
}

func TestTheSameWorkOnceMore(t *testing.T) {
	r := begin(t)
	r.put(r.first("design_baseline", 0, tid("dsb", 1), nil))
	s := starts(r, exact("design_baseline", tid("dsb", 1), 1))
	s.judged(1, candidate.Incomplete)
	id := s.begins(Again, att1, att1)
	if want := []string{"mendable " + wi, "equip " + Again, "mendable " + wi}; !slices.Equal(s.did, want) {
		t.Errorf("%q", s.did)
	}
	if again, err := s.Start(ctx, wi); !errors.Is(err, candidate.ErrNotYet) || !strings.Contains(err.Error(), id+" is ADMITTED") || again != "" {
		t.Error("another one beside it", again, err)
	}
}

func TestACorrectionStarts(t *testing.T) {
	s := starts(asks(t), baseline)
	given := []object{exact("candidate", tid("cnd", 1), 1), exact("review_result", tid("rvr", 3), 1), exact("finding", tid("fnd", 1), 1), exact("finding", tid("fnd", 2), 1)}
	id := s.begins(Correct, att1, "", given...)
	s.put(s.with(id, object{"state": "TERMINATED", "terminal_result": "FAILED"}))
	s.put(s.with(tid("fnd", 2), object{"claim": "said better"}))
	given[3]["revision"] = 2
	s.begins(Correct, id, id, given...) // the same correction once more
}

var baseline = exact("delivery_baseline", tid("dbl", 1), 1)

// back is accepted work that was sent back once, has a prepared merge, and needs a correction.
func back(t *testing.T) *starting {
	s := starts(accepted(t), baseline)
	s.found(1, nil)
	s.put(s.with(wi, object{"returned": object{"certificate": exact("acceptance_certificate", tid("crt", 1), 1), "reason": "main has moved"}}))
	s.merge(1, "PREPARED", tid("crt", 1))
	return s
}

func TestAPreparedMergeIsWithdrawnFirst(t *testing.T) {
	for _, state := range []string{"ACCEPTED", "MERGE_PENDING"} {
		s, away := back(t), errors.New("the database is away")
		s.item(state)
		s.merge(2, "PREPARED", tid("crt", 1))
		look, withdraw, equip := "mendable "+wi, "withdraw ", "equip "+Correct
		s.refuses(candidate.ErrNotYet, look, withdraw+tid("pob", 1), withdraw+tid("pob", 2), equip, look) // Withdraw did nothing here
		works := s.Withdraw
		s.Withdraw = func(context.Context, string, string) error { return away }
		s.refuses(away, look)
		s.Withdraw = func(ctx context.Context, id, why string) error {
			s.put(s.with(id, object{"step": "FAILED", "evidence": "never sent"}))
			return works(ctx, id, why)
		}
		s.begins(Correct, att1, "", exact("candidate", tid("cnd", 1), 1), exact("review_result", tid("rvr", 3), 1), exact("finding", tid("fnd", 1), 1))
	}
}

func TestWhatKeepsAStartBack(t *testing.T) {
	look, equip := "mendable "+wi, "equip "+Correct
	none, broken := errors.New("no attempt is left"), errors.New("no Route is free")
	s := back(t)
	s.afford = none
	s.refuses(none, look)
	s.afford, s.mend = nil, none
	s.refuses(none, look)
	s.mend = nil
	for kind, called := range map[string]string{"verification_plan": "verification plan", "delivery_baseline": "baseline"} {
		s.put(s.with(att1, object{"inputs": slices.DeleteFunc(slices.Clone(s.plan), func(in any) bool { return in.(object)["kind"] == kind })}))
		if err := s.refuses(candidate.ErrNotYet); err == nil || !strings.Contains(err.Error(), att1+" was never given a "+called+":") { // and the merge stays
			t.Error(err)
		}
	}
	s.put(s.with(att1, object{"inputs": s.plan}))
	s.Withdraw = func(_ context.Context, id, _ string) error {
		s.put(s.with(id, object{"step": "FAILED", "evidence": "never sent"}))
		return nil
	}
	s.lane = none // it is used up only at the save
	s.refuses(none, look, equip, look)
	s.afford, s.lane, s.silent = nil, nil, true
	s.refuses(candidate.ErrNotYet, look, equip)
	s.silent = false
	works := s.Equip
	s.Equip = func(context.Context, string, Step) (Equipment, error) { return Equipment{}, broken }
	s.refuses(broken, look)
	s.Equip = func(ctx context.Context, id string, step Step) (Equipment, error) {
		s.found(2, nil)
		return works(ctx, id, step)
	}
	s.refuses(candidate.ErrNotYet, look, equip, look)
	s = starts(begin(t), baseline)
	s.put(s.with(att1, object{"state": "TERMINATED", "terminal_result": "CANCELLED"}))
	s.refuses(candidate.ErrNotYet) // only the owner has work go on after that
	s.owner = nil
	s.begins(Again, att1, att1)
}

func TestAReviewerStarts(t *testing.T) {
	s := starts(begin(t), baseline)
	s.judged(1, candidate.Admitted)
	s.item("IN_REVIEW")
	s.envelope()
	was := s.with(wi, nil)
	id := s.begins(Review, "", "", s.lists(1)...)
	s.wants(id, hash("e"), hash("a"), hash("a"))
	if is := s.with(wi, nil); !reflect.DeepEqual(is, was) {
		t.Errorf("%+v\nand not\n%+v", is, was) // a review changes nothing about the item
	}
	s.over(id, "FAILED")
	second := s.begins(Review, id, id, s.lists(1)...) // the same review once more
	s.over(second, "COMPLETED")
	s.put(s.first("incomplete_review", 0, tid("irv", 1), object{"work_item": exact("work_item", wi, 1), "attempt": object{"kind": "worker_attempt", "id": second}, "candidate": exact("candidate", tid("cnd", 1), 1), "missing": list{"nothing is said of O2"}}))
	third := s.begins(Review, second, id, s.lists(1)...)
	s.over(third, "INTERRUPTED")
	for called, left := range map[string]list{"verification plan": s.plan[1:], "baseline": append(s.plan[:1:1], s.plan[2:]...), "release": s.plan[:2]} {
		s.put(s.with(att1, object{"inputs": left}))
		if err := s.refuses(candidate.ErrNotYet); err == nil || !strings.Contains(err.Error(), att1+" was never given a "+called+":") {
			t.Error(err)
		}
	}
	s.plan = append(s.plan[:2:2], s.plan[3]) // a planning record takes the place of a release
	s.put(s.with(att1, object{"inputs": s.plan}))
	s.begins(Review, third, id, s.lists(1)...)
}

func TestTheSameCandidateIsReviewedTwiceMore(t *testing.T) {
	s, before := starts(accepted(t), baseline), ""
	for n := range 2 {
		s.item("IN_REVIEW") // it was sent back unchanged
		id := s.begins(Review, "", "", s.lists(1)...)
		if before != "" && candidate.ID(s.with(id, nil)["job"]) == candidate.ID(s.with(before, nil)["job"]) {
			t.Error("a fresh review has the job of the one before it")
		}
		s.over(id, "COMPLETED")
		s.put(s.with(tid("rvr", 3), object{"id": tid("rvr", 4+n), "revision": json.Number("0"), "round": 4 + n, "attempt": object{"kind": "worker_attempt", "id": id}}))
		before = id
	}
}

func TestACorrectedCandidateIsReviewedAnew(t *testing.T) {
	s := starts(asks(t), baseline)
	s.settled(2)
	id := s.begins(Correct, att1, "", exact("candidate", tid("cnd", 1), 1), exact("review_result", tid("rvr", 3), 1), exact("finding", tid("fnd", 1), 1))
	s.over(id, "COMPLETED")
	s.put(s.with(tid("cnd", 1), object{"id": tid("cnd", 2), "revision": json.Number("0"), "commit": strings.Repeat("e", 40), "attempt": object{"kind": "worker_attempt", "id": id}}))
	s.item("IN_REVIEW")
	look := s.begins(Review, "", "", s.lists(2)...)
	if s.with(tid("fnd", 1), nil)["treatment"] == "RESOLVED" {
		t.Error("the correction itself closed the Finding")
	}
	s.over(look, "COMPLETED")
	s.settled(1)
	s.found(3, nil)
	said := s.with(tid("rvr", 3), object{"id": tid("rvr", 4), "revision": json.Number("0"), "round": 4, "attempt": object{"kind": "worker_attempt", "id": look}})
	said["candidate"].(object)["commit"] = strings.Repeat("e", 40)
	s.put(said)
	// The second correction is a job of its own, and is told nothing of the first candidate.
	given := []object{exact("candidate", tid("cnd", 2), 1), exact("review_result", tid("rvr", 4), 1), exact("finding", tid("fnd", 3), 1)}
	second := s.begins(Correct, id, "", given...)
	if candidate.ID(s.with(second, nil)["job"]) == candidate.ID(s.with(id, nil)["job"]) {
		t.Error("it has the job of the first correction")
	}
	s.over(second, "FAILED")
	s.begins(Correct, second, second, given...)
}

func TestWhatTheLoopFinds(t *testing.T) {
	s := starts(begin(t), baseline)
	finds := func(launch, going bool) {
		t.Helper()
		_ = s.Published.Read(func(v *store.View) error {
			unlaunched, err := v.Unlaunched(ctx)
			items, err2 := v.Going(ctx)
			if err != nil || err2 != nil || len(unlaunched) != map[bool]int{true: 1}[launch] || slices.ContainsFunc(items, func(id []byte) bool { return string(id) == wi }) != going {
				t.Errorf("%q %v, %q %v", unlaunched, err, items, err2)
			}
			return nil
		})
	}
	for _, state := range []string{"IN_REVIEW", "ACCEPTED", "MERGE_PENDING", "IMPLEMENTING"} {
		s.item(state)
		finds(false, true)
	}
	s.judged(1, candidate.Incomplete)
	id := s.begins(Again, att1, att1)
	finds(true, true)
	s.put(s.first("attempt_launch", 1, tid("lch", 1), object{"attempt": object{"kind": "worker_attempt", "id": id}}))
	finds(false, true)
	s.item("CANCELLED")
	finds(false, false)
}

// lists is candidate n and all the checklists, which a Reviewer is given.
func (s *starting) lists(n int) []object {
	s.Helper()
	_, _, all, err := review.Checklists()
	if err != nil || len(all) != 7 {
		s.Fatal(all, err)
	}
	given := []object{exact("candidate", tid("cnd", n), 1)}
	for _, one := range all {
		given = append(given, exact(one.Kind, one.ID, one.Revision))
	}
	return given
}

func (s *starting) over(id, result string) {
	s.Helper()
	s.put(s.with(id, object{"state": "TERMINATED", "terminal_result": result}))
}
