//go:build linux

package candidate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/github"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// JudgeType is the command that judges the result of one attempt, once.
const JudgeType = "candidate.judge"

// Types is what the lane must know of it: the attempt's end is published long before, so only another judgement of the same
// Work Item could be in its way.
func Types() map[string]publication.Type {
	return map[string]publication.Type{JudgeType: {Needs: []string{JudgeType}}}
}

var (
	errComplete = errors.New("nobody admits a complete result yet") // until #86 does
	errJudged   = errors.New("this is judged already")
)

// Git takes a commit out of a Worker's tree, and looks at both. A gittransport.Copy does it.
type Git interface {
	Take(ctx context.Context, tree string, k gittransport.Candidate) (int64, error)
	Look(ctx context.Context, tree string, k gittransport.Candidate) (gittransport.Look, error)
	Text(ctx context.Context, text string) error
}

// Judge judges the results of attempts that are over.
type Judge struct {
	Lane interface {
		Submit(context.Context, store.Command, publication.Decide) (publication.Answer, error)
	}
	Published *query.Snapshot
	Actor     string
	Results   *results.Registry
	Git       Git
	// Given says what the attempt was given.
	Given func(ctx context.Context, v *store.View, attempt string) (Given, error)
	// Size says why the Work Item's size statement (#555) forbids a candidate, or "", or gives ErrNotYet.
	Size func(ctx context.Context, v *store.View, attempt string) (string, error)
}

// Given is what an attempt was given to begin with.
type Given struct {
	Tree     string                 // the folder that it worked in
	Commit   gittransport.Candidate // where its commit begins, goes on from and may change files
	Contents string                 // the SHA-256 of its result's contents schema, in hex, as its manifest names it
}

// said is all that was saved of an attempt and its Work Item.
type said struct {
	attempt, item map[string]any
	message       attempts.Message
	promise       results.Promise
	given         Given
	size          string
}

// Judge judges an attempt's result, and saves the answer. Whoever asks again gets the same answer. The attempt has to be over,
// and its folders given back: nobody can change them any more. An error says nothing about the result, and nothing is saved.
func (j *Judge) Judge(ctx context.Context, attempt string) (Candidate, error) {
	if c, known, err := Of(ctx, j.Published, attempt); err != nil || known {
		return c, err
	}
	var s said
	if err := j.Published.Read(func(v *store.View) (err error) { s, err = j.read(ctx, v, attempt); return err }); err != nil {
		return Candidate{}, err
	}
	sub, body, missing := j.complete(s)
	if len(missing) == 0 {
		var err error
		if missing, err = j.look(ctx, s, sub, body); err != nil {
			return Candidate{}, err
		}
	}
	if len(missing) == 0 {
		return Candidate{}, errComplete
	}
	return j.save(ctx, s, func(*store.View) (w store.Write, _ error) {
		Save(&w, map[string]any{"kind": "candidate", "schema_version": 1, "id": NewID("cnd"), "revision": json.Number("0"), "verdict": Incomplete, "missing": list(missing),
			"work_item": map[string]any{"kind": "work_item", "id": ID(s.item), "revision": s.item["revision"]}, "attempt": map[string]any{"kind": "worker_attempt", "id": attempt}})
		return w, nil
	})
}

// list is what a record takes instead of a list of texts.
func list(all []string) []any {
	out := []any{}
	for _, one := range all {
		out = append(out, one)
	}
	return out
}

func (j *Judge) read(ctx context.Context, v *store.View, attempt string) (s said, err error) {
	if s.attempt, err = Record(ctx, v, attempt); err != nil {
		return s, err
	}
	if s.attempt["role"] != "IMPLEMENTER" || s.attempt["terminal_result"] != "COMPLETED" {
		return s, fmt.Errorf("%s is %v with %v: %w", attempt, s.attempt["role"], s.attempt["terminal_result"], ErrNotYet)
	}
	if s.item, err = Record(ctx, v, ID(s.attempt["work_item"])); err != nil {
		return s, err
	} else if s.item["state"] != "IMPLEMENTING" {
		return s, fmt.Errorf("%s is %v: %w", ID(s.item), s.item["state"], ErrNotYet)
	}
	var b struct {
		Job       string
		Subject   attempts.Subject
		Manifests attempts.Manifests
		Result    struct{ Digest string }
	}
	raw, _, err := v.Binding(ctx, attempt)
	if err = errors.Join(err, json.Unmarshal(raw, &b)); err == nil {
		raw, err = v.Body(ctx, b.Result.Digest)
	}
	if err = errors.Join(err, json.Unmarshal(raw, &s.message)); err != nil {
		return s, fmt.Errorf("the result of %s: %w", attempt, err)
	}
	if s.given, err = j.Given(ctx, v, attempt); err != nil {
		return s, err
	}
	schema, _ := j.Results.Contents(b.Job)
	if have := hash(schema); have != s.given.Contents { // that isn't the Implementer's fault
		return s, fmt.Errorf("%s was given the contents schema %s, and this Factory has %s", attempt, s.given.Contents, have)
	}
	s.promise = results.Promise{Job: b.Job, Subject: b.Subject, Output: b.Manifests.Output, Contents: s.given.Contents}
	s.size, err = j.Size(ctx, v, attempt)
	return s, err
}

// complete says what the submission lacks, by itself and beside what was given.
func (j *Judge) complete(s said) (sub Submission, body results.Body, missing []string) {
	var required []string
	for _, o := range s.item["required_outcomes"].([]any) { // its schema requires both
		required = append(required, o.(map[string]any)["key"].(string))
	}
	sub, body, missing = Complete(j.Results, s.promise, s.message, required)
	if s.size != "" {
		missing = append(missing, s.size)
	}
	if base := sub.Candidate.Base; base != "" && base != s.given.Commit.Base { // it is "" if the result can't be read
		missing = append(missing, "the work began on "+s.given.Commit.Base)
	}
	return sub, body, missing
}

// look says what is wrong with the pull request's text or with the commit, and where Git shows otherwise than the submission says.
func (j *Judge) look(ctx context.Context, s said, sub Submission, body results.Body) (wrong []string, err error) {
	k := s.given.Commit
	k.Commit = sub.Candidate.Commit
	revision, _ := s.item["revision"].(json.Number).Int64()
	title, text, err := sub.draft(body.Limitations).Render(store.Ref{Kind: "work_item", ID: ID(s.item), Revision: revision}, k.Commit)
	if err == nil {
		err = j.Git.Text(ctx, title+"\n"+text)
	}
	if err == nil {
		_, err = j.Git.Take(ctx, s.given.Tree, k)
	}
	var is gittransport.Look
	if err == nil {
		is, err = j.Git.Look(ctx, s.given.Tree, k)
	}
	if errors.Is(err, gittransport.ErrRefused) || errors.Is(err, github.ErrText) {
		return []string{err.Error()}, nil
	} else if err != nil {
		return nil, err
	}
	if is.Tree != sub.Candidate.Tree {
		wrong = append(wrong, "the commit's tree is "+is.Tree)
	}
	if !slices.Equal(slices.Sorted(slices.Values(is.Paths)), slices.Sorted(slices.Values(sub.Candidate.Paths))) {
		wrong = append(wrong, "the files that the commit changes are "+short(is.Paths))
	}
	if len(is.Left) > 0 {
		wrong = append(wrong, "the workspace holds what isn't in the commit: "+short(is.Left))
	}
	return wrong, nil
}

// short is a list whose length a Worker decides.
func short(all []string) string { return fmt.Sprintf("%.1000s", fmt.Sprintf("%q", all)) }

// save saves what decide returns, unless there is a verdict by now, or the Work Item has changed since it was read.
func (j *Judge) save(ctx context.Context, s said, decide publication.Decide) (Candidate, error) {
	attempt := ID(s.attempt)
	a, err := j.Lane.Submit(ctx, store.Command{ID: NewID("cmd"), Type: JudgeType, TypeVersion: 1, Actor: j.Actor, Correlation: attempt, RequestDigest: hash([]byte(attempt))},
		func(v *store.View) (store.Write, error) {
			_, known, err := v.Candidate(ctx, attempt)
			item, err2 := Record(ctx, v, ID(s.item))
			if err := errors.Join(err, err2); err != nil {
				return store.Write{}, err
			} else if known {
				return store.Write{}, errJudged
			} else if item["revision"] != s.item["revision"] {
				return store.Write{}, fmt.Errorf("%s has changed: %w", ID(item), ErrNotYet)
			}
			return decide(v)
		})
	if err != nil && !errors.Is(err, errJudged) { // by somebody else, at the same time
		return Candidate{}, err
	} else if err == nil && a.Disposition != publication.Released {
		return Candidate{}, fmt.Errorf("the verdict on %s is not published: %w", attempt, ErrNotYet)
	}
	c, _, err := Of(ctx, j.Published, attempt)
	return c, err
}

func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
