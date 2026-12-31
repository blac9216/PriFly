//go:build linux

package review

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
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
	who attempts.Identity
	set object // of the attempt
}

func sits(t *testing.T) *court {
	types := Types()
	maps.Copy(types, saved.Types())
	r := &court{rig: &rig{T: t, DB: attempttest.Admitted(t, types)}}
	r.who = r.Who(t, 13)
	r.who.Job = "a job/v1"
	r.submit()
	r.set = object{"work_item": at("work_item", "wi", 1), "role": "REVIEWER", "role_contract": "role.reviewer/v2", "job_contract": "review.candidate/v2", "job": at("worker_job", "job", 13), "inputs": list{exact("candidate", tid("cnd", 1), 1)}}
	r.Judge = &Judge{Lane: r.DB.Lane, Published: r.DB.Published, Actor: tid("act", 1)}
	return r
}

// handed has attempt 13 hand in the body and end.
func (r *court) handed() string {
	r.Helper()
	k := &saved.Keeper{Lane: r.DB.Lane, Published: r.DB.Published, Generation: 7, Actor: tid("act", 1), Now: func() time.Time { return attempttest.Start }}
	id := tid("att", 13)
	secret, b := attempts.Bind(r.who, attempttest.Start.Add(time.Hour), attempts.Result)
	_, err := k.Bind(ctx, attempttest.Command(2001), "work_item", b)
	raw, err2 := json.Marshal(example(r.T))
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
	attempt := r.handed()
	r.waiting(attempt)
	var first Verdict
	r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
		r.Judge.Lane = r.DB.Lane
		first, _ = r.GiveUp(ctx, attempt, errors.New("no memory")) // somebody else is faster
		return r.DB.Lane.Submit(ctx, c, d)
	})
	v, err := r.GiveUp(ctx, attempt, errors.New("too late"))
	if err != nil || v.Kind != "incomplete_review" || !slices.Equal(v.Missing, []string{"nobody could judge it: no memory"}) || !reflect.DeepEqual(v, first) || r.with(wi, nil)["state"] != "IN_REVIEW" {
		t.Errorf("%+v %v", v, err)
	}
	if again, err := r.GiveUp(ctx, attempt, errors.New("again")); err != nil || !reflect.DeepEqual(again, v) {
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
		_, err := r.GiveUp(ctx, attempt, errors.New("x"))
		if _, known, err2 := Of(ctx, r.DB.Published, attempt); !errors.Is(err, candidate.ErrNotYet) || known || err2 != nil {
			t.Error(name, err, known, err2)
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
