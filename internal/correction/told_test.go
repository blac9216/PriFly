//go:build linux

package correction

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/review"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/prompts"
)

var away = errors.New("GitHub is away")

func reads(err error) review.Reader {
	return review.Reader{
		Shown: func(context.Context, *store.View, string, string) (int64, string, error) {
			return 12, "prifly/wi-1", err
		},
		Protected: func(context.Context, *store.View, candidate.Candidate) ([]string, error) {
			return []string{"the ${suite}"}, nil
		},
	}
}

// told is what the next attempt of Work Item 1 is told, which is its job and these fields.
func (r *rig) told(job, after string, fields ...string) (Step, map[string]packets.Input) {
	r.Helper()
	step, _, err := r.next(wi)
	if err != nil || step.Job != job || step.After != after {
		r.Fatalf("%+v %v", step, err)
	}
	out, err := r.tell(step, reads(nil))
	if err != nil || !slices.Equal(slices.Sorted(maps.Keys(out)), slices.Sorted(slices.Values(fields))) {
		r.Fatalf("%q %v", slices.Sorted(maps.Keys(out)), err)
	}
	return step, out
}

func (r *rig) tell(step Step, reader review.Reader) (out map[string]packets.Input, err error) {
	_ = r.Published.Read(func(v *store.View) error { out, err = Told(ctx, v, step, reader); return nil })
	return out, err
}

// refers wants these records in a field, each as it is stored now.
func (r *rig) refers(in packets.Input, authority string, ids ...string) {
	r.Helper()
	var got []string
	_ = r.Published.Read(func(v *store.View) error {
		for _, one := range in.References {
			raw, _, err := v.Record(ctx, one.ID)
			if err != nil || one.Attached == nil || string(one.Attached.Bytes) != string(raw) || one.Authority != authority || one.Kind != r.with(one.ID, nil)["kind"] {
				r.Errorf("%+v is not the record: %v", one, err)
			}
			got = append(got, one.ID)
		}
		return nil
	})
	if !slices.Equal(got, ids) {
		r.Errorf("%q, want %q", got, ids)
	}
}

// lacks wants these lines of what the last attempt lacked, under the sentence that says so.
func (r *rig) lacks(in packets.Input, want ...string) {
	r.Helper()
	var got []string
	what, text, _ := strings.Cut(in.Text, "\n")
	if err := json.Unmarshal([]byte(text), &got); err != nil || what != "The last attempt gave nothing that counts. This is what it lacked, all of it:" || !slices.Equal(got, want) {
		r.Errorf("%q, want %q: %v", in.Text, want, err)
	}
}

const (
	last, lacked = "continuation.checkpoints", "continuation.changes"
	task         = "inputs.task."
)

func TestWhatAnImplementerIsTold(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Incomplete)
	step, out := r.told(Again, att1, last, lacked)
	r.refers(out[last], "evidence", att1)
	r.lacks(out[lacked], "nothing was run", "and nothing is said")
	step.Lacks = []string{`the answer says "${x} {{{y}}"`}
	out, err := r.tell(step, review.Reader{})
	r.lacks(out[lacked], step.Lacks...)
	if text := out[lacked].Text; err != nil || strings.Contains(text, "${") || strings.Contains(text, "{{") {
		t.Errorf("%q %v", text, err)
	}
	step.Lacks, step.After = nil, ""
	if out, err := r.tell(step, review.Reader{}); err != nil || len(out) != 1 || out["continuation"].Empty == "" {
		t.Errorf("a first attempt: %+v %v", out, err)
	}

	r = asks(t)
	correction := func(after string) (Step, packets.Input) {
		t.Helper()
		step, out := r.told(Correct, after, task+"current_candidate", task+"prior_review", task+"prior_evidence", task+"finding_set", last, lacked)
		r.refers(out[last], "evidence", after)
		r.refers(out[task+"current_candidate"], "evidence", tid("cnd", 1))
		r.refers(out[task+"prior_review"], "evidence", tid("rvr", 3))
		r.refers(out[task+"prior_evidence"], "evidence", tid("evd", 1))
		r.refers(out[task+"finding_set"], "governing", tid("fnd", 1), tid("fnd", 2))
		return step, out[lacked]
	}
	if _, nothing := correction(att1); nothing.Empty == "" {
		t.Errorf("the attempt before it lacked nothing: %+v", nothing)
	}
	r.item("IMPLEMENTING")
	r.attempt(5, "FAILED", object{"job_contract": "implement.current-correction/v2", "inputs": list{exact("candidate", tid("cnd", 1), 1), exact("finding", tid("fnd", 1), 1), exact("finding", tid("fnd", 2), 1)}})
	step, why := correction(tid("att", 5))
	r.lacks(why, tid("att", 5)+" ended with no result: it is FAILED")
	r.put(r.with(tid("fnd", 2), object{"proposal": "FOLLOW_UP"}))
	if _, err := r.tell(step, review.Reader{}); !errors.Is(err, candidate.ErrNotYet) {
		t.Errorf("a Finding has changed: %v", err)
	}
	step.Findings = []store.Ref{finding(9, 1)}
	if _, err := r.tell(step, review.Reader{}); err == nil || !strings.HasSuffix(err.Error(), "there is no such record") {
		t.Errorf("a Finding isn't there: %v", err)
	}
}

func TestWhatAReviewerIsTold(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Admitted)
	r.item("IN_REVIEW")
	step, out := r.told(Review, "", "continuation", "assignment.success_conditions", task+"candidate", task+"supplied_evidence", task+"finding_set")
	r.refers(out[task+"candidate"], "evidence", tid("cnd", 1))
	r.refers(out[task+"supplied_evidence"], "evidence", tid("evd", 1))
	if out[task+"finding_set"].Empty == "" {
		t.Error("nothing says that no Finding is open")
	}
	if _, err := r.tell(step, reads(away)); !errors.Is(err, away) {
		t.Error("with no pull request on record:", err)
	}
	r.found(1, nil)
	r.found(2, nil)
	out, err := r.tell(step, reads(nil))
	if err != nil {
		t.Fatal(err)
	}
	r.refers(out[task+"finding_set"], "governing", tid("fnd", 1), tid("fnd", 2))
	what, text, _ := strings.Cut(out["assignment.success_conditions"].Text, "\n")
	if what != "The review counts only if it answers all of this, each entry under the member of contents that has its name:" {
		t.Errorf("%q", what)
	}
	asked, g := review.Submission{}, review.Given{} // the first as the judge reads an answer
	_ = r.Published.Read(func(v *store.View) error { g, err = reads(nil).Of(ctx, v, tid("cnd", 1)); return nil })
	if err := errors.Join(err, json.Unmarshal([]byte(text), &asked)); err != nil {
		t.Fatal(err)
	}
	got := review.Given{Subject: asked.Subject, Evidence: g.Evidence, Branch: g.Branch, Again: asked.Checks[0].Covers,
		Quality:     each(asked.Quality, func(q review.Judged) review.Criterion { return q.Criterion }),
		Obligations: each(asked.Conformance, func(q review.Judged) string { return q.Obligation }),
		Conditions:  each(asked.Workflow, func(q review.Judged) string { return q.Condition }),
		Attacks:     each(asked.Probes, func(p review.Probe) review.Attack { return p.Attack })}
	for _, f := range asked.Prior {
		got.Prior = append(got.Prior, store.Ref{Kind: "finding", ID: f.Finding, Revision: f.Revision})
	}
	if !reflect.DeepEqual(got, g) || len(g.Quality) == 0 || len(g.Attacks) == 0 {
		t.Errorf("%+v\nis asked, and the judge wants\n%+v", got, g)
	}
	r.reviewed(5, 1, "") // and the next one is told what this one lacked
	_, out = r.told(Review, tid("att", 5), last, lacked, "assignment.success_conditions", task+"candidate", task+"supplied_evidence", task+"finding_set")
	r.refers(out[last], "evidence", tid("att", 5))
	r.lacks(out[lacked], "nothing is said of O2")
}

// equipped is what whoever equips an attempt adds to what it is told, and the manifest of both. It fills in every field that
// is missing, but for these.
func equipped(t *testing.T, job string, told map[string]packets.Input, but ...string) (packets.Manifest, error) {
	t.Helper()
	j, err := prompts.ForJob(job)
	reg := &results.Registry{}
	for name, register := range map[string]func(*results.Registry, string) error{Again: candidate.Register, Correct: Register, Review: review.Register} {
		err = errors.Join(err, register(reg, name))
	}
	if err != nil {
		t.Fatal(err)
	}
	const digest = "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881" // of "x"
	one := packets.Input{References: []packets.Reference{{Kind: "record", ID: "x", Source: "x", Authority: "governing", Scope: "x", Revision: "1", Digest: digest,
		Attached: &packets.Content{Bytes: []byte("x"), Digest: digest, Revision: "1"}}}}
	given := maps.Clone(told)
	files := slices.Contains(j.Tools, "ArtifactWrite")
	for _, kind := range append(j.Tools, "ContextRead") {
		name := "tools." + strings.ToLower(kind)
		given[name+".category"], given[name+".need"] = packets.Input{Text: kind}, packets.Input{Text: "required"}
	}
	pin := &packets.Pin{ID: "x", Revision: 1, Digest: digest}
	a := packets.Assignment{Subject: attempts.Subject{ID: "x", Revision: 1, Digest: digest}, Given: given, Limit: 1 << 20, Files: files, Harness: pin, Fixtures: pin}
	if slices.Contains(but, "harness") {
		a.Harness = nil
	}
	for {
		m, err := packets.Build(ctx, job, a, reg)
		var no *packets.Refusal
		if !errors.As(err, &no) || slices.Contains(but, no.Input) {
			return m, err
		}
		if no.Reason == packets.Missing {
			given[no.Input] = packets.Input{Text: "/x"}
		} else if no.Reason == packets.Malformed && given[no.Input].Text == "/x" {
			given[no.Input] = one
		} else {
			t.Fatal(err)
		}
	}
}

func TestThePacketOfEachStep(t *testing.T) {
	again, correct, reviews := begin(t), asks(t), begin(t)
	again.judged(1, candidate.Incomplete)
	reviews.judged(1, candidate.Admitted)
	reviews.item("IN_REVIEW")
	for job, r := range map[string]*rig{Again: again, Correct: correct, Review: reviews} {
		step, _, err := r.next(wi)
		if err != nil || step.Job != job {
			t.Fatalf("%+v %v", step, err)
		}
		told, err := r.tell(step, reads(nil))
		if err != nil {
			t.Fatal(err)
		}
		m, err := equipped(t, job, told)
		if err = errors.Join(err, m.ForDispatch()); err != nil {
			t.Errorf("%s: %v", job, err)
		}
		for name := range told {
			less := maps.Clone(told)
			delete(less, name)
			var no *packets.Refusal
			if _, err := equipped(t, job, less, name); name != "continuation" && (!errors.As(err, &no) || *no != packets.Refusal{Input: name, Reason: packets.Missing}) { // without that, it goes on from another one
				t.Errorf("%s without %s: %v", job, name, err)
			}
		}
		m, err = equipped(t, job, told, "harness")
		if err != nil || m.ForDispatch() == nil {
			t.Errorf("%s with no Route's harness: %v", job, err)
		}
	}
}
