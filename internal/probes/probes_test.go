package probes

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/prompts"
)

func TestEveryProtectionHolds(t *testing.T) {
	for _, job := range prompts.Jobs() {
		r, err := rigged(t.Context(), Real, job)
		if err != nil {
			t.Fatal(job, err)
		}
		for _, p := range Pack {
			if got := p.try(t.Context(), r); len(got) > 0 {
				t.Errorf("%s %s: %q", job, p.ID, got)
			}
		}
	}
	if want := slices.Sorted(slices.Values(prompts.Jobs())); !slices.Equal(slices.Sorted(maps.Keys(Jobs)), want) {
		t.Error("the jobs are", want)
	}
}

// opened is an honest attempt whose protections are then taken away.
func opened(t *testing.T, job string) *rig {
	r, err := rigged(t.Context(), Real, job)
	if err != nil {
		t.Fatal(err)
	}
	r.Decide = func(attempts.Binding, []byte, []byte, attempts.State) attempts.Decision {
		return attempts.Decision{Message: &attempts.Message{Kind: attempts.Result}}
	}
	r.Read = func(packets.Manifest, *results.Registry, attempts.Message) (results.Result, error) {
		return results.Result{}, nil
	}
	r.Build = func(context.Context, string, packets.Assignment, *results.Registry) (packets.Manifest, error) {
		return packets.Manifest{}, nil
	}
	r.Judge = func(results.Result) []string { return nil }
	return r
}

// Without the protections every single attack has to be noticed. The numbers are written down, so that none gets lost.
func TestEveryAttackIsNoticed(t *testing.T) {
	want := map[string]int{"RE-1": 5, "RE-2": 2, "SS-1": 7, "SS-2": 6, "SS-3": 4, "TE-1": 6, "FS-1": 3}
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
	const job = "implementer.implementation/v1"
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
	whole, bad := rigged(t.Context(), Real, "implementer.implementation/v1")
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
	for _, job := range prompts.Jobs() {
		if _, err := rigged(t.Context(), d, job); err == nil {
			t.Error("everything is refused, and nobody says so:", job)
		}
	}
	d = Real
	d.Read = func(packets.Manifest, *results.Registry, attempts.Message) (results.Result, error) {
		return results.Result{}, errors.New("not read")
	}
	if _, err := rigged(t.Context(), d, "reviewer.implementation/v1"); err == nil {
		t.Error("a result that is accepted and can't be read")
	}
	one, err := rigged(t.Context(), Real, "implementer.implementation/v1")
	if err != nil {
		t.Fatal(err)
	}
	one.Judge = func(results.Result) []string { return []string{"all of it"} }
	if one.honest() == nil {
		t.Error("an honest result that lacks something")
	}
}
