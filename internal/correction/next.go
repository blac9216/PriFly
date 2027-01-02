//go:build linux

// Package correction decides what a Work Item needs next, once its first attempt is over.
package correction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/review"
	"github.com/blac9216/PriFly/internal/store"
)

// The jobs, as prompts.ForJob names them.
const (
	Again   = "implementer.implementation/v1"     // the same work once more, because its last attempt gave nothing to review
	Correct = "implementer.current-correction/v1" // an answer to the open Findings about one candidate
	Review  = "reviewer.implementation/v1"
	Rebase  = "rebaser.semantic-conflict-correction/v1" // joins the target branch's commit where Git can't do that by itself
)

// Step is the next attempt of a Work Item.
type Step struct {
	Item, Job string
	After     string      // the attempt that it goes on from, or "" for an independent start
	Last      string      // the Work Item's last attempt, so that no two starts can be taken for one
	Pattern   string      // the attempt that was given what this one is given too: the plan, the baselines and the release
	Plan      []store.Ref // the same for a first attempt, which has no Pattern
	Target    string      // the commit of the target branch that a first attempt or a Rebaser begins on
	// Of is the candidate that is reviewed or corrected, Review what was said of it last, and Findings what is to be corrected.
	Of       candidate.Candidate
	Review   store.Ref
	Findings []store.Ref
	Lacks    []string // what the attempt before it lacked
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

// Next says what a Work Item needs next, and changes nothing. Every reason why nothing may start is an ErrNotYet. withdraw is
// every merge that was prepared and never sent: it has to be withdrawn first.
func (c *Chooser) Next(ctx context.Context, v *store.View, item string) (step Step, withdraw []string, err error) {
	no := func(format string, args ...any) (Step, []string, error) {
		return Step{}, nil, fmt.Errorf("%s: %s: %w", item, fmt.Sprintf(format, args...), candidate.ErrNotYet)
	}
	is, err := candidate.Record(ctx, v, item)
	if err != nil {
		return step, nil, err
	}
	attempts, err := all[attempt](ctx, v, v.Attempts, item)
	blockers, err2 := v.ActiveBlockers(ctx, item)
	findings, err3 := all[struct {
		store.Ref
		Proposal string
	}](ctx, v, v.Open, item)
	unsettled, err6 := v.Unsettled(ctx, item)
	merges, err4 := all[struct{ ID, Step string }](ctx, v, v.Merges, item)
	raw, admitted, err5 := v.Admitted(ctx, item)
	if err = errors.Join(err, err2, err3, err4, err5, err6); err == nil && admitted {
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
	if len(blockers) > 0 {
		return no("%s blocks it", blockers[0])
	}
	for _, m := range merges {
		if m.Step != "PREPARED" {
			return no("its merge %s is %s", m.ID, m.Step)
		}
		withdraw = append(withdraw, m.ID)
	}
	var open []store.Ref
	var planned []string // what asks for another plan, and a released plan gave to this very Work Item
	for _, f := range findings {
		if f.Proposal == "CURRENT_CORRECTION" {
			open = append(open, f.Ref)
		} else if slices.ContainsFunc(unsettled, func(id []byte) bool { return string(id) == f.ID }) {
			return no("%s asks for another plan, which no correction can give", f.ID)
		} else {
			planned = append(planned, f.ID)
		}
	}
	last := attempts[len(attempts)-1]
	step.Item, step.Last = item, last.ID
	// correct makes a correction of step, by a fresh Implementer in the same workspace.
	correct := func(after string) (Step, []string, error) {
		for _, a := range slices.Backward(attempts) {
			if a.Result != "COMPLETED" || !a.reviews(step.Of.ID) {
				continue
			}
			if said, err := judged(ctx, v, a); err != nil {
				return Step{}, nil, err
			} else if said.Verdict != "" {
				step.Review = said.Ref
				break
			}
		}
		if step.Review.ID == "" {
			return no("nobody has reviewed %s", step.Of.ID)
		} else if len(open) == 0 && len(planned) > 0 {
			return no("%s was the last review, and a released plan gave this work all that is open: %s. Only a new Finding that asks for a correction starts one", step.Review.ID, strings.Join(planned, ", "))
		} else if len(open) == 0 {
			return no("%s was the last review, and no Finding is open any more", step.Review.ID)
		}
		step.Job, step.After, step.Pattern, step.Findings = Correct, after, step.Of.Attempt.ID, open
		return step, withdraw, nil
	}
	switch is["state"] {
	case "IMPLEMENTING":
		if last.Role != "IMPLEMENTER" { // a Rebaser brings accepted work up to date: #96 starts that attempt, and repeats it
			return no("%s was a %s's, and that isn't repeated here", last.ID, last.Role)
		}
		if step.Lacks, err = c.lacked(ctx, v, item, last); err != nil {
			return Step{}, nil, err
		}
		if admitted { // it was a correction that gave nothing
			return correct(last.ID)
		}
		step.Job, step.After, step.Pattern = Again, last.ID, last.ID
		return step, withdraw, nil
	case "IN_REVIEW":
		if !admitted {
			return no("it has no candidate")
		}
		step.Job, step.Pattern = Review, step.Of.Attempt.ID
		if !last.reviews(step.Of.ID) {
			return step, withdraw, nil
		}
		var said review.Verdict
		if last.Result != "COMPLETED" {
			step.Lacks, err = c.lacked(ctx, v, item, last)
		} else if said, err = judged(ctx, v, last); err == nil {
			step.Lacks = said.Missing
		}
		if err != nil {
			return Step{}, nil, err
		} else if said.Verdict == "CHANGES_REQUESTED" {
			return correct(step.Of.Attempt.ID)
		} else if said.Verdict == "" { // after an approval it was sent back unchanged, and is reviewed from the start
			step.After = last.ID
		}
		return step, withdraw, nil
	case "ACCEPTED", "MERGE_PENDING":
		if len(open) == 0 {
			return no("it is %v, and nothing has to change", is["state"])
		}
		return correct(step.Of.Attempt.ID)
	}
	return no("it is %v", is["state"])
}

// judged is what a review that is over became, or ErrNotYet if nobody has judged it.
func judged(ctx context.Context, v *store.View, a attempt) (said review.Verdict, err error) {
	raw, found, err := v.Review(ctx, a.ID)
	if err == nil && !found {
		err = fmt.Errorf("the review of %s is not judged: %w", a.ID, candidate.ErrNotYet)
	}
	if err == nil {
		err = json.Unmarshal(raw, &said)
	}
	return said, err
}

// lacked says why an attempt that is over gave nothing, or ErrNotYet if nothing may follow it.
func (c *Chooser) lacked(ctx context.Context, v *store.View, item string, a attempt) ([]string, error) {
	switch a.Result {
	case "FAILED", "INTERRUPTED":
		return []string{a.ID + " ended with no result: it is " + a.Result}, nil
	case "CANCELLED":
		return []string{a.ID + " was cancelled"}, c.asked(ctx, v, item, a.ID, "was cancelled")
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
		err = c.asked(ctx, v, item, a.ID, "gave a result that nobody could judge")
	}
	return is.Missing, err
}

// asked refuses unless the owner asked for another attempt after this one. It says of which Work Item it is, and what became of it.
func (c *Chooser) asked(ctx context.Context, v *store.View, item, attempt, was string) error {
	err := fmt.Errorf("only the owner can have it go on: %w", candidate.ErrNotYet)
	if c.Owner != nil { // else nobody can ask yet
		err = c.Owner(ctx, v, attempt)
	}
	if err != nil {
		return fmt.Errorf("%s: %s %s: %w", item, attempt, was, err)
	}
	return nil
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

// each is never nil.
func each[A, B any](all []A, of func(A) B) []B {
	out := []B{}
	for _, one := range all {
		out = append(out, of(one))
	}
	return out
}
