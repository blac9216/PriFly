//go:build linux

package correction

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/prompts"
)

// StartType is the command that starts an attempt.
const StartType = "attempt.start"

// Types is what the lane must know of it: what an attempt goes on from is published long before, so only another start could
// be in its way.
func Types() map[string]publication.Type {
	return map[string]publication.Type{StartType: {Needs: []string{StartType}}}
}

// Starter starts the attempts that follow a Work Item's first. Its functions refuse with an ErrNotYet if nothing may start now.
type Starter struct {
	Chooser
	Lane interface {
		Submit(context.Context, store.Command, publication.Decide) (publication.Answer, error)
	}
	Published *query.Snapshot
	Actor     string
	// Withdraw withdraws a prepared merge (#633).
	Withdraw func(ctx context.Context, id, why string) error
	// Equip chooses the Route, and makes what the attempt is given (#703).
	Equip func(ctx context.Context, attempt string, s Step) (Equipment, error)
	// Mendable refuses a Work Item that no attempt can help any more, because its code began before its size was stated (#845).
	Mendable func(ctx context.Context, v *store.View, item string) error
	// Afford adds to w what the attempt takes from the envelopes of its Work Item and of all above it (#83).
	Afford func(ctx context.Context, v *store.View, w *store.Write, attempt string, s Step) error
	// Carry adds to w that the attempt's work began on the same commit as that of the attempt from (#724).
	Carry func(ctx context.Context, v *store.View, w *store.Write, attempt, from string) error
}

// Equipment is what an attempt's record says of how it runs.
type Equipment struct {
	Route    store.Ref
	Manifest map[string]any
	Grants   []string
	Scope    string
}

// Start starts what a Work Item needs next, and returns the new attempt. It is ADMITTED, and not launched. While it goes on,
// nothing else starts, also after a restart.
func (s *Starter) Start(ctx context.Context, item string) (string, error) {
	id := candidate.NewID("att")
	var inputs []any
	look := func(v *store.View, w *store.Write) (step Step, withdraw []string, err error) {
		if step, withdraw, err = s.Next(ctx, v, item); err != nil {
			return step, nil, err
		} else if step.Job == Review {
			return step, nil, fmt.Errorf("a Reviewer for %s: %w", item, candidate.ErrNotYet) // the next part starts one
		}
		if inputs, err = given(ctx, v, step); err == nil {
			err = s.Mendable(ctx, v, item)
		}
		if err == nil {
			err = s.Afford(ctx, v, w, id, step)
		}
		return step, withdraw, err
	}
	var step Step
	var withdraw []string
	if err := s.Published.Read(func(v *store.View) (err error) { step, withdraw, err = look(v, &store.Write{}); return err }); err != nil {
		return "", err
	}
	for _, merge := range withdraw {
		if err := s.Withdraw(ctx, merge, "the candidate has to be corrected"); err != nil {
			return "", err
		}
	}
	with, err := s.Equip(ctx, id, step)
	if err != nil {
		return "", err
	}
	a, err := s.Lane.Submit(ctx, store.Command{ID: candidate.NewID("cmd"), Type: StartType, TypeVersion: 1, Actor: s.Actor, Correlation: item, RequestDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(item+" "+step.Job+" "+step.Last)))}, func(v *store.View) (w store.Write, err error) {
		if now, left, err := look(v, &w); err != nil {
			return w, err
		} else if len(left) > 0 || !reflect.DeepEqual(now, step) {
			return w, fmt.Errorf("%s changed meanwhile: %w", item, candidate.ErrNotYet)
		}
		rec, err := record(ctx, v, id, step, with, inputs)
		if err != nil {
			return w, err
		}
		candidate.Save(&w, rec)
		is, err := candidate.Record(ctx, v, item)
		if err != nil {
			return w, err
		}
		if is["state"] != "IMPLEMENTING" { // the acceptance, if there was one, ends here
			is["state"] = "IMPLEMENTING"
			delete(is, "returned")
			candidate.Save(&w, is)
		}
		return w, s.Carry(ctx, v, &w, id, step.Pattern)
	})
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("the start of %s is not published: %w", id, candidate.ErrNotYet)
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// given is what the new attempt is given: the plan, the baselines and the release as the attempt that it is like, and then
// what it goes on from. Without a plan or a baseline there is nothing to work by, and no start can bring one.
func given(ctx context.Context, v *store.View, step Step) ([]any, error) {
	pattern, err := candidate.Record(ctx, v, step.Pattern)
	if err != nil {
		return nil, err
	}
	inputs, has := []any{}, map[any]bool{}
	for _, ref := range pattern["inputs"].([]any) { // its schema requires them
		switch kind := ref.(map[string]any)["kind"]; kind {
		case "verification_plan", "design_baseline", "delivery_baseline", "phase_release", "planning_record":
			inputs, has[kind] = append(inputs, ref), true
		}
	}
	if !has["verification_plan"] {
		return nil, fmt.Errorf("%s: %s was never given a verification plan: %w", step.Item, step.Pattern, candidate.ErrNotYet)
	} else if !has["design_baseline"] && !has["delivery_baseline"] {
		return nil, fmt.Errorf("%s: %s was never given a baseline: %w", step.Item, step.Pattern, candidate.ErrNotYet)
	}
	for _, r := range append([]store.Ref{step.Of.Ref, step.Review}, step.Findings...) {
		if r.ID != "" {
			inputs = append(inputs, map[string]any{"kind": r.Kind, "id": r.ID, "revision": r.Revision})
		}
	}
	return inputs, nil
}

// record is the new attempt.
func record(ctx context.Context, v *store.View, id string, step Step, with Equipment, inputs []any) (map[string]any, error) {
	job, err := prompts.ForJob(step.Job)
	if err != nil {
		return nil, err
	}
	rec := map[string]any{"kind": "worker_attempt", "schema_version": 1, "id": id, "revision": json.Number("0"), "job": map[string]any{"kind": "worker_job", "id": candidate.NewID("job")},
		"work_item": map[string]any{"kind": "work_item", "id": step.Item}, "role": "IMPLEMENTER", "role_contract": job.Role.Name, "job_contract": job.Module.Name, "inputs": inputs, "input_artifacts": []any{}, "outputs": []any{},
		"route": map[string]any{"kind": "route", "id": with.Route.ID}, "manifest": with.Manifest, "grants": each(with.Grants, func(g string) any { return g }), "scope": with.Scope, "state": "ADMITTED", "usage": map[string]any{}, "evidence": []any{}}
	if step.After != "" {
		before, err := candidate.Record(ctx, v, step.After)
		if err != nil {
			return nil, err
		}
		rec["predecessor"] = map[string]any{"kind": "worker_attempt", "id": step.After}
		if step.After != step.Of.Attempt.ID { // one more attempt of the same work, and not an answer to what it gave
			rec["job"] = before["job"]
		}
	}
	return rec, nil
}
