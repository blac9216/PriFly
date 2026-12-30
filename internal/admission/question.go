package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// standing is how long the action that Factory itself prepares can be confirmed. Settle then prepares it anew.
const standing = 7 * 24 * time.Hour

// early is the budget that Factory proposes for a phase whose package states none: the limits of one Work Item.
var early = Budget{8, 720}

// test is what the tests of one Validation Target may use (P9).
var test = Budget{3, 90}

// question is the condition of a package's question, and trouble that of a message about it from one of the templates.
func question(pkg string) string { return "to confirm: " + pkg }
func trouble(tell, pkg string) string {
	return strings.ReplaceAll(tell, "_", " ") + ": " + pkg
}

var troubles = []string{"unknown_producer", "package_refused"}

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
	var asked, stands bool      // an item is open, and what it asks still holds
	told := map[string]string{} // the open messages, and what they say
	var why *refusal
	err = r.Published.Read(func(v *store.View) error {
		i, err := attention.Open(v.Attention(ctx, question(pkg)))
		if err != nil && !errors.Is(err, attention.ErrNoItem) {
			return err
		}
		asked = err == nil
		for _, tell := range troubles {
			if i, err := attention.Open(v.Attention(ctx, trouble(tell, pkg))); err == nil {
				told[tell] = i.Parts["what_happened"].Facts
			} else if !errors.Is(err, attention.ErrNoItem) {
				return err
			}
		}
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
		_, _, err = g.wanted(ctx, v)
		if errors.As(err, &why) {
			return nil
		}
		return err
	})
	if err != nil {
		return err
	}
	for tell, said := range told { // one that no longer says why it can't be confirmed is over
		if why != nil && why.tell == tell && strings.Contains(said, why.fact) {
			continue
		}
		if err := r.end(ctx, trouble(tell, pkg), "This no longer keeps the package from being confirmed."); err != nil {
			return err
		}
		delete(told, tell)
	}
	if stands {
		return nil
	} else if why == nil {
		c := r.own()
		c.Type, c.TypeVersion, c.RequestDigest = AskType, 1, text(at(g.rec, "source", "digest")) // its ID is new, so this is never compared
		a, err := r.freeze(ctx, c, g, standing, func(v *store.View) (Ask, string, error) { return g.wanted(ctx, v) })
		return done(a.Answer, err)
	}
	if asked {
		if err := r.end(ctx, question(pkg), "Nothing is asked any more: "+why.detail); err != nil {
			return err
		}
	}
	if why.tell == "" || told[why.tell] != "" {
		return nil
	}
	of := []attention.Ref{g.ref()}
	return done(r.Desk.Raise(ctx, r.own(), why.tell, map[string]string{"package": pkg, "missing": why.fact}, of, attention.Problem{Condition: trouble(why.tell, pkg), Scope: of,
		Urgency: "ACTION_REQUIRED", NextAction: why.next, Answer: "NONE"}))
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

// wanted is the release that the package itself asks for, if it can be asked for and never was released, and where its budget comes
// from: the last one that the owner gave this phase, else the package.
func (g *gate) wanted(ctx context.Context, v *store.View) (Ask, string, error) {
	of, work, ask := "the limits of one Work Item, because the package states none for this phase", "", Ask{Package: text(g.rec["id"]), Phase: text(g.rec["proposed_release"]), Budget: early}
	if ask.Phase == execution {
		ask.Budget, of, work = g.proposes()
	}
	all, err := Releases(ctx, v, g.b.Initiative)
	if err != nil {
		return ask, of, err
	}
	if i := slices.IndexFunc(all, func(r Release) bool { return r.Phase == ask.Phase }); i >= 0 {
		of, ask.Budget = "the last budget that the owner gave this phase", all[i].Budget
	}
	of += work
	if slices.ContainsFunc(all, func(r Release) bool { return r.Package == ask.Package }) {
		return ask, of, invalid("the package was released")
	}
	_, err = g.action(ctx, v, ask)
	return ask, of, err
}

// proposes is the cap that the package states for its whole Initiative, or what P9 allows its own work if it states none. It says
// which one it is, and what the work comes to.
func (g *gate) proposes() (b Budget, of, work string) {
	var own, cap Budget
	n, twice := map[string]int{}, ""
	for _, f := range g.b.Files {
		one := map[string]Budget{"ExecutionEnvelope/v1": budgetOf(f.Content["bounds"]), "ValidationTarget/v1": test}[f.Type]
		own = Budget{own.Attempts + one.Attempts, own.Minutes + one.Minutes}
		n[f.Type]++
	}
	for _, f := range (&plan{b: g.b}).of("Baseline/v1 DELIVERY") {
		thresholds, _ := f.Content["thresholds"].([]any)
		for _, one := range thresholds {
			value, _ := at(one, "value").(json.Number) // a package that no longer passes its checks can hold anything
			n, _ := value.Int64()
			half := map[string]*int64{"Initiative cap, attempts": &cap.Attempts, "Initiative cap, Worker minutes": &cap.Minutes}[text(at(one, "name"))+", "+text(at(one, "unit"))]
			if half == nil {
				continue
			} else if *half > 0 && *half != n {
				twice += fmt.Sprintf(". It states the cap with %d and with %d %s, and the later number is the one that counts", *half, n, text(at(one, "unit")))
			}
			*half = n
		}
	}
	work = fmt.Sprintf(". The package's own work comes to %s: what its %d Execution Envelopes allow, and %s for each of its %d tests of integrated work. A test that has to be repeated after a correction needs more%s",
		own, n["ExecutionEnvelope/v1"], test, n["ValidationTarget/v1"], twice)
	switch {
	case cap.Attempts > 0 && cap.Minutes > 0:
		if own.Attempts > cap.Attempts || own.Minutes > cap.Minutes {
			work += fmt.Sprintf(". That doesn't fit into the cap of %s", cap)
		}
		return cap, "the cap that the package states for its whole Initiative", work
	case cap.Attempts > 0:
		return own, "the package's own work, because its Initiative cap has no Worker minutes", work
	case cap.Minutes > 0:
		return own, "the package's own work, because its Initiative cap has no attempts", work
	}
	return own, "the package's own work, because it states no Initiative cap", work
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
