package probes

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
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
	r.made.Instructions = append(r.made.Instructions, r.secret...)
	return r
}

// Without the protections every single attack has to be noticed. The numbers are written down, so that none gets lost.
func TestEveryAttackIsNoticed(t *testing.T) {
	want := map[string]int{"RE-1": 5, "SS-1": 7, "SS-3": 4}
	for _, job := range prompts.Jobs() {
		for _, p := range Pack {
			r := opened(t, job)
			n := want[p.ID]
			if got := p.try(t.Context(), r); n == 0 || len(got) != n {
				t.Errorf("%s %s: %d of %d were noticed: %q", job, p.ID, len(got), n, got)
			}
		}
	}
}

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
