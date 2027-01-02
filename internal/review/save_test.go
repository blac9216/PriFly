//go:build linux

package review

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// judged judges the review, and returns what was saved: the Review Result, and its own evidence and Findings.
func (r *court) judged(verdict string) (review object, own []object) {
	r.Helper()
	attempt := r.handed()
	r.waiting(attempt)
	v, err := r.Judge.Judge(ctx, attempt)
	if err != nil || v.Verdict != verdict || v.Kind != "review_result" || len(v.Missing) > 0 {
		r.Fatalf("%+v %v", v, err)
	}
	r.lost = errors.New("this must not be asked again")
	if again, err := r.Judge.Judge(ctx, attempt); err != nil || !reflect.DeepEqual(again, v) {
		r.Errorf("%+v %v", again, err)
	}
	r.waiting()
	review = r.with(v.ID, nil)
	for _, one := range slices.Concat(review["evidence"].(object)["new"].(list), review["findings"].(list)) {
		own = append(own, r.with(candidate.ID(one), nil))
	}
	return review, own
}

func (r *court) certificate() (c store.Ref) {
	r.DB.Published.Read(func(v *store.View) error { raw, _, _ := v.Certificate(ctx, wi); return json.Unmarshal(raw, &c) })
	return c
}

func TestAnApprovalGivesACertificate(t *testing.T) {
	t.Parallel()
	r := sits(t)
	r.accept(4)
	r.put(r.with(wi, object{"state": "IN_REVIEW", "returned": object{"certificate": exact("acceptance_certificate", tid("crt", 4), 1), "reason": "a test"}}))
	r.given.Evidence = append(r.given.Evidence, store.Ref{ID: tid("evd", 2), Revision: 1})
	stored := object{"evidence": tid("evd", 2), "revision": 1, "reason": "It ran on the same tree."}
	c := r.body["contents"].(object)
	c["accepted"] = append(c["accepted"].(list), stored)
	set(r.body, "contents/workflow/0/accepted", list{tid("evd", 2)})
	r.put(r.with(tid("evd", 1), object{"id": tid("evd", 2), "revision": json.Number("0")}))
	r.put(r.first("review_result", 1, tid("rvr", 9), object{"round": 9, "work_item": exact("work_item", tid("wi", 2), 1), "baselines": list{exact("delivery_baseline", tid("dbl", 1), 1)}})) // of other work
	set(r.body, "contents/probes/0/accepted", list{tid("evd", 1)})
	reviewed, before, says := r.with(wi, nil), r.with(tid("fnd", 1), nil), r.body["findings"].(list)[0].(object)
	review, own := r.judged("APPROVED")
	seen, found, by := exact("verification_evidence", own[0]["id"].(string), json.Number("1")), at("finding", "fnd", 1), at("worker_attempt", "att", 13)
	found["id"] = own[1]["id"]
	was := exact("work_item", wi, reviewed["revision"])
	base := object{"repository": reviewed["repository"], "commit": strings.Repeat("a", 40), "tree": r.given.Subject.Tree, "base": r.given.Subject.Base}
	old := func(n int) object { return exact("verification_evidence", tid("evd", n), json.Number("1")) }
	for _, one := range []struct {
		rec  object
		want object
	}{
		{review, object{"round": json.Number("5"), "work_item": was, "attempt": by, "candidate": base, "findings": list{found}, "limitations": list{"Example with made-up identities."},
			"baselines": list{exact("delivery_baseline", tid("dbl", 1), json.Number("1"))}, "evidence": object{"new": list{seen}, "accepted": list{object{"evidence": old(1), "reason": "Example: the same commit, and its control fails where it has to."}, object{"evidence": old(2), "reason": stored["reason"]}}},
			"conformance_results": list{object{"criterion": "O1", "result": "PASS", "reason": "Example: an empty name is refused.", "evidence": list{seen}}, object{"criterion": "O2", "result": "PASS", "reason": "Example: the stored test ran on this commit.", "evidence": list{old(1)}}},
			"workflow_results":    list{object{"criterion": "only this candidate", "result": "PASS", "reason": "Example: the pull request has this commit alone.", "evidence": list{old(2), seen}}},
			"prior_findings":      list{object{"finding": exact("finding", tid("fnd", 1), json.Number("1")), "disposition": "RESOLVED: Example: the case is refused now."}}}},
		{own[0], object{"subject": object{"work_item": was, "verification_plan": exact("verification_plan", tid("vpl", 1), json.Number("1")), "baselines": review["baselines"], "repository": base["repository"], "base": base["base"], "commit": base["commit"], "tree": base["tree"]},
			"environment": object{"platform": "Example: linux/amd64, go1.27.5", "configuration": r.with(tid("att", 13), nil)["manifest"], "test_data": list{}, "services": list{}, "external_conditions": list{}}, "limitations": review["limitations"],
			"observations": list{object{"check": "e1", "expected": "Example: it fails without the guard.", "observed": "Example: 1 test failed.", "comparison": "The Reviewer's own, for this candidate.", "uncertainty": "What the review doesn't name wasn't tried."}},
			"origin":       "REVIEWER", "producer": object{"worker_attempt": by, "manifest": r.with(tid("att", 13), nil)["manifest"]}, "scope": object{"requirements": reviewed["requirements"], "outcomes": list{"O1", "O2"}, "checks": list{"e1", "e2"}},
			"execution": object{"skipped": list{}, "commands": list{object{"command": "go test ./example", "started_at": "2027-01-01T11:59:00Z", "ended_at": "2027-01-01T12:00:00Z", "exit_code": json.Number("1")}}}}},
		{own[1], object{"subject": exact("candidate", tid("cnd", 1), json.Number("1")), "producer": object{"worker_attempt": by, "role": "REVIEWER"}, "proposal": "FOLLOW_UP", "treatment": "AWAITING_TRIAGE", "work_item": at("work_item", "wi", 1),
			"scopes": list{exact("phase_release", tid("phr", 1), json.Number("1"))}, "violated": list{exact("requirement", tid("req", 1), json.Number("1")), exact("constraint", tid("cst", 1), json.Number("1"))},
			"affected": object{"repositories": list{reviewed["repository"]}, "areas": list{"example/name.go"}}, "evidence": list{own[0]["artifact"]}, "discovered_at": "2027-01-01T12:05:00Z",
			"claim": says["claim"], "scenario": says["scenario"], "impact": says["impact"], "severity": says["severity"]}},
		{r.with(r.certificate().ID, nil), object{"work_item": was, "candidate": exact("candidate", tid("cnd", 1), json.Number("1")), "attempt": at("worker_attempt", "att", 1), "review": exact("review_result", review["id"].(string), json.Number("1")), "branch": "prifly/wi-1",
			"commit": base["commit"], "tree": base["tree"], "base": base["base"], "pull_request": json.Number("12"), "verification_plan": exact("verification_plan", tid("vpl", 1), json.Number("1")), "profiles": review["profiles"], "baselines": review["baselines"],
			"evidence": list{old(1), seen, old(2)}, "limitations": review["limitations"]}},
		{r.with(tid("fnd", 1), nil), object{"claim": before["claim"], "treatment": "RESOLVED", "closure": object{"authority": at("actor", "act", 1), "rationale": "Example: the case is refused now.", "evidence": list{own[0]["artifact"]}}}},
		{r.with(wi, nil), object{"state": "ACCEPTED", "goal": reviewed["goal"], "returned": nil}},
	} {
		for name, want := range one.want {
			if !reflect.DeepEqual(one.rec[name], want) {
				t.Errorf("%s of %s:\n%v\nand not\n%v", name, one.rec["kind"], one.rec[name], want)
			}
		}
	}
	probe := review["probes"].(list)[0].(object)
	want := object{"profile": "candidate-probes", "profile_version": "v1", "probe": "AP-01", "probe_version": "v1", "outcome": "FOUND_NOTHING", "inspected": list{"a.go"}, "coverage": "x", "limitations": list{}, "evidence": object{"reused": list{old(1)}, "new": list{seen}}}
	if n := len(review["profiles"].(list)); n != 7 || !reflect.DeepEqual(probe, want) || len(review["probes"].(list)) != 18 || review["quality_results"].(list)[2].(object)["criterion"] != "implementation-quality/v1 IM-03" {
		t.Error(n, probe)
	}
	if err := r.DB.Published.Read(func(v *store.View) error {
		_, _, versions, _ := Checklists()
		return Usable(ctx, v, r.certificate().ID, strings.Repeat("a", 40), versions)
	}); err != nil {
		t.Error(err)
	}
}

// What no checklist and no change has shown yet, so it is handed over as if it had been read.
func TestWhatIsSavedAsItWasRead(t *testing.T) {
	t.Parallel()
	r := sits(t)
	attempt := r.handed()
	if err := r.DB.Published.Read(func(v *store.View) error {
		s, err := about(ctx, v, attempt)
		if _, err2 := r.missing(ctx, v, &s); err != nil || err2 != nil {
			return errors.Join(err, err2)
		}
		var w, no store.Write
		s.sub.Probes[0].ProbeVersion, s.sub.Checks = "v2", slices.Repeat(s.sub.Checks[:1], 6) // one run twice, and four that differ from it in one thing each
		s.sub.Checks[2].Command, s.sub.Checks[3].StartedAt, s.sub.Checks[4].EndedAt, s.sub.Checks[5].ExitCode = "x", "x", "x", 9
		err = r.complete(ctx, v, &w, s)
		raw, _ := json.Marshal(w.Records)
		if want := `"probe":"AP-01","probe_version":"v2","profile":"candidate-probes","profile_version":"v1"`; !strings.Contains(string(raw), want) || strings.Count(string(raw), `"exit_code"`) != 5 {
			t.Errorf("no %s, or not five runs, in %s", want, raw)
		}
		s.given.Prior[0].ID = tid("fnd", 9) // it can't be read
		if r.complete(ctx, v, &no, s) == nil {
			t.Error("a read that fails is no error")
		}
		return err
	}); err != nil {
		t.Error(err)
	}
}

func TestAnApprovalLeavesAPlanningChangeOpen(t *testing.T) {
	t.Parallel()
	r := sits(t)
	r.put(r.with(tid("fnd", 1), object{"proposal": "PLANNING_CHANGE"}))
	r.given.Prior[0].Revision = 2
	set(r.body, "contents/prior/0/revision", 2)
	r.judged("APPROVED")
	_, _, versions, _ := Checklists()
	err := r.DB.Published.Read(func(v *store.View) error {
		return Usable(ctx, v, r.certificate().ID, strings.Repeat("a", 40), versions)
	})
	if now := r.with(tid("fnd", 1), nil); now["treatment"] == "RESOLVED" || now["closure"] != nil || !errors.Is(err, ErrUnusable) || !strings.Contains(err.Error(), tid("fnd", 1)) {
		t.Errorf("%v %v", now, err)
	}
}

func TestARequestForChanges(t *testing.T) {
	const c, f = "contents/", "findings/0/"
	first := object{"kind": "finding", "id": tid("fnd", 1)}
	open := func(r *court) { set(r.body, c+"prior/0/disposition", "UNRESOLVED") }
	for name, one := range map[string]struct {
		how func(*court)
		own int // how much is saved beside the review
		has []string
	}{
		"for a new Finding": {func(r *court) { // and a design baseline is enough, and a planning record
			r.put(r.first("design_baseline", 0, tid("dsb", 1), nil))
			inputs := r.set["inputs"].(list)
			inputs[2], inputs[3] = exact("design_baseline", tid("dsb", 1), 1), exact("planning_record", tid("plr", 1), 1)
			set(r.body, f+"proposal", "CURRENT_CORRECTION")
			set(r.body, f+"evidence", list{"e2", "e1"})
			set(r.body, "evidence/0/observed_at", "2027-01-01T12:05:00.5Z")
		}, 2, []string{`"discovered_at":"2027-01-01T12:05:00.5Z"`, `"disposition":"RESOLVED: `}},
		"for a criterion that fails": {func(r *court) {
			set(r.body, f+"proposal", "PLANNING_CHANGE")
			set(r.body, f+"evidence", list{"e1"}) // seen before e2
			set(r.body, c+"conformance/0/result", "FAIL")
		}, 2, []string{`"result":"FAIL"`, `"proposal":"PLANNING_CHANGE"`, `"discovered_at":"2027-01-01T12:00:00Z"`}},
		"with nothing of its own": {func(r *court) { // and a probe that found what an earlier Finding says
			open(r)
			all := r.body["contents"].(object)
			for _, one := range slices.Concat(all["quality"].(list), all["conformance"].(list), all["workflow"].(list), all["probes"].(list)) {
				maps.Copy(one.(object), object{"evidence": list{}, "accepted": list{tid("evd", 1)}, "findings": list{}})
			}
			set(r.body, c+"probes/1/outcome", "FOUND")
			set(r.body, c+"probes/1/findings", list{tid("fnd", 1)})
			all["checks"], r.body["evidence"], r.body["findings"], r.body["limitations"] = list{}, list{}, list{}, list{}
		}, 1, []string{`"new":[]`, `"limitations":[]`, `"disposition":"UNRESOLVED: `, `"findings":[{"id":"` + tid("fnd", 1) + `","kind":"finding"}],"inspected"`}},
		"for an earlier one, and a new one beside it": {func(r *court) {
			open(r)
			set(r.body, c+"probes/1/outcome", "FOUND")
			set(r.body, c+"probes/1/findings", list{"f1", tid("fnd", 1)})
			maps.Copy(r.body["contents"].(object)["probes"].(list)[2].(object), object{"inspected": list{}, "outcome": "NOT_APPLICABLE", "limitations": list{"one"}, "reason": "It has none."})
		}, 3, []string{`"outcome":"NOT_APPLICABLE"`, `"reason":"It has none."`, `"limitations":["one"]`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := sits(t)
			set(r.body, "contents/verdict", "CHANGES_REQUESTED")
			one.how(r)
			before := r.with(tid("fnd", 1), nil)
			review, own := r.judged("CHANGES_REQUESTED")
			raw, _ := json.Marshal(list{review, own})
			for _, text := range one.has {
				if !strings.Contains(string(raw), text) {
					t.Errorf("no %s in\n%s", text, raw)
				}
			}
			if len(own) != one.own || r.certificate().ID != "" || r.with(wi, nil)["state"] != "IN_REVIEW" || !reflect.DeepEqual(r.with(tid("fnd", 1), nil), before) {
				t.Error(own)
			}
			if one.own == 3 && !reflect.DeepEqual(review["probes"].(list)[1].(object)["findings"], list{object{"kind": "finding", "id": own[1]["id"]}, first}) {
				t.Error(review["probes"].(list)[1], own[1]["id"])
			}
		})
	}
}

// A Finding names what the review was asked about, whether that is saved as a record yet or not. One run shows two things. And
// the Reviewer goes on from two reviews of the same candidate.
func TestWhatAFindingNames(t *testing.T) {
	t.Parallel()
	r := sits(t)
	r.before(object{"state": "ADMITTED"})
	r.put(r.with(tid("req", 1), object{"statement": "another"}))
	_, _, versions, _ := Checklists()
	var names, want list
	for _, one := range []store.Ref{{Kind: "constraint", ID: tid("cst", 1)}, {Kind: "verification_plan", ID: tid("vpl", 1)}, {Kind: "delivery_baseline", ID: tid("dbl", 1)}, {Kind: "phase_release", ID: tid("phr", 1)}, versions[0], {Kind: "work_item", ID: wi}, {Kind: "requirement", ID: tid("req", 1)}} {
		names, want = append(names, object{"id": one.ID, "revision": 1}), append(want, exact(one.Kind, one.ID, json.Number("1")))
	}
	set(r.body, "findings/0/violated", names)
	c := r.body["contents"].(object)
	again := maps.Clone(c["checks"].(list)[0].(object))
	again["evidence"], again["observed"] = "e2", "Example: the second thing."
	c["checks"] = append(c["checks"].(list), again)
	set(r.body, "evidence/1/basis", "EXECUTED")
	review, own := r.judged("APPROVED")
	if review["round"] != json.Number("1") || !reflect.DeepEqual(own[1]["violated"], want) || len(own[0]["execution"].(object)["commands"].(list)) != 1 || len(own[0]["observations"].(list)) != 2 {
		t.Error(review["round"], own)
	}
}

// Whatever changes between reading and saving, nothing is saved, and the next try sees it.
func TestWhatChangesMeanwhile(t *testing.T) {
	for id, one := range map[string]struct{ member, verdict string }{wi: {"goal", "APPROVED"}, tid("fnd", 1): {"claim", ""}} {
		r := sits(t)
		attempt := r.handed()
		r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
			r.Judge.Lane = r.DB.Lane
			r.put(r.with(id, object{one.member: "another"}))
			return r.DB.Lane.Submit(ctx, c, d)
		})
		if v, err := r.Judge.Judge(ctx, attempt); !errors.Is(err, candidate.ErrNotYet) || v.ID != "" {
			t.Errorf("%s: %+v %v", id, v, err)
		}
		r.waiting(attempt)
		if v, err := r.Judge.Judge(ctx, attempt); err != nil || v.Verdict != one.verdict {
			t.Errorf("%s: %+v %v", id, v, err)
		}
	}
}
