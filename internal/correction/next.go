//go:build linux

// Package correction decides what a Work Item needs next, once its first attempt is over.
package correction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/store"
)

// The jobs, as prompts.ForJob names them.
const (
	Again  = "implementer.implementation/v1" // the same work once more, because its last attempt gave nothing to review
	Review = "reviewer.implementation/v1"
)

// Step is the next attempt of a Work Item.
type Step struct {
	Item, Job string
	After     string              // the attempt that it goes on from, or "" for an independent start
	Last      string              // the Work Item's last attempt, so that no two starts can be taken for one
	Pattern   string              // the attempt that was given what this one is given too: the plan, the baselines and the release
	Of        candidate.Candidate // that is reviewed
	Lacks     []string            // what the attempt before it lacked
}

// Chooser decides what comes next.
type Chooser struct {
	// Owner gives ErrNotYet unless the owner asked for another attempt after this one, which was cancelled, or whose result
	// nobody could judge (#965).
	Owner func(ctx context.Context, v *store.View, attempt string) error
}

type attempt struct {
	store.Ref
	State, Role string
	Result      string `json:"terminal_result"`
	Inputs      []store.Ref
}

// reviews says whether the attempt is a Reviewer's of this candidate.
func (a attempt) reviews(id string) bool {
	return a.Role == "REVIEWER" && slices.ContainsFunc(a.Inputs, func(r store.Ref) bool { return r.ID == id })
}

// Next says what a Work Item needs next, and changes nothing. Every reason why nothing may start is an ErrNotYet.
func (c *Chooser) Next(ctx context.Context, v *store.View, item string) (step Step, withdraw []string, err error) {
	no := func(format string, args ...any) (Step, []string, error) {
		return Step{}, nil, fmt.Errorf("%s: %s: %w", item, fmt.Sprintf(format, args...), candidate.ErrNotYet)
	}
	is, err := candidate.Record(ctx, v, item)
	if err != nil {
		return step, nil, err
	}
	attempts, err := all[attempt](ctx, v, v.Attempts, item)
	raw, admitted, err2 := v.Admitted(ctx, item)
	if err = errors.Join(err, err2); err == nil && admitted {
		err = json.Unmarshal(raw, &step.Of)
	}
	if err != nil {
		return Step{}, nil, fmt.Errorf("%s: %w", item, err)
	}
	if len(attempts) == 0 {
		return no("nobody has worked on it, and its first attempt isn't chosen here")
	}
	for _, a := range attempts {
		if a.State != "TERMINATED" {
			return no("%s is %s", a.ID, a.State)
		}
	}
	last := attempts[len(attempts)-1]
	step.Item, step.Last = item, last.ID
	switch is["state"] {
	case "IMPLEMENTING":
		if step.Lacks, err = c.lacked(ctx, v, last); err != nil {
			return Step{}, nil, err
		}
		if admitted {
			return no("what follows a correction is not decided yet") // the next part does
		}
		step.Job, step.After, step.Pattern = Again, last.ID, last.ID
		return step, nil, nil
	case "IN_REVIEW":
		if !admitted {
			return no("it has no candidate")
		}
		step.Job, step.Pattern = Review, step.Of.Attempt.ID
		if !last.reviews(step.Of.ID) {
			return step, nil, nil
		}
		return no("what follows a review is not decided yet") // the next part does
	}
	return no("it is %v", is["state"])
}

// lacked says why an attempt that is over gave nothing, or ErrNotYet if nothing may follow it.
func (c *Chooser) lacked(ctx context.Context, v *store.View, a attempt) ([]string, error) {
	switch a.Result {
	case "FAILED", "INTERRUPTED":
		return []string{a.ID + " ended with no result: it is " + a.Result}, nil
	case "CANCELLED":
		return []string{a.ID + " was cancelled"}, c.Owner(ctx, v, a.ID)
	}
	raw, found, err := v.Candidate(ctx, a.ID)
	if err == nil && !found {
		err = fmt.Errorf("the result of %s is not judged: %w", a.ID, candidate.ErrNotYet)
	}
	var is candidate.Candidate
	if err == nil {
		err = json.Unmarshal(raw, &is)
	}
	if err == nil && is.Verdict == candidate.Unchecked {
		err = c.Owner(ctx, v, a.ID)
	}
	return is.Missing, err
}

// all reads every record whose ID a query of the store gives for a Work Item.
func all[T any](ctx context.Context, v *store.View, ids func(context.Context, string) ([][]byte, error), item string) (out []T, err error) {
	list, err := ids(ctx, item)
	for _, id := range list {
		var one T
		raw, _, e := v.Record(ctx, string(id))
		err = errors.Join(err, e, json.Unmarshal(raw, &one))
		out = append(out, one)
	}
	return out, err
}
