//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/github"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// Accept reads what Deliver needs of an admitted candidate. given is what its attempt was given, and target the branch that it
// is for. The text is the one that was accepted with it.
func Accept(ctx context.Context, v *store.View, c candidate.Candidate, given candidate.Given, target string) (a Accepted, err error) {
	if c.Verdict != candidate.Admitted {
		return a, fmt.Errorf("%s is %s", c.ID, c.Verdict)
	}
	a = Accepted{Item: c.Item.ID, Source: c.Ref, Target: target, Candidate: gittransport.Candidate{Commit: c.Commit, Base: c.Base, Paths: given.Commit.Paths}}
	if c.Updates.ID == "" { // else PriFly made its commit, in its own copy
		a.Tree = given.Tree
	}
	draft, err := c.Draft(ctx, v)
	if err == nil {
		a.Title, a.Text, err = draft.Render(c.Item, c.Commit)
	}
	return a, err
}

// Deliver publishes a candidate's branch and then its pull request, and returns that. Whoever calls it again, also after a
// restart, gets the same one, and nothing is sent twice. A later candidate goes to the same branch, and so to the same pull
// request. The answer comes once that holds the candidate's commit. An older one that was delivered gets its old answer.
func (d *Deliveries) Deliver(ctx context.Context, a Accepted) (made github.Pull, err error) {
	d.one.Lock()
	defer d.one.Unlock()
	head, old := gittransport.Branch(a.Item), false
	var there *providerops.Obligation
	if err := d.Broker.Published.Read(func(v *store.View) error {
		had, err := providerops.History(ctx, v, gittransport.Scope(d.Remote, a.Item))
		for i := 0; i < len(had) && err == nil && !old; i++ {
			old, err = d.Later(ctx, v, had[i].Source, a.Source)
		}
		pulls, err2 := providerops.History(ctx, v, d.Repo.PullScope(head))
		there = done(pulls, nil)
		return errors.Join(err, err2)
	}); err != nil {
		return made, err
	} else if there == nil && old {
		return made, ErrOld
	} else if there == nil { // before anything is saved
		if err := d.Repo.Fits(ctx, a.Title+"\n"+a.Text); err != nil {
			return made, fmt.Errorf("the pull request's text: %w", err)
		}
	}
	branch, err := d.branch(ctx, a)
	if err != nil {
		return made, fmt.Errorf("the branch: %w", err)
	}
	if there == nil {
		pull, err := d.once(ctx, d.Repo.PullScope(head), a.Source, func(cmd store.Command, _ *providerops.Obligation) (string, error) {
			return d.Repo.PreparePull(ctx, d.Broker.Book, cmd, d.Identity, a.Source, branch, a.Target, a.Title, a.Text)
		})
		if err != nil {
			return made, fmt.Errorf("the pull request: %w", err)
		}
		there = &pull
	}
	if made, err = github.Made(*there); err == nil && !old {
		err = d.Repo.Holds(ctx, made.Number, head, a.Commit, a.Target)
	}
	if err != nil {
		return github.Pull{}, err
	}
	made.Head = a.Commit
	return made, nil
}
