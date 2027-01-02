//go:build linux

package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// court is a Judge whose caller gives what the test says. Attempt 13 reviews candidate 1.
type court struct {
	*rig
	*Judge
	body  object // a complete review, for a test to change
	given Given
	lost  error
	who   attempts.Identity
	set   object // of the attempt
}

func sits(t *testing.T) *court {
	types := Types()
	maps.Copy(types, saved.Types())
	r := &court{rig: &rig{T: t, DB: attempttest.Admitted(t, types)}, body: example(t), given: given()}
	r.who = r.Who(t, 13)
	r.who.Job = "a job/v1"
	r.submit()
	other := r.admitted(2)
	other["work_item"] = exact("work_item", tid("wi", 3), 1)
	r.put(other, r.first("finding", 0, tid("fnd", 1), object{"validation_targets": nil, "blocks": nil}))
	c := r.with(tid("cnd", 1), nil)
	r.given.Branch, r.given.Subject.Tree, r.given.Subject.Base = "prifly/wi-1", c["tree"].(string), c["base"].(string)
	set(r.body, "contents/subject/tree", c["tree"])
	set(r.body, "contents/subject/base", c["base"])
	quality, probes, versions, err := Checklists()
	reg, err2 := registry()
	if err := errors.Join(err, err2); err != nil {
		t.Fatal(err)
	}
	var answers, tried list
	for _, c := range quality {
		answers = append(answers, object{"profile": c.Profile, "version": c.Version, "criterion": c.Criterion, "result": "PASS", "reason": "x", "evidence": list{"e1"}, "accepted": list{}, "findings": list{}})
	}
	for _, p := range probes {
		tried = append(tried, object{"profile": p.Profile, "version": p.Version, "probe": p.Probe, "probe_version": p.ProbeVersion, "outcome": "FOUND_NOTHING", "evidence": list{"e2"}, "accepted": list{}, "findings": list{}, "limitations": list{}, "inspected": list{"a.go"}, "coverage": "x"})
	}
	set(r.body, "contents/quality", answers)
	set(r.body, "contents/probes", tried)
	set(r.body, "findings/0/violated", list{object{"id": tid("req", 1), "revision": 1}, object{"id": tid("cst", 1), "revision": 1}})
	inputs := list{exact("candidate", tid("cnd", 1), 1), exact("verification_plan", tid("vpl", 1), 1), exact("delivery_baseline", tid("dbl", 1), 1), exact("phase_release", tid("phr", 1), 1)}
	for _, v := range versions {
		inputs = append(inputs, exact(v.Kind, v.ID, v.Revision))
	}
	r.set = object{"work_item": at("work_item", "wi", 1), "role": "REVIEWER", "role_contract": "role.reviewer/v2", "job_contract": "review.candidate/v2", "job": at("worker_job", "job", 13), "inputs": inputs}
	schema, _ := reg.Contents(r.who.Job)
	r.given.Contents = fmt.Sprintf("%x", sha256.Sum256(schema))
	r.Judge = &Judge{Lane: r.DB.Lane, Published: r.DB.Published, Actor: tid("act", 1), Results: reg, Given: func(context.Context, *store.View, string) (Given, error) { return r.given, r.lost }}
	return r
}

// handed has attempt 13 hand in the body and end.
func (r *court) handed() string {
	r.Helper()
	k := &saved.Keeper{Lane: r.DB.Lane, Published: r.DB.Published, Generation: 7, Actor: tid("act", 1), Now: func() time.Time { return attempttest.Start }}
	id := tid("att", 13)
	secret, b := attempts.Bind(r.who, attempttest.Start.Add(time.Hour), attempts.Result)
	_, err := k.Bind(ctx, attempttest.Command(2001), "work_item", b)
	raw, err2 := json.Marshal(r.body)
	msg, err3 := json.Marshal(attempts.Message{SchemaVersion: 1, Kind: attempts.Result, CommandID: tid("cmd", 2002), Identity: r.who, Status: "completed", Body: raw})
	if err := errors.Join(err, err2, err3); err != nil {
		r.Fatal(err)
	}
	if reply, why, err := k.Accept(ctx, id, secret.Bytes(), msg, true, 0); err != nil || reply.Outcome != attempts.Released {
		r.Fatal(reply, why, err)
	}
	r.put(r.with(id, object{"state": "TERMINATED", "terminal_result": "COMPLETED"}))
	r.put(r.with(id, r.set))
	return id
}

func (r *court) waiting(want ...string) {
	r.Helper()
	if all, err := r.Waiting(ctx); err != nil || !slices.Equal(all, want) {
		r.Errorf("%q %v, want %q", all, err, want)
	}
}

// lane is a lane that does what a test says.
type lane func(store.Command, publication.Decide) (publication.Answer, error)

func (l lane) Submit(_ context.Context, c store.Command, d publication.Decide) (publication.Answer, error) {
	return l(c, d)
}

func TestTheChecklists(t *testing.T) {
	quality, probes, versions, err := Checklists()
	if err != nil || len(quality) != 47 || len(probes) != 18 || len(versions) != 7 {
		t.Fatal(len(quality), len(probes), len(versions), err)
	}
	if quality[2] != (Criterion{"implementation-quality", "v1", "IM-03"}) || probes[17] != (Attack{"ai-code-traps", "v1", "AA-08", "v1"}) || versions[0] != (store.Ref{Kind: "rubric_profile", ID: "rbp_26be6135a921c273526cb6e8251acc9a", Revision: 1}) {
		t.Error(quality, probes, versions)
	}
	if names := slices.Concat(rubrics, attacks); !slices.Equal(names, []string{"implementation-quality/v1", "review-inspection-quality/v1", "evidence-provenance-quality/v1", "security-engineering-quality/v1", "documentation-quality/v1", "candidate-probes/v1", "ai-code-traps/v1"}) {
		t.Errorf("%q", names)
	}
}

func TestGivenUp(t *testing.T) {
	t.Parallel()
	r := sits(t)
	r.set["inputs"] = r.set["inputs"].(list)[:1]
	attempt := r.handed()
	r.waiting(attempt)
	var first Verdict
	r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
		r.Judge.Lane = r.DB.Lane
		first, _ = r.GiveUp(ctx, attempt, errors.New("no memory\ufffd")) // somebody else is faster
		return r.DB.Lane.Submit(ctx, c, d)
	})
	v, err := r.GiveUp(ctx, attempt, errors.New("too late"))
	if err != nil || v.Kind != "incomplete_review" || !slices.Equal(v.Missing, []string{"nobody could judge it: no memory\ufffd"}) || !reflect.DeepEqual(v, first) || r.with(wi, nil)["state"] != "IN_REVIEW" {
		t.Errorf("%+v %v", v, err)
	}
	if again, err := r.Judge.Judge(ctx, attempt); err != nil || !reflect.DeepEqual(again, v) {
		t.Errorf("%+v %v", again, err)
	}
	rec := r.with(v.ID, object{"missing": nil})
	if want := (object{"kind": "incomplete_review", "schema_version": json.Number("1"), "id": v.ID, "revision": json.Number("1"), "work_item": exact("work_item", wi, json.Number("2")),
		"candidate": exact("candidate", tid("cnd", 1), json.Number("1")), "attempt": at("worker_attempt", "att", 13)}); !reflect.DeepEqual(rec, want) {
		t.Errorf("%v", rec)
	}
	r.waiting()
	if !slices.Contains(Types()[JudgeType].Needs, JudgeType) {
		t.Error("two verdicts could be published together")
	}
}

func TestWhatNobodyJudges(t *testing.T) {
	t.Parallel()
	for name, how := range map[string]func(*court){
		"it failed": func(r *court) { r.set["terminal_result"] = "FAILED" },
		"it is an Implementer's": func(r *court) {
			maps.Copy(r.set, object{"role": "IMPLEMENTER", "role_contract": "role.implementer/v1", "job_contract": "implement.change/v1"})
		},
		"the item is cancelled": func(r *court) { r.put(r.with(wi, object{"state": "CANCELLED"})) },
	} {
		r := sits(t)
		how(r)
		attempt := r.handed()
		r.waiting()
		_, err := r.Judge.Judge(ctx, attempt)
		_, err2 := r.GiveUp(ctx, attempt, errors.New("x"))
		if _, known, err3 := Of(ctx, r.DB.Published, attempt); !errors.Is(err, candidate.ErrNotYet) || !errors.Is(err2, candidate.ErrNotYet) || known || err3 != nil {
			t.Error(name, err, err2, known, err3)
		}
	}
}

func TestOnlyWhatIsSavedIsAnswered(t *testing.T) {
	t.Parallel()
	r, broken := sits(t), errors.New("the disk fails")
	attempt := r.handed()
	refused := func(want error, l lane) {
		t.Helper()
		r.Judge.Lane = l
		v, err := r.GiveUp(ctx, attempt, errors.New("x"))
		if _, known, err2 := Of(ctx, r.DB.Published, attempt); !errors.Is(err, want) || v.ID != "" || known || err2 != nil {
			t.Error(want, v, err, known, err2)
		}
		r.waiting(attempt)
	}
	refused(broken, func(store.Command, publication.Decide) (a publication.Answer, _ error) { return a, broken })
	refused(candidate.ErrNotYet, func(store.Command, publication.Decide) (publication.Answer, error) {
		return publication.Answer{Disposition: publication.Unresolved}, nil // it isn't published yet
	})
	refused(candidate.ErrNotYet, func(c store.Command, d publication.Decide) (publication.Answer, error) {
		r.put(r.with(wi, object{"goal": "another"})) // since it was read
		return r.DB.Lane.Submit(ctx, c, d)
	})
	r.put(r.first("review_result", 1, tid("rvr", 1), object{"attempt": at("worker_attempt", "att", 13), "work_item": exact("work_item", wi, 3), "baselines": list{exact("delivery_baseline", tid("dbl", 1), 1)}}))
	r.waiting()
	if v, known, err := Of(ctx, r.DB.Published, attempt); err != nil || !known || v.ID != tid("rvr", 1) || v.Verdict != "APPROVED" {
		t.Error(v, known, err)
	}
}

// before has attempt 13 go on from 15, a review of this candidate, and that one from 14, with set.
func (r *court) before(set object) {
	review := maps.Clone(r.set)
	r.put(r.with(tid("att", 14), review))
	r.put(r.with(tid("att", 14), set))
	review["predecessor"] = at("worker_attempt", "att", 14)
	r.put(r.with(tid("att", 15), review))
	r.set["predecessor"] = at("worker_attempt", "att", 15)
}

func TestWhatDoesNotCount(t *testing.T) {
	const from, alone = "the Reviewer isn't independent: it goes on from ", ", which wasn't a review of this candidate alone"
	att := func(n int) string { return tid("att", n) }
	inputs := func(all ...any) object { return object{"inputs": append(list{exact("work_item", wi, 1)}, all...)} }
	notGiven := "what the Reviewer was given isn't " + tid("cnd", 1)
	violates := func(all ...any) func(*court) {
		return func(r *court) {
			var refs list
			for i := 0; i < len(all); i += 2 {
				refs = append(refs, object{"id": all[i], "revision": all[i+1]})
			}
			set(r.body, "findings/0/violated", refs)
		}
	}
	another := func(name, value string, in func(*Subject) *string) func(*court) {
		return func(r *court) { *in(&r.given.Subject) = value; set(r.body, "contents/subject/"+name, value) }
	}
	const gone = `Finding "f1" names what isn't there, or was given in another revision: `
	for name, one := range map[string]struct {
		how  func(*court)
		want []string
	}{
		"an obligation without a word": {func(r *court) { r.given.Obligations = append(r.given.Obligations, "O3") }, []string{`nothing is said of obligation "O3"`}},
		"the maker's own job":          {func(r *court) { r.set["job"] = r.with(att(1), nil)["job"] }, []string{"the Reviewer isn't independent of " + att(1) + ", which made the candidate"}},
		"the maker goes on":            {func(r *court) { r.set["predecessor"] = at("worker_attempt", "att", 1) }, []string{from + att(1) + alone}},
		"it reviewed an older one":     {func(r *court) { r.before(inputs(exact("candidate", tid("cnd", 2), 1))) }, []string{from + att(14) + alone}},
		"it reviewed two": {func(r *court) {
			r.before(inputs(exact("candidate", tid("cnd", 1), 1), exact("candidate", tid("cnd", 2), 1)))
		}, []string{from + att(14) + alone}},
		"it reviewed none": {func(r *court) { r.before(inputs()) }, []string{from + att(14) + alone}},
		"a Rebaser goes on": {func(r *court) {
			r.before(object{"role": "REBASER", "role_contract": "role.rebaser/v1", "job_contract": "rebase.change/v1"})
		}, []string{from + att(14) + alone}},
		"a candidate since":       {func(r *court) { r.put(r.admitted(3)) }, []string{"another candidate came after it: " + tid("cnd", 3)}},
		"a Finding changed since": {func(r *court) { r.put(r.with(tid("fnd", 1), object{"claim": "another"})) }, []string{tid("fnd", 1) + " has changed since the review began: it was given in revision 1"}},
		"no such record":          {violates(tid("req", 77), 1), []string{gone + tid("req", 77) + " in revision 1"}},
		"no such revisions":       {violates(tid("req", 1), 2, tid("req", 1), 1, wi, 3), []string{gone + tid("req", 1) + " in revision 2, " + wi + " in revision 3"}},
		"an input's old revision": {func(r *court) {
			r.put(r.with(tid("cst", 1), object{"statement": "another"}), r.with(tid("vpl", 1), nil))
			violates(tid("cst", 1), 2, tid("vpl", 1), 2)(r)
		}, []string{gone + tid("cst", 1) + " in revision 2, " + tid("vpl", 1) + " in revision 2"}},
		"much at once": {func(r *court) {
			violates(tid("req", 77), 1)(r)
			second := maps.Clone(r.body["findings"].(list)[0].(object))
			second["id"] = "f2"
			r.body["findings"] = append(r.body["findings"].(list), second)
			set(r.body, "contents/checks/0/commit", strings.Repeat("9", 40))
			another("commit", strings.Repeat("9", 40), func(s *Subject) *string { return &s.Commit })(r)
			r.set["job"], r.set["predecessor"] = r.with(att(1), nil)["job"], at("worker_attempt", "att", 1)
			r.put(r.admitted(3))
		}, []string{notGiven, gone + tid("req", 77) + " in revision 1", strings.Replace(gone+tid("req", 77)+" in revision 1", "f1", "f2", 1), "the Reviewer isn't independent of " + att(1) + ", which made the candidate", from + att(1) + alone, "another candidate came after it: " + tid("cnd", 3)}},
		"another candidate given": {another("candidate", tid("cnd", 9), func(s *Subject) *string { return &s.Candidate }), []string{notGiven}},
		"another tree given":      {another("tree", strings.Repeat("9", 40), func(s *Subject) *string { return &s.Tree }), []string{notGiven}},
		"another base given":      {another("base", strings.Repeat("9", 40), func(s *Subject) *string { return &s.Base }), []string{notGiven}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := sits(t)
			one.how(r)
			attempt := r.handed()
			r.waiting(attempt)
			item := r.with(wi, nil)
			v, err := r.Judge.Judge(ctx, attempt)
			if err != nil || v.Kind != "incomplete_review" || v.Verdict != "" || !slices.Equal(v.Missing, one.want) {
				t.Errorf("%+v %v", v, err)
			}
			if now := r.with(wi, nil); !reflect.DeepEqual(now, item) || now["state"] != "IN_REVIEW" {
				t.Error(now)
			}
			r.lost = errors.New("this must not be asked again")
			if again, err := r.Judge.Judge(ctx, attempt); err != nil || !reflect.DeepEqual(again, v) {
				t.Errorf("%+v %v", again, err)
			}
			r.waiting()
		})
	}
}

func TestEveryChecklistIsAsked(t *testing.T) {
	t.Parallel()
	r := sits(t)
	short := example(t)["contents"].(object) // it answers what was handed over, and that isn't every question
	set(r.body, "contents/quality", short["quality"])
	set(r.body, "contents/probes", list{})
	v, err := r.Judge.Judge(ctx, r.handed())
	quality, probes, _, _ := Checklists()
	if err != nil || len(v.Missing) != len(quality)-2+len(probes) {
		t.Errorf("%d missing of %d and %d: %v", len(v.Missing), len(quality), len(probes), err)
	}
	for _, want := range []string{`criterion "RV-01" of "review-inspection-quality" "v1"`, `probe "AP-10" "v1" of "candidate-probes" "v1"`, `probe "AA-08" "v1" of "ai-code-traps" "v1"`} {
		if !slices.Contains(v.Missing, "nothing is said of "+want) {
			t.Error(want)
		}
	}
}

func TestWhatSaysNothingOfTheReview(t *testing.T) {
	broken, other := errors.New("the disk fails"), errors.New("any other")
	without := func(kind string) func(*court) {
		return func(r *court) {
			r.set["inputs"] = slices.DeleteFunc(r.set["inputs"].(list), func(v any) bool { return v.(object)["kind"] == kind })
		}
	}
	for name, one := range map[string]struct {
		how  func(*court)
		want error
	}{
		"what was given fails": {func(r *court) { r.lost = broken }, broken},
		"another schema":       {func(r *court) { r.given.Contents = "x" }, other},
		"a Finding is lost":    {func(r *court) { r.given.Prior[0].ID = tid("fnd", 9) }, other},
		"no candidate":         {without("candidate"), candidate.ErrInputs},
		"two candidates": {func(r *court) {
			r.put(r.admitted(3))
			r.set["inputs"] = append(r.set["inputs"].(list), exact("candidate", tid("cnd", 3), 1))
		}, candidate.ErrInputs},
		"no plan":      {without("verification_plan"), candidate.ErrInputs},
		"no baseline":  {without("delivery_baseline"), candidate.ErrInputs},
		"no release":   {without("phase_release"), candidate.ErrInputs},
		"no checklist": {without("rubric_profile"), candidate.ErrInputs},
		"one too few":  {func(r *court) { all := r.set["inputs"].(list); r.set["inputs"] = all[:len(all)-1] }, candidate.ErrInputs},
		"another version": {func(r *court) {
			all := r.set["inputs"].(list)
			all[6] = exact("rubric_profile", all[6].(object)["id"].(string), 2)
		}, candidate.ErrInputs},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := sits(t)
			r.given.Obligations = append(r.given.Obligations, "O3") // it would be incomplete
			one.how(r)
			attempt := r.handed()
			if v, err := r.Judge.Judge(ctx, attempt); err == nil || errors.Is(err, one.want) == (one.want == other) || errors.Is(err, candidate.ErrNotYet) || v.ID != "" {
				t.Errorf("%+v %v", v, err)
			}
			if _, known, err := Of(ctx, r.DB.Published, attempt); known || err != nil {
				t.Error("it is saved", err)
			}
			r.waiting(attempt)
		})
	}
}

// What a read would have shown isn't left out if the read fails.
func TestNoReadFailsInSilence(t *testing.T) {
	r := sits(t)
	r.before(object{"inputs": list{exact("work_item", wi, 1)}})
	set(r.body, "findings/0/violated", list{object{"id": tid("req", 1), "revision": 1}, object{"id": tid("req", 77), "revision": 1}})
	r.set["job"] = r.with(tid("att", 1), nil)["job"]
	r.put(r.admitted(3))
	attempt := r.handed()
	look := func(ctx context.Context) (out []string, err error) {
		return out, r.DB.Published.Read(func(v *store.View) error {
			s, err := about(ctx, v, attempt)
			if err == nil {
				out, err = r.missing(ctx, v, &s)
			}
			if err == nil {
				var w store.Write
				err = r.complete(ctx, v, &w, s) // what it would save
				out = append(out, fmt.Sprint(len(w.Records)))
			}
			return err
		})
	}
	want, err := look(ctx)
	n, done := 0, false
	for ; !done; n++ {
		c := &breaks{Context: ctx}
		c.n.Store(int32(n + 1))
		got, err := look(c)
		if done = c.n.Load() > 0; err == nil && !slices.Equal(got, want) {
			t.Errorf("read %d: %q", n, got)
		}
	}
	over, stop := context.WithCancel(ctx)
	stop()
	_, e1 := r.Waiting(over)
	if _, _, e2 := Of(over, r.DB.Published, attempt); e1 == nil || e2 == nil {
		t.Error(e1, e2)
	}
	all := rubrics
	defer func() { rubrics = all }()
	rubrics = append(rubrics, "none/v1")
	if _, e := look(ctx); err != nil || len(want) != 5 || n < 10 || e == nil {
		t.Error(want, n, err, e)
	}
}
