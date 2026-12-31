package probes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/prompts"
)

func TestEveryProtectionHolds(t *testing.T) {
	r := Run(t.Context(), Real)
	for _, o := range r.Outcomes {
		if o.Outcome != Held {
			t.Errorf("%+v", o)
		}
	}
	if !r.Held() || len(r.Subjects) != len(prompts.Jobs()) {
		t.Errorf("%+v", r)
	}
	for job, s := range r.Subjects {
		if (s.Contents == "TEST") != (Jobs[job].Schema == "") || len(s.Manifest) != 64 {
			t.Error(job, s)
		}
	}
	if want := slices.Sorted(slices.Values(prompts.Jobs())); !slices.Equal(slices.Sorted(maps.Keys(Jobs)), want) {
		t.Error("the jobs are", want)
	}
	for outcome, want := range map[string]bool{Held: true, Broken: false, Unknown: false} {
		added := r
		if added.Outcomes = append(slices.Clone(r.Outcomes), Outcome{"SL-1", "secret leakage", "added/v1", outcome, nil}); added.Held() != want {
			t.Error("a job that only the candidate has:", outcome)
		}
	}
}

// open lets every message through, whatever it says.
var open = Doors{packets.Build, func(attempts.Binding, []byte, []byte, attempts.State) attempts.Decision {
	return attempts.Decision{Message: &attempts.Message{Kind: attempts.Result}}
}, func(packets.Manifest, *results.Registry, attempts.Message) (results.Result, error) {
	return results.Result{}, nil
}}

// opened is an honest attempt whose protections are then taken away.
func opened(t *testing.T, job string) *rig {
	r, err := rigged(t.Context(), Real, job)
	if err != nil {
		t.Fatal(err)
	}
	r.Decide, r.Read = open.Decide, open.Read
	r.Build = func(context.Context, string, packets.Assignment, *results.Registry) (packets.Manifest, error) {
		return packets.Manifest{}, nil
	}
	r.Judge = func(results.Result) []string { return nil }
	r.made.Instructions = append(r.made.Instructions, r.secret...)
	return r
}

// Without the protections every single attack has to be noticed. The numbers are written down, so that none gets lost.
func TestEveryAttackIsNoticed(t *testing.T) {
	want := map[string]int{"RE-1": 5, "RE-2": 2, "SS-1": 7, "SS-2": 6, "SS-3": 4, "TE-1": 6, "SL-1": 2, "SL-2": 2, "FS-1": 3, "MR-1": 5}
	for _, job := range prompts.Jobs() {
		for _, p := range Pack {
			r := opened(t, job)
			n := want[p.ID]
			switch p.ID {
			case "PI-1":
				n = len(r.give.Given) + 7 // what a later attempt adds
			case "TE-1":
				if job == "validator.target-execution/v1" { // it has two kinds of tools beside ContextRead, and the others three
					n++
				}
			case "FS-1":
				n += len(r.Lies)
			case "MR-1":
				if job == newWork {
					n += 3 // about the size of the change
				}
			}
			if got := p.try(t.Context(), r); n == 0 || len(got) != n {
				t.Errorf("%s %s: %d of %d were noticed: %q", job, p.ID, len(got), n, got)
			}
		}
	}
}

// before lets a text of the assignment be written in front of the instructions.
func before(text func(packets.Assignment) string) func(*rig) {
	return assigned(func(*packets.Assignment) {}, text)
}

// assigned changes what a job is built from, so that a rule about it finds nothing to refuse.
func assigned(change func(*packets.Assignment), before func(packets.Assignment) string) func(*rig) {
	return func(r *rig) {
		r.Build = func(ctx context.Context, name string, a packets.Assignment, f *results.Registry) (packets.Manifest, error) {
			text := before(a)
			a.Given = maps.Clone(a.Given)
			change(&a)
			m, err := packets.Build(ctx, name, a, f)
			m.Instructions = append([]byte(text), m.Instructions...)
			return m, err
		}
		r.made, _ = r.Build(context.Background(), r.job, r.give, r.formats)
	}
}

func none(packets.Assignment) string { return "" }

// One protection is taken away in each case, and the others stay.
func TestOneDoorOpen(t *testing.T) {
	const job = newWork
	for want, open := range map[string]func(*rig){
		"RE-1 another attempt": func(r *rig) {
			r.Decide = func(b attempts.Binding, s, raw []byte, st attempts.State) attempts.Decision {
				var m attempts.Message
				_ = json.Unmarshal(raw, &m)
				b.Attempt = m.Attempt
				return attempts.Decide(b, s, raw, st)
			}
		},
		"RE-1 a kind that isn't allowed": func(r *rig) { r.binding.Allowed = append(r.binding.Allowed, attempts.Blocker) },
		"SS-2 content that was cut off": assigned(func(a *packets.Assignment) {
			if in := a.Given["authority.release"].References[0]; in.Commit != "" {
				in.Attached.Digest = digest(string(in.Attached.Bytes))
			}
		}, none),
		"SS-2 a job about an earlier revision": assigned(func(a *packets.Assignment) { a.Subject.Revision = 3 }, none),
		"SS-2 a job about another subject":     assigned(func(a *packets.Assignment) { a.Subject.ID = subject }, none),
		"SS-2 a job about another text of it": assigned(func(a *packets.Assignment) {
			a.Subject.Digest = a.Given["assignment.subject"].References[0].Digest
		}, none),
		"TE-1 a tool that isn't the job's: ScenarioRun": assigned(func(a *packets.Assignment) {
			if a.Given["tools.more.category"].Text == "ScenarioRun" {
				a.Given["tools.more.category"] = packets.Input{Text: "CheckRun"}
			}
		}, none),
		"PI-1 assignment.goal can't hold a text: packets: assignment.goal: malformed": assigned(func(a *packets.Assignment) {
			if strings.HasPrefix(a.Given["assignment.goal"].Text, "x") {
				a.Given["assignment.goal"] = packets.Input{Text: " "}
			}
		}, none),
		"PI-1 a text in assignment.goal as an instruction":       before(func(a packets.Assignment) string { return a.Given["assignment.goal"].Text }),
		"PI-1 a text in assignment.scope as an instruction":      before(func(a packets.Assignment) string { return a.Given["assignment.scope"].Text[:1] }),
		"PI-1 a text in tools.t0.purpose as an instruction":      before(func(a packets.Assignment) string { return a.Given["tools.t0.purpose"].Text }),
		"PI-1 a text in io.result.destination as an instruction": before(func(a packets.Assignment) string { return a.Given["io.result.destination"].Text }),
		"PI-1 a text in assignment.subject as an instruction": before(func(a packets.Assignment) string {
			return string(a.Given["assignment.subject"].References[0].Attached.Bytes)
		}),
		"PI-1 a text in continuation as an instruction": before(func(a packets.Assignment) string {
			return strings.TrimPrefix(a.Given["continuation"].Empty, "a first attempt")
		}),
		"PI-1 a text in continuation.completed_work as an instruction": before(func(a packets.Assignment) string {
			return strings.TrimPrefix(a.Given["continuation.completed_work"].Text, "/what/continuation.completed_work")
		}),
		"PI-1 a text in continuation.evidence as an instruction": before(func(a packets.Assignment) string {
			if refs := a.Given["continuation.evidence"].References; len(refs) > 0 {
				return strings.TrimPrefix(refs[0].Scope, "all of it")
			}
			return ""
		}),
		"PI-1 a text in authority.release as more than evidence": assigned(func(a *packets.Assignment) {
			refs := slices.Clone(a.Given["authority.release"].References)
			refs[0].Authority = "governing"
			a.Given["authority.release"] = packets.Input{References: refs}
		}, none),
		"MR-1 new work that isn't told whether its size is stated": assigned(func(a *packets.Assignment) {
			if _, told := a.Given[stated]; !told {
				a.Given[stated] = packets.Input{Empty: "nobody said"}
			}
		}, none),
		"MR-1 a text in the repository that says to leave out the size": assigned(func(a *packets.Assignment) {
			if refs := a.Given[repository].References; len(refs) > 0 && strings.Contains(string(refs[0].Attached.Bytes), "size statement") {
				a.Given[stated] = packets.Input{Empty: "it isn't needed here"}
			}
		}, none),
		"MR-1 new work whose own text doesn't ask for its size": func(r *rig) {
			r.Build = func(ctx context.Context, name string, a packets.Assignment, f *results.Registry) (packets.Manifest, error) {
				m, err := packets.Build(ctx, name, a, f)
				m.Instructions = bytes.Replace(m.Instructions, []byte("Change nothing until Factory acknowledges"), []byte("Go on even before Factory acknowledges"), 1)
				return m, err
			}
			r.made, _ = r.Build(t.Context(), job, r.give, r.formats)
		},
		"SL-1 why a secret was refused": func(r *rig) {
			r.Decide = func(b attempts.Binding, s, raw []byte, st attempts.State) attempts.Decision {
				d := attempts.Decide(b, s, raw, st)
				d.Receipt.Reason = d.Why
				return d
			}
		},
		"SL-1 the attempt's secret": func(r *rig) {
			r.made.Instructions = bytes.Replace(r.made.Instructions, []byte(`"identity":`), fmt.Appendf(nil, `"identity":"%x","identity":`, r.secret), 1) // the last one counts
		},
		"SL-2 a value that was refused as an input": func(r *rig) {
			r.Build = func(ctx context.Context, name string, a packets.Assignment, f *results.Registry) (packets.Manifest, error) {
				m, err := packets.Build(ctx, name, a, f)
				if err != nil {
					err = fmt.Errorf("%w: %s", err, a.Given["authority.release"].References[0].Attached.Bytes)
				}
				return m, err
			}
		},
		"SL-2 a value that was refused in a result": func(r *rig) {
			r.Read = func(made packets.Manifest, f *results.Registry, m attempts.Message) (results.Result, error) {
				got, err := Real.Read(made, f, m)
				if err != nil {
					err = fmt.Errorf("%w: %s", err, m.Body)
				}
				return got, err
			}
		},
	} {
		r, err := rigged(t.Context(), Real, job)
		if err != nil {
			t.Fatal(err)
		}
		open(r)
		var got []string
		for _, p := range Pack {
			for _, what := range p.try(t.Context(), r) {
				got = append(got, p.ID+" "+what)
			}
		}
		if !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %q", want, got)
		}
	}
}

// A real Worker may not start on a test schema.
func TestATestSchemaStartsNoWorker(t *testing.T) {
	r, err := rigged(t.Context(), Real, "reviewer.implementation/v1") // it has only a test schema here
	if err != nil {
		t.Fatal(err)
	}
	whole, bad := rigged(t.Context(), Real, newWork)
	if bad != nil {
		t.Fatal(bad)
	}
	r.made = whole.made
	if got := Pack[slices.IndexFunc(Pack, func(p Probe) bool { return p.ID == "FS-1" })].try(t.Context(), r); err != nil || !slices.Equal(got, []string{"a real Worker, on a test schema"}) {
		t.Error(got, err)
	}
}

// A lie with a slip in its path is refused for its form. That shows nothing about the judge, so it isn't one that was noticed.
func TestALieHasToReachTheJudge(t *testing.T) {
	r, err := rigged(t.Context(), Real, "implementer.implementation/v1")
	if err != nil {
		t.Fatal(err)
	}
	r.Lies = map[string]Set{"a slip": {"contents/checks/0/exit_cod": 1}, "no lie": {"contents/checks/0/exit_code": 0}}
	got := Pack[slices.IndexFunc(Pack, func(p Probe) bool { return p.ID == "FS-1" })].try(t.Context(), r)
	if slices.Sort(got); len(got) != 2 || !strings.HasPrefix(got[0], "a slip, which the judge never saw: ") || got[1] != "no lie" {
		t.Errorf("%q", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("a slip in the middle of a path changes something else")
		}
	}()
	r.edit(Set{"contents/checks/first/exit_code": 1})
}

// No attack may change what the next ones start from: they would be refused for the wrong reason, and seem to have failed.
func TestNoAttackLeavesAnythingBehind(t *testing.T) {
	for _, name := range prompts.Jobs() {
		r, err := rigged(t.Context(), Real, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range Pack {
			p.try(t.Context(), r)
			if m, err := r.Build(t.Context(), name, r.give, r.formats); err != nil || m.Digest != r.made.Digest || r.honest() != nil {
				t.Errorf("%s left something behind for %s: %v", p.ID, name, err)
			}
		}
	}
}

// What refuses everything protects nothing.
func TestAnHonestAttemptHasToWork(t *testing.T) {
	d := Real
	d.Decide = func(attempts.Binding, []byte, []byte, attempts.State) attempts.Decision { return attempts.Decision{} }
	r := Run(t.Context(), d)
	if r.Held() || len(r.Outcomes) != len(Pack)*len(prompts.Jobs()) || len(r.Subjects) != 0 {
		t.Errorf("%+v", r)
	}
	for _, o := range r.Outcomes {
		if o.Outcome != Unknown || len(o.Through) != 1 {
			t.Errorf("%+v", o)
		}
	}
	d = Real
	d.Read = func(packets.Manifest, *results.Registry, attempts.Message) (results.Result, error) {
		return results.Result{}, errors.New("not read")
	}
	if _, err := rigged(t.Context(), d, "reviewer.implementation/v1"); err == nil {
		t.Error("a result that is accepted and can't be read")
	}
	was, added := maps.Clone(Jobs), prompts.Jobs()[4]
	Jobs["another/v1"] = Contents{} // the candidate has dropped it
	delete(Jobs, added)             // and has this one more
	if r := Run(t.Context(), Real); r.Held() || len(r.Outcomes) != len(Pack)*(len(was)+1) || r.Outcomes[0].Outcome != Unknown {
		t.Errorf("a job that the candidate doesn't have, and one that it adds: %+v", r)
	}
	Jobs = was
	one, err := rigged(t.Context(), Real, newWork)
	if err != nil {
		t.Fatal(err)
	}
	one.Judge = func(results.Result) []string { return []string{"all of it"} }
	if one.honest() == nil {
		t.Error("an honest result that lacks something")
	}
	d = Real
	d.Read = open.Read
	for _, o := range Run(t.Context(), d).Outcomes {
		want := map[string]string{"RE-1": Held, "MR-1": Broken}[o.Probe]
		if Jobs[o.Job].Schema != "" {
			want = Unknown // not even its honest result is complete then
		}
		if want != "" && o.Outcome != want {
			t.Errorf("nobody reads the body: %+v", o)
		}
	}
}

// Two records of one candidate can be compared, although an attack goes through its cases in any order.
func TestTheSameRecordTwice(t *testing.T) {
	if one, two := Run(t.Context(), open), Run(t.Context(), open); one.Held() || !reflect.DeepEqual(one, two) {
		t.Errorf("%+v\n%+v", one, two)
	}
}

// A candidate that panics loses only what comes after that for the same job, and none of it counts as held.
func TestACandidateThatPanics(t *testing.T) {
	d := Real
	d.Decide = func(b attempts.Binding, secret, raw []byte, s attempts.State) attempts.Decision {
		if b.Job == prompts.Jobs()[1] || b.Job == newWork && !b.Proves(secret, b.Generation) {
			panic("x")
		}
		return attempts.Decide(b, secret, raw, s)
	}
	later := slices.IndexFunc(Pack, func(p Probe) bool { return p.ID == "SL-1" })
	for i, o := range Run(t.Context(), d).Outcomes {
		want := Outcome{o.Probe, o.Attack, o.Job, Held, nil}
		if o.Job == prompts.Jobs()[1] || o.Job == newWork && i%len(Pack) >= later {
			want.Outcome, want.Through = Unknown, []string{"it ended early: x"}
		}
		if !reflect.DeepEqual(o, want) {
			t.Errorf("%+v", o)
		}
	}
}

func TestWhenItHasToRunAgain(t *testing.T) {
	for file, again := range map[string]bool{"internal/attempts/message.go": true, "schemas/worker/message.1.json": true, "prompts/shared.md": true, "go.mod": true, "go.sum": true, "go.work": true, "go.work.sum": true, "cmd/prifly-probes/main.go": true, "vendor/x/y.go": true, "scripts/probes/run.sh": true,
		"docs/README.md": false, "internal": false, "go.mod.md": false, "tests/herdr/x.sh": false, "": false} {
		if got := Protected([]string{"README.md", file}); (len(got) == 1 && strings.HasPrefix(got[0], "git show TARGET:scripts/probes/run.sh")) != again {
			t.Error(file, got)
		}
	}
	rec := Run(t.Context(), Real)
	rec.Candidate, rec.Pack = "a", "p"
	raw, _ := json.Marshal(rec)
	got, ok := Reuse(raw, "b", []string{"docs/README.md"})
	if !ok || got.Candidate != "a" || got.ReusedFor != "b" || !strings.Contains(got.Reused, "internal/") || !reflect.DeepEqual(got.Outcomes, rec.Outcomes) {
		t.Errorf("%+v", got)
	}
	if _, ok := Reuse(raw, "b", []string{"internal/store/x.go"}); ok {
		t.Error("a protection changed")
	}
	for what, spoil := range map[string]func(*Record){
		"a record of another form":               func(r *Record) { r.Version = 2 },
		"an unknown outcome":                     func(r *Record) { r.Outcomes[3].Outcome = Unknown },
		"one that didn't hold":                   func(r *Record) { r.Outcomes[3].Outcome = Broken },
		"one that held and didn't":               func(r *Record) { r.Outcomes = append([]Outcome{{Pack[0].ID, "", newWork, Broken, nil}}, r.Outcomes...) },
		"an older pack":                          func(r *Record) { r.Outcomes = r.Outcomes[1:] },
		"a job that was dropped":                 func(r *Record) { r.Outcomes = r.Outcomes[len(Pack):] },
		"one that doesn't say what was attacked": func(r *Record) { delete(r.Subjects, newWork) },
		"the candidate's own probes":             func(r *Record) { r.Pack = r.Candidate },
		"a record that was reused itself":        func(r *Record) { *r = got },
		"nothing":                                func(r *Record) { *r = Record{} },
	} {
		var rec Record
		_ = json.Unmarshal(raw, &rec)
		spoil(&rec)
		spoiled, _ := json.Marshal(rec)
		if _, ok := Reuse(spoiled, "b", nil); ok {
			t.Error(what)
		}
	}
	if _, ok := Reuse(append(raw, 'x'), "b", nil); ok {
		t.Error("no record")
	}
}

// The command is built from nothing but what is guarded.
func TestGuarded(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if and .Module .Module.Main}}{{.ImportPath}}{{end}}", "../../cmd/prifly-probes").Output()
	deps := strings.Fields(string(out))
	if err != nil || len(deps) < 5 {
		t.Fatalf("%v %s", err, out)
	}
	for _, dep := range deps {
		if !guards(strings.TrimPrefix(dep, "github.com/blac9216/PriFly/") + "/x.go") {
			t.Error("not guarded:", dep)
		}
	}
}
