//go:build linux

package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// JudgeType is the command that judges the result of one review attempt, once.
const JudgeType = "review.judge"

// Types is what the lane must know of it: the candidate is published long before, so only another review of the same Work Item
// could be in its way.
func Types() map[string]publication.Type {
	return map[string]publication.Type{JudgeType: {Needs: []string{JudgeType}}}
}

var errJudged = errors.New("this is judged already")

// Judge judges the results of review attempts that are over.
type Judge struct {
	Lane interface {
		Submit(context.Context, store.Command, publication.Decide) (publication.Answer, error)
	}
	Published *query.Snapshot
	Actor     string
}

// Verdict is what one attempt's review became: a Review Result, or an incomplete one, which says nothing of the candidate.
type Verdict struct {
	store.Ref
	Verdict string   // "" for an incomplete one
	Missing []string // of an incomplete one
}

// Of returns what was published of an attempt's review, and whether it is judged.
func Of(ctx context.Context, published *query.Snapshot, attempt string) (out Verdict, known bool, err error) {
	err = published.Read(func(v *store.View) error {
		raw, found, err := v.Review(ctx, attempt)
		if known = found; err != nil || !found {
			return err
		}
		return json.Unmarshal(raw, &out)
	})
	return out, known, err
}

// Waiting is every review attempt whose result is to be judged.
func (j *Judge) Waiting(ctx context.Context) (out []string, err error) {
	err = j.Published.Read(func(v *store.View) error {
		all, err := v.Unreviewed(ctx)
		for _, id := range all {
			var a attempt
			if err = errors.Join(err, load(ctx, v, string(id), &a)); a.Role == "REVIEWER" {
				out = append(out, a.ID)
			}
		}
		return err
	})
	return out, err
}

// attempt is what a Worker Attempt's record says.
type attempt struct {
	store.Ref
	Role   string
	Result string    `json:"terminal_result"`
	Item   store.Ref `json:"work_item"`
	Inputs []store.Ref
}

// subject is the candidate that a review attempt was to judge.
type subject struct {
	attempt attempt
	item    struct {
		store.Ref
		State string
	}
	candidate candidate.Candidate
}

func load(ctx context.Context, v *store.View, id string, into any) error {
	raw, _, err := v.Record(ctx, id)
	if err = errors.Join(err, json.Unmarshal(raw, into)); err != nil {
		return fmt.Errorf("%q: %w", id, err)
	}
	return nil
}

// ref is what a record takes instead of a store.Ref.
func ref(r store.Ref) map[string]any {
	return map[string]any{"kind": r.Kind, "id": r.ID, "revision": r.Revision}
}

// about reads an attempt whose review can be judged, and what it is about.
func about(ctx context.Context, v *store.View, id string) (s subject, err error) {
	if err = load(ctx, v, id, &s.attempt); err == nil && (s.attempt.Role != "REVIEWER" || s.attempt.Result != "COMPLETED") {
		err = fmt.Errorf("%s is %s with %q: %w", id, s.attempt.Role, s.attempt.Result, candidate.ErrNotYet)
	}
	if err == nil {
		err = load(ctx, v, s.attempt.Item.ID, &s.item)
	}
	if err == nil && s.item.State != "IN_REVIEW" {
		err = fmt.Errorf("%s is %s: %w", s.item.ID, s.item.State, candidate.ErrNotYet)
	}
	if err != nil {
		return s, err
	}
	var of []store.Ref
	for _, r := range s.attempt.Inputs {
		if r.Kind == "candidate" {
			of = append(of, r)
		}
	}
	if len(of) != 1 {
		return s, fmt.Errorf("%s: %w: one candidate, and not %d", id, candidate.ErrInputs, len(of))
	}
	return s, load(ctx, v, of[0].ID, &s.candidate)
}

// GiveUp saves that nobody could judge an attempt's review, and why. It is for whoever has asked often enough.
func (j *Judge) GiveUp(ctx context.Context, attempt string, why error) (Verdict, error) {
	var s subject
	if err := j.Published.Read(func(v *store.View) (err error) { s, err = about(ctx, v, attempt); return err }); err != nil {
		return Verdict{}, err
	}
	return j.incomplete(ctx, s, []string{"nobody could judge it: " + why.Error()})
}

// incomplete saves what the review lacks, unless there is a verdict by now, or the Work Item has changed since it was read.
func (j *Judge) incomplete(ctx context.Context, s subject, missing []string) (Verdict, error) {
	id := s.attempt.ID
	var lacks []any
	for _, one := range missing {
		lacks = append(lacks, one)
	}
	a, err := j.Lane.Submit(ctx, store.Command{ID: candidate.NewID("cmd"), Type: JudgeType, TypeVersion: 1, Actor: j.Actor, Correlation: id, RequestDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(id)))},
		func(v *store.View) (w store.Write, err error) {
			_, known, err := v.Review(ctx, id)
			var now store.Ref
			if err = errors.Join(err, load(ctx, v, s.item.ID, &now)); err != nil {
				return w, err
			} else if known {
				return w, errJudged
			} else if now.Revision != s.item.Revision {
				return w, fmt.Errorf("%s has changed: %w", now.ID, candidate.ErrNotYet)
			}
			candidate.Save(&w, map[string]any{"kind": "incomplete_review", "schema_version": 1, "id": candidate.NewID("irv"), "revision": json.Number("0"), "work_item": ref(s.item.Ref),
				"candidate": ref(s.candidate.Ref), "attempt": map[string]any{"kind": "worker_attempt", "id": id}, "missing": lacks})
			return w, nil
		})
	if err != nil && !errors.Is(err, errJudged) { // by somebody else, at the same time
		return Verdict{}, err
	} else if err == nil && a.Disposition != publication.Released {
		return Verdict{}, fmt.Errorf("the verdict on %s is not published: %w", id, candidate.ErrNotYet)
	}
	out, _, err := Of(ctx, j.Published, id)
	return out, err
}
