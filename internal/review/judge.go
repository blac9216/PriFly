//go:build linux

package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/results"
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
	Results   *results.Registry
	// Given says what the attempt was given to answer. Judge itself adds the questions of the checklists.
	Given func(ctx context.Context, v *store.View, attempt string) (Given, error)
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
	Role        string
	Result      string    `json:"terminal_result"`
	Item        store.Ref `json:"work_item"`
	Job         store.Ref
	Predecessor store.Ref
	Inputs      []store.Ref
}

// of is the inputs of these kinds.
func (a attempt) of(kinds ...string) (out []store.Ref) {
	for _, r := range a.Inputs {
		if slices.Contains(kinds, r.Kind) {
			out = append(out, r)
		}
	}
	return out
}

// subject is the candidate that a review attempt was to judge.
type subject struct {
	attempt attempt
	item    struct {
		store.Ref
		State       string
		Constraints []store.Ref
	}
	candidate struct {
		candidate.Candidate
		Attempt store.Ref
	}
	// What was handed in, as it came and as it was read, and what it answers.
	raw   []byte
	given Given
	sub   Submission
	body  results.Body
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
	of := s.attempt.of("candidate")
	if len(of) != 1 {
		return s, fmt.Errorf("%s: %w: one candidate, and not %d", id, candidate.ErrInputs, len(of))
	}
	return s, load(ctx, v, of[0].ID, &s.candidate)
}

// Judge judges an attempt's review, and saves the answer. A complete one becomes a Review Result, and a certificate if it
// approves. One that isn't complete, isn't independent or isn't about the newest candidate is saved as incomplete. Whoever asks
// again gets the same answer. An error says nothing about the review, and nothing is saved.
func (j *Judge) Judge(ctx context.Context, attempt string) (Verdict, error) {
	if out, known, err := Of(ctx, j.Published, attempt); err != nil || known {
		return out, err
	}
	var s subject
	var missing []string
	if err := j.Published.Read(func(v *store.View) (err error) {
		if s, err = about(ctx, v, attempt); err == nil {
			missing, err = j.missing(ctx, v, &s)
		}
		return err
	}); err != nil {
		return Verdict{}, err
	}
	if len(missing) == 0 {
		return j.save(ctx, s, func(v *store.View, w *store.Write) error { return j.complete(ctx, v, w, s) })
	}
	return j.incomplete(ctx, s, missing)
}

// GiveUp saves that nobody could judge an attempt's review, and why. It is for whoever has asked often enough.
func (j *Judge) GiveUp(ctx context.Context, attempt string, why error) (Verdict, error) {
	var s subject
	if err := j.Published.Read(func(v *store.View) (err error) { s, err = about(ctx, v, attempt); return err }); err != nil {
		return Verdict{}, err
	}
	return j.incomplete(ctx, s, []string{"nobody could judge it: " + why.Error()})
}

// missing reads the review into s, and says everything that keeps it from counting.
func (j *Judge) missing(ctx context.Context, v *store.View, s *subject) ([]string, error) {
	id := s.attempt.ID
	quality, probes, versions, err := Checklists()
	if err != nil {
		return nil, err
	}
	for _, kinds := range [][]string{{"verification_plan"}, {"design_baseline", "delivery_baseline"}, {"planning_record", "phase_release"}} {
		if s.attempt.of(kinds...) == nil {
			return nil, fmt.Errorf("%s: %w: a %s", id, candidate.ErrInputs, strings.Join(kinds, " or a "))
		}
	}
	for _, p := range versions {
		if !slices.Contains(s.attempt.Inputs, p) {
			return nil, fmt.Errorf("%s: %w: the checklist %s", id, candidate.ErrInputs, p.ID)
		}
	}
	given, err := j.Given(ctx, v, id)
	if err != nil {
		return nil, err
	}
	given.Quality, given.Attacks = quality, probes // by name, whatever was handed over
	raw, message, promise, err := candidate.Handed(ctx, v, id, j.Results, given.Contents)
	if err != nil {
		return nil, err
	}
	sub, body, out := Complete(j.Results, promise, message, given)
	s.raw, s.given, s.sub, s.body = raw, given, sub, body
	c := s.candidate
	if g := given.Subject; g.Candidate != c.ID || g.Commit != c.Commit || g.Tree != c.Tree || g.Base != c.Base {
		out = append(out, "what the Reviewer was given isn't "+c.ID)
	}
	for _, f := range given.Prior {
		if text, err := changed(ctx, v, f); err != nil {
			return nil, err
		} else if text != "" {
			out = append(out, text)
		}
	}
	for _, f := range body.Findings {
		var gone []string
		for _, r := range f.Violated {
			if kind, err := s.kind(ctx, v, r.ID, r.Revision); err != nil {
				return nil, err
			} else if kind == "" {
				gone = append(gone, fmt.Sprintf("%s in revision %d", r.ID, r.Revision))
			}
		}
		if len(gone) > 0 {
			out = append(out, fmt.Sprintf("Finding %q names what isn't there, or was given in another revision: %s", f.ID, strings.Join(gone, ", ")))
		}
	}
	more, err := s.dependent(ctx, v)
	return append(out, more...), err
}

// changed says that a Finding isn't what the review was given any more, or "".
func changed(ctx context.Context, v *store.View, f store.Ref) (string, error) {
	var now store.Ref
	if err := load(ctx, v, f.ID, &now); err != nil || now.Revision == f.Revision {
		return "", err
	}
	return fmt.Sprintf("%s has changed since the review began: it was given in revision %d", f.ID, f.Revision), nil
}

// kind is the kind of a record that a Finding may name, or "" if it may not: what the review was asked about in exactly that
// revision, and any other one if it is saved, in that revision or a later one.
func (s subject) kind(ctx context.Context, v *store.View, id string, revision int64) (string, error) {
	for _, r := range slices.Concat(s.attempt.Inputs, s.item.Constraints) {
		if r.ID == id {
			if r.Revision != revision {
				return "", nil
			}
			return r.Kind, nil
		}
	}
	raw, found, err := v.Record(ctx, id)
	if err != nil || !found {
		return "", err
	}
	var now store.Ref
	if err = json.Unmarshal(raw, &now); revision > now.Revision {
		return "", err
	}
	return now.Kind, err
}

// dependent says what keeps the Reviewer from being independent, and whether there is a newer candidate. All of it comes from
// PriFly's own records.
func (s subject) dependent(ctx context.Context, v *store.View) (out []string, err error) {
	var maker attempt
	if err = load(ctx, v, s.candidate.Attempt.ID, &maker); err != nil {
		return nil, err
	}
	if maker.Job.ID == s.attempt.Job.ID {
		out = append(out, "the Reviewer isn't independent of "+maker.ID+", which made the candidate")
	}
	for id := s.attempt.Predecessor.ID; id != ""; { // a conversation that goes on may have seen only this candidate
		var before attempt
		if err = load(ctx, v, id, &before); err != nil {
			return nil, err
		}
		if of := before.of("candidate"); before.Role != "REVIEWER" || len(of) != 1 || of[0].ID != s.candidate.ID {
			out = append(out, "the Reviewer isn't independent: it goes on from "+id+", which wasn't a review of this candidate alone")
		}
		id = before.Predecessor.ID
	}
	raw, _, err := v.Admitted(ctx, s.item.ID)
	var last store.Ref
	if err = errors.Join(err, json.Unmarshal(raw, &last)); err == nil && last.ID != s.candidate.ID {
		out = append(out, "another candidate came after it: "+last.ID)
	}
	return out, err
}

// incomplete saves what the review lacks.
func (j *Judge) incomplete(ctx context.Context, s subject, missing []string) (Verdict, error) {
	return j.save(ctx, s, func(_ *store.View, w *store.Write) error {
		candidate.Save(w, map[string]any{"kind": "incomplete_review", "schema_version": 1, "id": candidate.NewID("irv"), "revision": json.Number("0"), "work_item": ref(s.item.Ref),
			"candidate": ref(s.candidate.Ref), "attempt": named("worker_attempt", s.attempt.ID), "missing": each(missing, text)})
		return nil
	})
}

// save saves what add adds, unless there is a verdict by now, or the Work Item has changed since it was read.
func (j *Judge) save(ctx context.Context, s subject, add func(*store.View, *store.Write) error) (Verdict, error) {
	id := s.attempt.ID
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
			return w, add(v, &w)
		})
	if err != nil && !errors.Is(err, errJudged) { // by somebody else, at the same time
		return Verdict{}, err
	} else if err == nil && a.Disposition != publication.Released {
		return Verdict{}, fmt.Errorf("the verdict on %s is not published: %w", id, candidate.ErrNotYet)
	}
	out, _, err := Of(ctx, j.Published, id)
	return out, err
}
