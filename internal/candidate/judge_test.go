//go:build linux

package candidate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/github"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// hub stands in for Git: what it says, and what it was asked.
type hub struct {
	sync.Mutex // for did
	gittransport.Look
	text, take, look error
	did              []string
	meanwhile        func()
}

func (h *hub) add(did string) { h.Lock(); h.did = append(h.did, did); h.Unlock() }
func (h *hub) Text(_ context.Context, text string) error {
	h.add(text)
	if strings.Contains(text, "KEY") {
		return gittransport.ErrRefused
	} else if strings.HasPrefix(text, "Example: refuse") || !errors.Is(h.text, gittransport.ErrRefused) {
		return h.text
	}
	return nil
}
func (h *hub) Take(_ context.Context, tree string, k gittransport.Candidate) (int64, error) {
	h.add(fmt.Sprint("take ", tree, k))
	return 1, h.take
}

// git keeps the name of the method apart from that of the type that hub holds.
type git struct{ *hub }

func (g git) Look(_ context.Context, tree string, k gittransport.Candidate) (gittransport.Look, error) {
	g.add(fmt.Sprint("look ", tree, k))
	if g.meanwhile != nil {
		g.meanwhile()
	}
	return g.hub.Look, g.look
}

var _ Git = (*gittransport.Copy)(nil)

// court is a Judge whose caller gives what the test says.
type court struct {
	*rig
	*Judge
	hub    *hub
	body   object // the example, for a test to change
	given  Given
	lost   error
	inputs []any
}

func exact(kind, prefix string, n int) object {
	return object{"kind": kind, "id": tid(prefix, n), "revision": 1}
}

func commit(c string) string { return strings.Repeat(c, 40) }

func sits(t *testing.T) *court {
	t.Parallel()
	r := &court{rig: start(t, Types()), body: example(t), inputs: []any{exact("work_item", "wi", 1), exact("verification_plan", "vpl", 1), exact("delivery_baseline", "dbl", 1)}, hub: &hub{Look: gittransport.Look{Tree: commit("b"), Paths: []string{"docs/a.md", "src/a.go"}}}}
	reg, job := &results.Registry{}, r.Who(t, 1).Job
	r.ok(Register(reg, job))
	schema, _ := reg.Contents(job)
	r.given = Given{Tree: "/work", Commit: gittransport.Candidate{Base: commit("c"), Before: commit("d"), Paths: []string{"src/"}}, Contents: hash(schema), Stated: true}
	r.Judge = &Judge{Lane: r.DB.Lane, Published: r.DB.Published, Actor: tid("act", 1), Results: reg, Git: git{r.hub},
		Given: func(context.Context, *store.View, string) (Given, error) { return r.given, r.lost }}
	r.put(attempttest.Fixture(t, "verification_plan", 0, tid("vpl", 1), object{"revision": json.Number("0")}))
	return r
}

// handed is a rig's, for an attempt that was given a verification plan and a baseline.
func (r *court) handed(n int, body object) string {
	attempt := r.rig.handed(n, body)
	r.change(attempt, "inputs", r.inputs)
	return attempt
}

func TestAnIncompleteOneIsSaved(t *testing.T) {
	refused, hidden := fmt.Errorf("%w: one", gittransport.ErrRefused), "the reason itself looks like a secret, such as a file's name"
	with := func(path string, value any) func(*court) { return func(r *court) { set(r.body, path, value) } }
	for name, one := range map[string]struct {
		how  func(*court)
		want []string
	}{
		"an outcome not met": {with("contents/outcomes/0/status", "NOT_MET"), []string{`outcome "O1" is not met: ` + example(t)["contents"].(object)["outcomes"].([]any)[0].(object)["how"].(string)}},
		"three checks for one ID": {func(r *court) {
			m := r.body["contents"].(object)
			m["checks"] = append(m["checks"].([]any), m["checks"].([]any)[0], m["checks"].([]any)[0])
		}, []string{`check "e1" is there twice`}},
		"no contents": {with("contents/checks", nil), []string{"the result can't be read: " + results.WrongContents.Error()}},
		"another base": {func(r *court) { set(r.body, "contents/candidate/base", commit("9")) },
			[]string{"the work began on " + commit("c")}},
		"a text that closes an issue": {with("contents/draft/change", "This fixes #12."), []string{github.ErrText.Error() + `: it would close an issue: " fixes #1"`}},
		"a secret in the text":        {func(r *court) { r.hub.text = refused }, []string{"refused: one"}},
		"a commit that is refused":    {func(r *court) { r.hub.take = refused }, []string{"refused: one"}},
		"too much in the folder":      {func(r *court) { r.hub.look = refused }, []string{"refused: one"}},
		"another tree, and a file too many": {func(r *court) {
			set(r.body, "contents/candidate/tree", commit("9"))
			set(r.body, "contents/candidate/paths", []any{"src/a.go", "docs/a.md", "x"})
		}, []string{"the commit's tree is " + commit("b"), `the files that the commit changes are ["docs/a.md" "src/a.go"]`}},
		"a key for a name":                {func(r *court) { r.hub.take = fmt.Errorf("%w: KEY", gittransport.ErrRefused) }, []string{hidden}},
		"a key for a name beside another": {func(r *court) { r.hub.Left, r.hub.Tree = []string{"KEY"}, commit("9") }, []string{"the commit's tree is " + commit("9"), hidden}},
		"a file too deep":                 {func(r *court) { r.hub.Paths = []string{strings.Repeat("d/", 100) + "x"} }, []string{`the files that the commit changes are ["` + strings.Repeat("d/", 100) + `x"]`, "the commit has a file below more than 99 folders"}},
		"a renamed file":                  {func(r *court) { r.hub.Paths = append(r.hub.Paths, "src/b.go") }, []string{`the files that the commit changes are ["docs/a.md" "src/a.go" "src/b.go"]`}},
		"very much in the folder":         {func(r *court) { r.hub.Left = slices.Repeat([]string{"é"}, 1000) }, []string{"the workspace holds what isn't in the commit: [" + strings.Repeat("\"é\" ", 249) + "\"é\""}},
		"more in the folder":              {func(r *court) { r.hub.Left = []string{"src/b c.go", "x"} }, []string{`the workspace holds what isn't in the commit: ["src/b c.go" "x"]`}},
	} {
		t.Run(name, func(t *testing.T) {
			r := sits(t)
			one.how(r)
			attempt := r.handed(3, r.body)
			v, err := r.Judge.Judge(ctx, attempt)
			if err != nil || v.Verdict != Incomplete || v.Evidence.ID != "" || v.Item != (store.Ref{Kind: "work_item", ID: tid("wi", 3), Revision: 2}) || !slices.Equal(v.Missing, one.want) {
				t.Errorf("%+v %v", v, err)
			}
			if i := r.now(tid("wi", 3)); i["state"] != "IMPLEMENTING" || i["revision"] != json.Number("2") {
				t.Error(i)
			}
			second := r.handed(24, r.body)
			r.waiting(second)
			if next, err := r.Judge.Judge(ctx, second); err != nil || next.ID == v.ID || !slices.Equal(next.Missing, one.want) {
				t.Errorf("%+v %v", next, err)
			}
			r.lost = errors.New("this must not be asked again")
			if again, err := r.Judge.Judge(ctx, attempt); err != nil || !reflect.DeepEqual(again, v) {
				t.Errorf("%+v %v", again, err)
			}
			r.waiting()
		})
	}
}

func TestWhatSaysNothingOfTheResult(t *testing.T) {
	broken, other := errors.New("the disk fails"), errors.New("any other")
	for name, one := range map[string]struct {
		how  func(r *court, attempt string)
		want error
	}{
		"what was given fails":  {func(r *court, _ string) { r.lost = broken }, broken},
		"another schema":        {func(r *court, _ string) { r.given.Contents = hash(nil) }, other},
		"the item is elsewhere": {func(r *court, _ string) { r.change(tid("wi", 1), "state", "CANCELLED") }, ErrNotYet},
		"it is no Implementer":  {func(r *court, attempt string) { r.reviews(attempt) }, ErrNotYet},
		"it failed":             {func(r *court, attempt string) { r.change(attempt, "terminal_result", "FAILED") }, ErrNotYet},
		"it had no plan":        {func(r *court, attempt string) { r.change(attempt, "inputs", r.inputs[2:]) }, ErrInputs},
		"it had no baseline":    {func(r *court, attempt string) { r.change(attempt, "inputs", r.inputs[:2]) }, ErrInputs},
		"the item changes while Git is asked": {func(r *court, _ string) {
			r.hub.meanwhile = func() { r.change(tid("wi", 1), "goal", "another") }
		}, ErrNotYet},
		"the scanner fails":                   {func(r *court, _ string) { r.hub.text = broken }, broken},
		"nobody can look through the reasons": {func(r *court, _ string) { r.hub.text = broken }, broken},
		"Git fails, and says a key":           {func(r *court, _ string) { r.hub.take = errors.New("KEY") }, other},
		"Git fails":                           {func(r *court, _ string) { r.hub.take = broken }, broken},
		"the look fails":                      {func(r *court, _ string) { r.hub.look = broken }, broken},
		"it isn't published": {func(r *court, _ string) {
			r.Judge.Lane = lane(func(store.Command, publication.Decide) (a publication.Answer, _ error) { return a, nil })
		}, ErrNotYet},
		"the item changes meanwhile": {func(r *court, _ string) {
			r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
				r.change(tid("wi", 1), "state", "CANCELLED")
				return r.DB.Lane.Submit(ctx, c, d)
			})
		}, ErrNotYet},
	} {
		t.Run(name, func(t *testing.T) {
			r := sits(t)
			attempt := r.handed(1, r.body)
			r.ok(r.Coded(ctx, attempt))
			one.how(r, attempt)
			if v, err := r.Judge.Judge(ctx, attempt); err == nil || errors.Is(err, one.want) == (one.want == other) || errors.Is(err, ErrNotYet) != (one.want == ErrNotYet) || v.ID != "" || strings.Contains(err.Error(), "KEY") {
				t.Errorf("%+v %v", v, err)
			}
			if _, known, err := Of(ctx, r.DB.Published, attempt); known || err != nil {
				t.Error("it is saved", err)
			}
		})
	}
}

// lane is a lane that does what a test says.
type lane func(store.Command, publication.Decide) (publication.Answer, error)

func (l lane) Submit(_ context.Context, c store.Command, d publication.Decide) (publication.Answer, error) {
	return l(c, d)
}

func TestManyAskAtOnce(t *testing.T) {
	r := sits(t)
	attempt := r.handed(1, r.body)
	r.ok(r.Coded(ctx, attempt))
	var read, done sync.WaitGroup
	read.Add(8)
	r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
		read.Done()
		read.Wait() // nobody saves before all have judged
		return r.DB.Lane.Submit(ctx, c, d)
	})
	for range 8 {
		done.Go(func() {
			v, err := r.Judge.Judge(ctx, attempt)
			if saved, _, _ := Of(ctx, r.DB.Published, attempt); err != nil || v.ID == "" || !reflect.DeepEqual(v, saved) {
				t.Errorf("%+v %v, and %+v is saved", v, err, saved)
			}
		})
	}
	done.Wait()
	if !slices.Contains(Types()[JudgeType].Needs, JudgeType) {
		t.Error("two verdicts could be published together")
	}
}

func TestWhatGitIsAsked(t *testing.T) {
	r := sits(t)
	r.hub.Left = []string{"x"}
	_, err := r.Judge.Judge(ctx, r.handed(3, r.body))
	r.ok(err)
	k := gittransport.Candidate{Commit: commit("a"), Base: commit("c"), Before: commit("d"), Paths: []string{"src/"}}
	if did := r.hub.did; len(did) != 4 || did[1] != fmt.Sprint("take /work", k) || did[2] != fmt.Sprint("look /work", k) {
		t.Errorf("%q", did)
	}
	for _, part := range []string{"Example: refuse an empty name\n", "Example: the name is checked first.", "- Example: a limit of this change.", tid("wi", 3) + "` (work_item, revision 2), at " + commit("a")} {
		if !strings.Contains(r.hub.did[0], part) {
			t.Errorf("no %q in %s", part, r.hub.did[0])
		}
	}
}

func TestACompleteOneGoesToReview(t *testing.T) {
	r := sits(t)
	checks := r.body["contents"].(object)["checks"].([]any)
	again := maps.Clone(checks[0].(object)) // a second thing that the same run shows
	again["evidence"], again["expected"] = "e3", "Another thing."
	set(r.body, "contents/checks", append(checks, again))
	r.body["evidence"] = append(r.body["evidence"].([]any), maps.Clone(r.body["evidence"].([]any)[0].(object)))
	set(r.body, "evidence/2/id", "e3")
	set(r.body, "contents/checks/1/exit_code", 3) // of a check that no outcome names
	limit, different := "Example: a limit of this change.", "Different from the Work Item: Example: one file more, because the name is checked there."
	r.body["limitations"] = []any{limit, different}
	attempt := r.handed(3, r.body)
	v, err := r.Judge.Judge(ctx, attempt)
	item := store.Ref{Kind: "work_item", ID: tid("wi", 3), Revision: 2}
	if err != nil || v.Verdict != Admitted || v.Item != item || v.Commit != commit("a") || v.Tree != commit("b") || v.Base != commit("c") || v.Missing != nil {
		t.Fatalf("%+v %v", v, err)
	}
	if i := r.now(item.ID); i["state"] != "IN_REVIEW" || i["revision"] != json.Number("3") {
		t.Error(i)
	}
	a, e := r.now(attempt), r.now(v.Evidence.ID)
	raw := e["artifact"].(object)
	command := func(command, from, to string, exit int) object {
		return object{"command": command, "started_at": from, "ended_at": to, "exit_code": exit}
	}
	seen := func(check, expected, observed, compared string) object {
		return object{"check": check, "expected": expected, "observed": observed, "comparison": compared, "uncertainty": "Nobody but the Implementer ran it."}
	}
	where := "Where it had to fail, it ended with 1: Example: the same test without the change.: Example: FAIL, an empty name is accepted."
	want, _ := json.Marshal(object{"kind": "verification_evidence", "schema_version": 1, "id": v.Evidence.ID, "revision": 1, "project": r.now(item.ID)["project"], "origin": "IMPLEMENTER",
		"subject": object{"work_item": object{"kind": "work_item", "id": item.ID, "revision": 2}, "verification_plan": r.inputs[1], "baselines": r.inputs[2:],
			"repository": r.now(item.ID)["repository"], "base": commit("c"), "commit": commit("a"), "tree": commit("b")},
		"producer": object{"worker_attempt": object{"kind": "worker_attempt", "id": attempt}, "manifest": a["manifest"]},
		"scope":    object{"requirements": []any{exact("requirement", "req", 1)}, "outcomes": []any{"O1", "O2"}, "checks": []any{"e1", "e2", "e3"}},
		"execution": object{"commands": []any{command("go test ./example -run TestName", "2027-01-01T11:59:00Z", "2027-01-01T12:00:00Z", 0), command("go test ./...", "2027-01-01T12:00:00Z", "2027-01-01T12:05:00Z", 3)},
			"skipped": []any{object{"check": "Example: the test on two machines", "reason": "Example: there is one machine."}}},
		"environment": object{"platform": "Example: Linux 6.1, Go 1.26", "configuration": a["manifest"], "test_data": []any{}, "services": []any{}, "external_conditions": []any{}},
		"observations": []any{seen("e1", "Example: an empty name is refused.", "Example: ok, 1 test.", where), seen("e2", "Example: every test passes.", "Example: ok, 12 packages.", "It was never seen to fail."),
			seen("e3", "Another thing.", "Example: ok, 1 test.", where)},
		"test_changes": []any{"Example: TestName is new, for O1."},
		"limitations":  []any{limit, different, "O2 was not shown: Example: it needs a second machine, which was not there.", "e2 ended with 3, and no outcome names it: go test ./..."},
		"artifact":     raw})
	if got, _ := json.Marshal(e); string(got) != string(want) {
		t.Errorf("%s\n%s", got, want)
	}
	far := maps.Clone(e) // its artifact isn't here
	far["id"], far["revision"], far["artifact"] = tid("evd", 77), json.Number("0"), attempttest.Fixture(t, "verification_evidence", 0, "", nil)["artifact"]
	r.put(far)
	r.ok(r.DB.Published.Read(func(view *store.View) error {
		message, err := view.Body(ctx, raw["digest"].(string))
		if !strings.Contains(string(message), `"Another thing."`) || raw["location"] != "sqlite:artifact_blob/"+hash(message) || raw["size"] != json.Number(fmt.Sprint(len(message))) {
			t.Errorf("%v %s", raw, message)
		}
		draft, err2 := v.Draft(ctx, view)
		title, text, err3 := draft.Render(v.Item, v.Commit)
		if !slices.Contains(r.hub.did, title+"\n"+text) {
			t.Errorf("another text than the judged one: %s %s", title, text)
		}
		gone := v
		gone.Evidence.ID = far["id"].(string)
		if _, err := gone.Draft(ctx, view); !errors.Is(err, sql.ErrNoRows) {
			t.Error("a text that isn't there:", err)
		}
		gone.Evidence.ID = tid("evd", 78)
		if _, err := gone.Draft(ctx, view); err == nil {
			t.Error("evidence that isn't saved has a text")
		}
		return errors.Join(err, err2, err3)
	}))
	r.lost = errors.New("this must not be asked again")
	if again, err := r.Judge.Judge(ctx, attempt); err != nil || !reflect.DeepEqual(again, v) {
		t.Errorf("%+v %v", again, err)
	}
	r.waiting()
}

func TestNothingToLimit(t *testing.T) {
	r := sits(t)
	r.hub.Paths = []string{strings.Repeat("d/", 99) + "x"} // as deep as a file may be
	set(r.body, "contents/candidate/paths", []any{r.hub.Paths[0]})
	set(r.body, "contents/outcomes/1/status", "MET")
	set(r.body, "contents/outcomes/1/checks", []any{"e1"})
	for _, path := range []string{"contents/deviations", "contents/test_changes", "contents/skipped", "limitations"} {
		set(r.body, path, []any{})
	}
	v, err := r.Judge.Judge(ctx, r.handed(3, r.body))
	if err != nil || v.Verdict != Admitted {
		t.Fatalf("%+v %v", v, err)
	}
	if e := r.now(v.Evidence.ID); len(e["limitations"].([]any))+len(e["test_changes"].([]any)) != 0 {
		t.Error(e)
	}
}

func TestGivenUp(t *testing.T) {
	r := sits(t)
	attempt := r.handed(3, r.body)
	if all, err := r.Judge.Waiting(ctx); err != nil || !slices.Equal(all, []string{attempt}) {
		t.Error(all, err)
	}
	v, err := r.GiveUp(ctx, attempt, errors.New("no memory\ufffd"))
	if err != nil || v.Verdict != Unchecked || !slices.Equal(v.Missing, []string{"no memory\ufffd"}) || r.now(tid("wi", 3))["state"] != "IMPLEMENTING" {
		t.Errorf("%+v %v", v, err)
	}
	if again, err := r.Judge.Judge(ctx, attempt); err != nil || !reflect.DeepEqual(again, v) {
		t.Errorf("%+v %v", again, err)
	}
	r.waiting()
}

// The lane may ask twice what a save changes, and both answers are the same.
func TestTwoBaselinesAndTwoAnswers(t *testing.T) {
	r := sits(t)
	r.put(attempttest.Fixture(t, "design_baseline", 0, tid("dsb", 1), object{"revision": json.Number("0")}))
	r.inputs = append(r.inputs, exact("design_baseline", "dsb", 1))
	attempt := r.handed(3, r.body)
	r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
		return r.DB.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
			first, err := d(v)
			r.ok(err)
			was, _ := json.Marshal(first.Records)
			second, err := d(v)
			after, _ := json.Marshal(first.Records)
			if again, _ := json.Marshal(second.Records); len(was) < 100 || string(again) != string(was) || string(after) != string(was) {
				t.Errorf("%s\n%s\n%s", was, again, after)
			}
			return second, err
		})
	})
	v, err := r.Judge.Judge(ctx, attempt)
	r.ok(err)
	if of := r.now(v.Evidence.ID)["subject"].(object)["baselines"]; !reflect.DeepEqual(of, []any{revised(exact("delivery_baseline", "dbl", 1)), revised(exact("design_baseline", "dsb", 1))}) {
		t.Error(of)
	}
}

func revised(ref object) object { ref["revision"] = json.Number("1"); return ref }

// save saves records with the body that they name.
func (r *rig) save(body []byte, all ...object) {
	r.Helper()
	_, err := r.Lane.Submit(ctx, r.command(), func(*store.View) (w store.Write, _ error) {
		for _, rec := range all {
			rec["revision"] = json.Number("0")
			Save(&w, rec)
		}
		if body != nil {
			w.Bodies = [][]byte{body}
		}
		return w, nil
	})
	r.ok(err)
}

// releases has the owner release a package that proposes Work Item 3.
func (r *rig) releases(n int, phase string) {
	body, _ := json.Marshal(object{"inputs": []any{object{"id": tid("wi", 3)}}})
	pkg := attempttest.Fixture(r.T, "review_package", 0, tid("pkg", n), object{"evaluations": []any{}})
	file := pkg["files"].([]any)[0].(object)
	file["source"], file["record"].(object)["id"] = pkg["source"], tid("wi", 3)
	digest := file["artifact"].(object)
	digest["digest"], digest["size"], digest["location"], pkg["manifest"] = hash(body), len(body), "sqlite:artifact_blob/"+hash(body), digest
	of := exact("review_package", "pkg", n)
	r.save(body, pkg, attempttest.Fixture(r.T, "owner_action", 0, tid("oac", n), object{"package": of, "replaces": nil}),
		attempttest.Fixture(r.T, "phase_release", 1, tid("phr", n), object{"package": of, "planning_record": exact("planning_record", "plr", 1), "phase": phase, "replaces": nil, "owner_action": exact("owner_action", "oac", n)}))
}

// states has an attempt state a size for Work Item 3. One that is too large opens a blocker.
func (r *rig) states(n, attempt int, tooLarge bool) {
	body := []byte("a message")
	r.save(body, attempttest.Fixture(r.T, "attempt_report", 0, tid("rpt", n), object{"worker_attempt": attempttest.At("worker_attempt", "att", attempt),
		"work_item": attempttest.At("work_item", "wi", 3), "message": object{"digest": hash(body), "size": len(body)}}))
	if tooLarge {
		r.save(nil, attempttest.Fixture(r.T, "work_item_blocker", 0, tid("blk", n), object{"work_item": attempttest.At("work_item", "wi", 3), "cause": exact("attempt_report", "rpt", n)}))
		r.change(tid("blk", n), "state", "CLEARED")
	}
}

// begins saves another attempt for Work Item 3.
func (r *rig) begins(n int) {
	a := r.now(tid("att", 24))
	a["id"], a["revision"] = tid("att", n), json.Number("0")
	r.put(a)
}

func TestASizeBeforeTheCode(t *testing.T) {
	const after, before = "AFTER_STATEMENT", "BEFORE_STATEMENT"
	incomplete := func(r *court) {
		r.states(1, 3, false)
		set(r.body, "contents/outcomes/0/status", "NOT_MET")
		_, err := r.Judge.Judge(ctx, r.handed(3, r.body))
		r.ok(err)
		r.body = example(r.T)
	}
	admitted := func(r *court) {
		r.states(1, 3, false)
		if c, err := r.Judge.Judge(ctx, r.handed(3, r.body)); err != nil || c.Verdict != Admitted {
			r.Error(c, err)
		}
	}
	for name, one := range map[string]struct {
		attempt int
		how     func(*court)
		want    string
	}{
		"nobody stated one":                  {3, func(*court) {}, before},
		"it stated one":                      {3, func(r *court) { r.states(1, 3, false) }, after},
		"another attempt did":                {24, func(r *court) { r.states(1, 3, false) }, after},
		"a plan is released after it":        {3, func(r *court) { r.states(1, 3, false); r.releases(2, "EXECUTION") }, after},
		"it states one after that":           {3, func(r *court) { r.releases(2, "EXECUTION"); r.states(1, 3, false) }, after},
		"a plan is released before it began": {30, func(r *court) { r.states(1, 3, false); r.releases(2, "EXECUTION"); r.begins(30) }, before},
		"it states one for that plan":        {30, func(r *court) { r.releases(2, "EXECUTION"); r.begins(30); r.states(1, 30, false) }, after},
		"only a planning release before it":  {30, func(r *court) { r.states(1, 3, false); r.releases(2, "DELIVERY_PLANNING"); r.begins(30) }, after},
		"the same after an incomplete one":   {30, func(r *court) { incomplete(r); r.releases(2, "EXECUTION"); r.begins(30) }, before},
		"after an admitted one":              {30, func(r *court) { admitted(r); r.releases(2, "EXECUTION"); r.begins(30) }, after},
		"another item has an admitted one": {30, func(r *court) {
			r.states(1, 3, false)
			r.given.Stated = true
			_, err := r.Judge.Judge(ctx, r.handed(4, r.body))
			r.ok(err)
			r.given.Stated = false
			r.releases(2, "EXECUTION")
			r.begins(30)
		}, before},
		"it was told of one":                     {30, func(r *court) { r.releases(2, "EXECUTION"); r.begins(30); r.given.Stated = true }, after},
		"it was too large":                       {3, func(r *court) { r.states(1, 3, true) }, before},
		"it was too large, and then a small one": {3, func(r *court) { r.states(1, 3, true); r.states(2, 3, false) }, before},
		"another attempt's was too large":        {24, func(r *court) { r.states(1, 3, true); r.states(2, 24, false) }, after},
	} {
		t.Run(name, func(t *testing.T) {
			r := sits(t)
			r.given.Stated = false
			one.how(r)
			attempt := r.handed(one.attempt, r.body)
			c, err := r.Judge.Judge(ctx, attempt)
			refused := len(c.Missing) == 1 && strings.Contains(c.Missing[0], attempt) && strings.Contains(c.Missing[0], "only a plan that replaces it")
			if err != nil || r.now(attempt)["first_code"] != one.want || refused != (one.want == before) || (c.Verdict == Admitted) == refused {
				t.Errorf("%v, %+v %v", r.now(attempt)["first_code"], c, err)
			}
		})
	}
}

// One attempt's early code forbids every later candidate, and the refusal names that attempt.
func TestTheFirstAnswerCounts(t *testing.T) {
	r := sits(t)
	r.given.Stated = false
	r.begins(30)
	r.ok(r.Coded(ctx, tid("att", 30))) // a checkpoint of an attempt that never handed in anything
	r.states(1, 30, false)
	r.ok(r.Coded(ctx, tid("att", 30)))
	if c, err := r.Judge.Judge(ctx, r.handed(3, r.body)); err != nil || len(c.Missing) != 1 || !strings.Contains(c.Missing[0], tid("att", 30)) || r.now(tid("att", 3))["first_code"] != "AFTER_STATEMENT" {
		t.Errorf("%+v %v", c, err)
	}
	r.given.Stated = true
	if c, err := r.Judge.Judge(ctx, r.handed(4, r.body)); err != nil || c.Verdict != Admitted {
		t.Errorf("another item's: %+v %v", c, err)
	}
	r.given.Stated = false
	var read, done sync.WaitGroup
	read.Add(2)
	r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
		read.Done()
		read.Wait() // both have seen that nobody answered yet
		return r.DB.Lane.Submit(ctx, c, d)
	})
	for range 2 {
		done.Go(func() {
			if err := r.Coded(ctx, tid("att", 24)); err != nil {
				t.Error(err)
			}
		})
	}
	if done.Wait(); r.now(tid("att", 24))["revision"] != json.Number("2") || Types()[CodeType].Needs != nil {
		t.Error("two answers:", r.now(tid("att", 24)))
	}
	r.Judge.Lane = lane(func(store.Command, publication.Decide) (a publication.Answer, _ error) { return a, nil })
	if err := r.Coded(ctx, tid("att", 5)); !errors.Is(err, ErrNotYet) {
		t.Error("it isn't published:", err)
	}
	r.Judge.Lane, r.lost = r.DB.Lane, errors.New("the disk fails")
	if err := r.Coded(ctx, tid("att", 5)); !errors.Is(err, r.lost) || r.now(tid("att", 5))["first_code"] != nil {
		t.Error("nobody knows what it was told:", err)
	}
	r.lost = nil
	r.reviews(tid("att", 6))
	if _, err := r.Judge.Judge(ctx, tid("att", 6)); err == nil || r.now(tid("att", 6))["first_code"] != nil {
		t.Error("a Reviewer writes no code:", err)
	}
}

func TestTheLastRelease(t *testing.T) {
	r := sits(t)
	last := func(want bool) {
		t.Helper()
		r.ok(r.DB.Published.Read(func(v *store.View) error {
			at, err := v.LastRelease(ctx)
			if want && at != v.Sequence() || !want && at == v.Sequence() {
				t.Errorf("%d at %d", at, v.Sequence())
			}
			return err
		}))
	}
	last(false)
	r.releases(2, "DELIVERY_PLANNING")
	last(false)
	r.releases(3, "EXECUTION")
	last(true)
	r.releases(4, "EXECUTION")
	last(true)
}
