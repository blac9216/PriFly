//go:build linux

package review

import (
	"context"
	"errors"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/store"
)

// conditions is what the Reviewer says of the work's own way, beside its quality and what it was asked for.
var conditions = []string{"the pull request shows this candidate and nothing else", "the change stays inside its implementation envelope", "the evidence is about this candidate"}

// Reader says what a review has to answer, from what is saved. The Reviewer's instructions and Judge use the same list. #88
// gives the functions.
type Reader struct {
	// Shown is the pull request that shows a commit of a Work Item, and its branch.
	Shown func(ctx context.Context, v *store.View, item, commit string) (number int64, branch string, err error)
	// Protected is every check that a Reviewer runs itself for this candidate, whoever ran it before.
	Protected func(ctx context.Context, v *store.View, c candidate.Candidate) ([]string, error)
	// Contents is the digest of the contents schema that an attempt was given.
	Contents func(ctx context.Context, v *store.View, attempt string) (string, error)
}

// Given is for Judge.
func (r Reader) Given(ctx context.Context, v *store.View, id string) (g Given, err error) {
	s, err := about(ctx, v, id)
	if err == nil {
		g, err = r.Of(ctx, v, s.candidate.ID)
	}
	if err == nil {
		g.Contents, err = r.Contents(ctx, v, id)
	}
	return g, err
}

// Of is what a review of this admitted candidate has to answer now.
func (r Reader) Of(ctx context.Context, v *store.View, id string) (g Given, err error) {
	var c candidate.Candidate
	if err = load(ctx, v, id, &c); err != nil {
		return g, err
	}
	var item struct {
		Outcomes                  []struct{ Key string } `json:"required_outcomes"`
		Requirements, Constraints []store.Ref
	}
	var proof struct {
		Changed []string `json:"test_changes"`
	}
	if err = errors.Join(load(ctx, v, c.Item.ID, &item), load(ctx, v, c.Evidence.ID, &proof)); err != nil {
		return g, err
	}
	if g.Quality, g.Attacks, _, err = Checklists(); err != nil {
		return g, err
	}
	for _, o := range item.Outcomes {
		g.Obligations = append(g.Obligations, o.Key)
	}
	for _, o := range append(item.Requirements, item.Constraints...) {
		g.Obligations = append(g.Obligations, o.ID)
	}
	g.Conditions, g.Evidence = conditions, []store.Ref{c.Evidence}
	open, err := v.Open(ctx, c.Item.ID) // also what a released plan gave to this work, though that keeps no certificate from being used
	if err != nil {
		return g, err
	}
	for _, id := range open {
		var f store.Ref
		if err = load(ctx, v, string(id), &f); err != nil {
			return g, err
		}
		g.Prior = append(g.Prior, f)
	}
	if g.Again, err = r.Protected(ctx, v, c); err != nil {
		return g, err
	}
	g.Again = append(g.Again, proof.Changed...) // a test that the candidate changed proves nothing by itself
	g.Subject = Subject{Candidate: c.ID, Commit: c.Commit, Tree: c.Tree, Base: c.Base}
	g.Subject.PullRequest, g.Branch, err = r.Shown(ctx, v, c.Item.ID, c.Commit)
	return g, err
}
