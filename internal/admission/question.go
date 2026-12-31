package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// standing is how long the action that Factory itself prepares can be confirmed. Settle then prepares it anew.
const standing = 7 * 24 * time.Hour

// early is the budget that Factory proposes for a phase whose package states none: the limits of one Work Item.
var early = Budget{8, 720}

// question is the condition of a package's question.
func question(pkg string) string { return "to confirm: " + pkg }

// Settle brings the question about every package up to date with what is published: one that is ready to confirm is
// asked about once, and nothing else is. priflyd calls it when it starts, after an import, and from time to time. It may
// stop anywhere, because the next call goes on from there.
func (r *Releaser) Settle(ctx context.Context) error {
	var all []string
	err := r.Published.Read(func(v *store.View) (err error) {
		all, err = v.Packages(ctx)
		return err
	})
	for _, pkg := range all {
		r.mu.Lock()
		err = errors.Join(err, r.settle(ctx, pkg))
		r.mu.Unlock()
	}
	return err
}

func (r *Releaser) settle(ctx context.Context, pkg string) error {
	g, err := r.gate(ctx, pkg)
	if err != nil {
		return err
	}
	var asked, stands bool // an item is open, and what it asks still holds
	var why *refusal
	err = r.Published.Read(func(v *store.View) error {
		i, err := attention.Open(v.Attention(ctx, question(pkg)))
		if err != nil && !errors.Is(err, attention.ErrNoItem) {
			return err
		}
		asked = err == nil
		if asked && i.OwnerAction != nil {
			old, err := current(ctx, v, i.OwnerAction.Action.ID)
			if err != nil {
				return err
			}
			if _, err = g.again(ctx, v, old, r.Now()); err == nil || !errors.As(err, new(*refusal)) {
				stands = err == nil
				return err
			}
		}
		_, err = g.wanted(ctx, v)
		if errors.As(err, &why) {
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	if stands {
		return nil
	} else if why == nil {
		c := r.own()
		c.Type, c.TypeVersion, c.RequestDigest = AskType, 1, text(at(g.rec, "source", "digest")) // its ID is new, so this is never compared
		a, err := r.freeze(ctx, c, g, standing, func(v *store.View) (Ask, error) { return g.wanted(ctx, v) })
		return done(a.Answer, err)
	}
	if asked {
		return r.end(ctx, question(pkg), "Nothing is asked any more: "+why.detail)
	}
	return nil
}
func (r *Releaser) end(ctx context.Context, condition, reason string) error {
	return done(r.Desk.Close(ctx, r.own(), condition, reason))
}

// done is an error for a command that isn't known to be published.
func done(a publication.Answer, err error) error {
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("command %s: %s", a.Command, a.Disposition)
	}
	return err
}

// own is a new command of Factory's.
func (r *Releaser) own() store.Command {
	id := newID("cmd")
	return store.Command{ID: id, Actor: r.Actor, Correlation: id}
}

func (g *gate) ref() attention.Ref {
	n, _ := g.rec["revision"].(json.Number).Int64()
	return attention.Ref{Kind: "review_package", ID: text(g.rec["id"]), Revision: n}
}

// wanted is the release that the package itself asks for, if it can be asked for and never was released. Its budget is
// the last one that the owner gave this phase. Else it is early.
func (g *gate) wanted(ctx context.Context, v *store.View) (Ask, error) {
	ask := Ask{Package: text(g.rec["id"]), Phase: text(g.rec["proposed_release"]), Budget: early}
	all, err := Releases(ctx, v, g.b.Initiative)
	if err != nil {
		return ask, err
	}
	i := slices.IndexFunc(all, func(r Release) bool { return r.Phase == ask.Phase })
	if i >= 0 {
		ask.Budget = all[i].Budget
	}
	if slices.ContainsFunc(all, func(r Release) bool { return r.Package == ask.Package }) {
		return ask, invalid("the package was released")
	}
	_, err = g.action(ctx, v, ask)
	return ask, err
}

// asks is a package's question, as its maker wrote it.
type asks struct {
	Needed       string
	Background   string
	WhatHappened struct{ Facts string } `json:"what_happened"`
	WhyItMatters string                 `json:"why_it_matters"`
	Options      []attention.Option
	Recommended  attention.Option `json:"recommendation"`
	Confirms     string
}

// question is the package's own, or nil if a confirmation chooses none of its options.
func (g *gate) question() *asks {
	raw, _ := json.Marshal(brought(g.b)[0].Content["question"])
	var q asks
	if json.Unmarshal(raw, &q) != nil || q.Confirms == "" {
		return nil
	}
	return &q
}

// raise raises the package's question, or gives the open one another action.
func (r *Releaser) raise(ctx context.Context, g *gate, action *attention.Action) error {
	q, by := g.question(), attention.Author{Producer: text(g.rec["producer"])}
	action.Option = q.Confirms
	var offered, costs []attention.Option
	for _, o := range q.Options {
		offered = append(offered, attention.Option{Option: o.Option, Consequence: o.Consequence})
		costs = append(costs, attention.Option{Option: o.Option, Cost: o.Cost, Undo: o.Undo})
	}
	of := []attention.Ref{g.ref()} // it holds every file that the question calls its evidence
	return done(r.Desk.Ask(ctx, r.own(), by.Producer, attention.Problem{Condition: question(text(g.rec["id"])), Scope: of, Urgency: "ACTION_REQUIRED",
		NextAction: "Confirm the release, or say what should change.", Answer: "NEEDED", Action: action}, attention.Parts{
		"needed": {Author: by, Text: q.Needed}, "background": {Author: by, Text: q.Background}, "what_happened": {Author: by, Facts: q.WhatHappened.Facts, Evidence: of},
		"why_it_matters": {Author: by, Text: q.WhyItMatters}, "options": {Author: by, Offered: offered, Recommendation: q.Recommended}, "cost": {Author: by, Options: costs}}))
}
