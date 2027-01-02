//go:build linux

package correction

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/review"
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
		SubmitStored(context.Context, store.Command, map[string]publication.Body, publication.Uploads, publication.Decide) (publication.Answer, error)
	}
	Uploads   publication.Uploads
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
}

// Equipment is what an attempt's record says of how it runs.
type Equipment struct {
	Route    store.Ref
	Manifest map[string]any
	Grants   []string
	Scope    string
	// Artifacts are what the attempt is given that is no record: its instructions, and why it runs on this Route.
	Artifacts []any
	// Bodies are the manifest's bytes and those of Artifacts, by digest. They are stored before the attempt is ADMITTED.
	Bodies map[string]publication.Body
	// Names are saved with the first attempt that has them.
	Names []store.Name
	// Still says, on the state that the start is decided on, that the Route is still the one to choose. ErrBusy if it isn't.
	Still func(ctx context.Context, v *store.View) error
}

// Start starts what a Work Item needs next, and returns the new attempt. It is ADMITTED, and not launched. While it goes on,
// nothing else starts, also after a restart.
func (s *Starter) Start(ctx context.Context, item string) (string, error) {
	id := candidate.NewID("att")
	var inputs []any
	var on string
	look := func(v *store.View, w *store.Write) (step Step, withdraw []string, err error) {
		if step, withdraw, err = s.Next(ctx, v, item); err != nil {
			return step, nil, err
		}
		if inputs, on, err = given(ctx, v, step); err == nil {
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
	a, err := s.Lane.SubmitStored(ctx, store.Command{ID: candidate.NewID("cmd"), Type: StartType, TypeVersion: 1, Actor: s.Actor, Correlation: item, RequestDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(item+" "+step.Job+" "+step.Last)))}, with.Bodies, s.Uploads, func(v *store.View) (w store.Write, err error) {
		if now, left, err := look(v, &w); err != nil {
			return w, err
		} else if len(left) > 0 || !reflect.DeepEqual(now, step) {
			return w, fmt.Errorf("%s changed meanwhile: %w", item, candidate.ErrNotYet)
		}
		if with.Still != nil {
			if err := with.Still(ctx, v); err != nil {
				return w, err
			}
		}
		for _, n := range with.Names {
			if old, _, err := v.Named(ctx, n.Name, n.Revision); err != nil {
				return w, err
			} else if old.ID == "" {
				w.Names = append(w.Names, n)
			}
		}
		rec, err := record(ctx, v, id, step, with, inputs, on)
		if err != nil {
			return w, err
		}
		candidate.Save(&w, rec)
		is, err := candidate.Record(ctx, v, item)
		if err != nil {
			return w, err
		}
		if step.Job != Review && is["state"] != "IMPLEMENTING" { // the acceptance, if there was one, ends here
			is["state"] = "IMPLEMENTING"
			delete(is, "returned")
			candidate.Save(&w, is)
		}
		return w, nil
	})
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("the start of %s is not published: %w", id, candidate.ErrNotYet)
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// Planned is the exact plan records that an attempt was given.
func Planned(ctx context.Context, v *store.View, attempt string) ([]store.Ref, error) {
	raw, _, err := v.Record(ctx, attempt)
	var rec struct{ Inputs []store.Ref }
	if err == nil {
		err = json.Unmarshal(raw, &rec) // also if nobody saved it
	}
	return slices.DeleteFunc(rec.Inputs, func(r store.Ref) bool {
		return !slices.Contains([]string{"verification_plan", "design_baseline", "delivery_baseline", "phase_release", "planning_record"}, r.Kind)
	}), err
}

// Plan is what a step's attempt is given: the exact plan records, which a later attempt has from the one that it follows, and the
// commit that its work begins on.
func Plan(ctx context.Context, v *store.View, s Step) (plan []store.Ref, on string, err error) {
	if on, err = base(ctx, v, s); err != nil || s.Pattern == "" {
		return s.Plan, on, err
	}
	plan, err = Planned(ctx, v, s.Pattern)
	return plan, on, err
}

// given is what the new attempt is given: the plan records, and then what it goes on from, and the commit that its work begins on.
// Without a plan or a baseline there is nothing to work by, and no start can bring one.
func given(ctx context.Context, v *store.View, step Step) (inputs []any, on string, err error) {
	plan, on, err := Plan(ctx, v, step)
	if err != nil {
		return nil, "", err
	}
	has := map[string]bool{}
	for _, r := range plan {
		has[r.Kind] = true
	}
	missing := ""
	switch {
	case !has["verification_plan"]:
		missing = "verification plan"
	case !has["design_baseline"] && !has["delivery_baseline"]:
		missing = "baseline"
	case (step.Job == Review || step.Pattern == "") && !has["phase_release"] && !has["planning_record"]:
		missing = "release"
	}
	if missing != "" {
		return nil, "", fmt.Errorf("%s: %s was never given a %s: %w", step.Item, cmp.Or(step.Pattern, "its first attempt"), missing, candidate.ErrNotYet)
	}
	more := slices.Concat(plan, []store.Ref{step.Of.Ref, step.Review}, step.Findings)
	if step.Job == Review {
		_, _, lists, err := review.Checklists()
		if err != nil {
			return nil, "", err
		}
		more = append(more, lists...)
	}
	for _, r := range more {
		if r.ID != "" {
			inputs = append(inputs, map[string]any{"kind": r.Kind, "id": r.ID, "revision": r.Revision})
		}
	}
	return inputs, on, nil
}

// record is the new attempt.
func record(ctx context.Context, v *store.View, id string, step Step, with Equipment, inputs []any, on string) (map[string]any, error) {
	job, err := prompts.ForJob(step.Job)
	if err != nil {
		return nil, err
	}
	role := map[bool]string{false: "IMPLEMENTER", true: "REVIEWER"}[step.Job == Review]
	rec := map[string]any{"kind": "worker_attempt", "base": on, "schema_version": 1, "id": id, "revision": json.Number("0"), "job": map[string]any{"kind": "worker_job", "id": candidate.NewID("job")},
		"work_item": map[string]any{"kind": "work_item", "id": step.Item}, "role": role, "role_contract": job.Role.Name, "job_contract": job.Module.Name, "inputs": inputs, "input_artifacts": append([]any{}, with.Artifacts...), "outputs": []any{},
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
