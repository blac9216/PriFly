package attention

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// at is a new command of the owner or Pilot, aimed at an item.
func (r *rig) at(actor int, i Item) store.Command {
	c := r.by(actor)
	c.Target = &store.Ref{Kind: i.Kind, ID: i.ID, Revision: i.Revision}
	return c
}

func TestARewordingChangesOnlyWords(t *testing.T) {
	r, p := begin(t), problem("package")
	r.asked(t)
	p.Action = action("wait")
	a, err := r.Ask(ctx, r.next(), "planner", p, whole(planner))
	first := r.item(t, a, err)
	r.now = r.now.Add(time.Hour)
	i, want := first, first
	for n, reply := range []string{"which package?", "what?"} { // the second reply comes on top of the first
		c := r.at(owner, first)
		a, err = r.NotClear(ctx, c, reply)
		i, want.Revision = r.item(t, a, err), int64(n+2)
		want.Unclear = &Unclear{from(owner).Sender, r.now, reply}
		equal(t, i, want)
		equal(t, r.event, "attention.not_clear1 attention_item.not_clear")
		r.refused(t, publication.ErrConflict.Error())(r.NotClear(ctx, c, "another"))
	}
	mine := whole(from(pilot))
	r.refused(t, ErrStale.Error())(r.Reword(ctx, r.at(pilot, first), Parts{"needed": mine["needed"]}))
	options, more, fewer, turned, renamed, best := mine["options"], mine["options"], mine["options"], mine["options"], mine["options"], mine["options"]
	more.Offered = append(more.Offered[:2:2], Option{Option: "new", Consequence: "c"})
	fewer.Offered = fewer.Offered[:1]
	turned.Offered = []Option{options.Offered[1], options.Offered[0]}
	renamed.Offered = []Option{options.Offered[0], {Option: "Wait", Consequence: "c"}}
	best.Recommendation.Option = "wait"
	costless := whole(planner)
	delete(costless, "cost")
	a, err = r.Ask(ctx, r.next(), "planner", problem("costless"), costless)
	for _, of := range []Item{i, r.item(t, a, err)} {
		for _, changed := range []Part{more, fewer, turned, renamed, best} {
			r.refused(t, ErrOption.Error())(r.Reword(ctx, r.at(pilot, of), Parts{"options": changed}))
		}
	}
	r.refused(t, ErrAuthor.Error())(r.Reword(ctx, r.at(pilot, i), whole(planner)))
	r.refused(t, ErrBlank.Error())(r.NotClear(ctx, r.at(owner, i), " "))
	r.refused(t, ErrBlank.Error())(r.Reword(ctx, r.at(pilot, i), Parts{}))
	// Raised again, it still says that the owner found it unclear.
	a, err = r.Ask(ctx, r.next(), "planner", p, whole(planner))
	i = r.item(t, a, err)
	want.Revision++
	equal(t, i, want)
	r.refused(t, ErrNoItem.Error())(r.Reword(ctx, r.at(pilot, Item{Kind: "policy", ID: i.ID, Revision: i.Revision}), Parts{"needed": mine["needed"]}))
	c := r.at(pilot, i)
	a, err = r.Reword(ctx, c, Parts{"needed": mine["needed"]})
	i = r.item(t, a, err)
	want.Revision, want.Unclear, want.Parts = 5, nil, whole(planner)
	want.Parts["needed"] = mine["needed"]
	equal(t, i, want)
	equal(t, r.event, "attention.reword1 attention_item.reworded")
	r.refused(t, publication.ErrConflict.Error())(r.Reword(ctx, c, Parts{"background": mine["background"]}))
	delete(mine, "background")
	a, err = r.Reword(ctx, r.at(pilot, i), mine)
	r.item(t, a, err)
	// Its author raises it again: the rewording stays, unless other options are offered. What its author leaves out goes.
	same := whole(planner)
	delete(same, "background")
	a, err = r.Ask(ctx, r.next(), "planner", p, same)
	equal(t, r.item(t, a, err).Parts, mine)
	equal(t, same["needed"], whole(planner)["needed"]) // the caller's own parts don't change
	other := whole(planner)
	other["options"].Offered[1].Option, other["cost"].Options[1].Option, p.Action = "stop", "stop", nil
	a, err = r.Ask(ctx, r.next(), "planner", p, other)
	for _, name := range []string{"needed", "what_happened", "why_it_matters"} {
		other[name] = mine[name]
	}
	equal(t, r.item(t, a, err).Parts, other)
	closed, err := r.Close(ctx, r.next(), "package", "it was confirmed")
	i = r.item(t, closed, err)
	for _, c := range []store.Command{r.at(pilot, i), r.by(pilot)} {
		r.refused(t, ErrNoItem.Error())(r.NotClear(ctx, c, "what?"))
		r.refused(t, ErrNoItem.Error())(r.Reword(ctx, c, mine))
	}
}

func TestADraftOutlivesTheNextRaise(t *testing.T) {
	r := begin(t)
	r.asked(t)
	raise := func(name, fact, words, answer string) Item {
		p := problem(name)
		p.Answer = answer
		a, err := r.Raise(ctx, r.next(), name, map[string]string{fact: words}, nil, p)
		return r.item(t, a, err)
	}
	draft := whole(from(pilot))
	for _, i := range []Item{raise("owner_gate", "decision", "1", "NEEDED"), raise("worker_result", "words", "1", "NEEDED")} {
		a, err := r.Reword(ctx, r.at(pilot, i), draft)
		i = r.item(t, a, err)
		equal(t, i.Parts, draft)
		equal(t, i.Missing(), []string(nil))
	}
	i := raise("owner_gate", "decision", "2", "NEEDED")
	_, _, latest, _ := write("owner_gate", map[string]string{"decision": "2"}, nil)
	want := whole(from(pilot))
	want["what_happened"] = latest["what_happened"]
	equal(t, i.Parts, want)
	_, _, latest, _ = write("worker_result", map[string]string{"words": "2"}, nil)
	equal(t, raise("worker_result", "words", "2", "NONE").Parts, Parts{"what_happened": latest["what_happened"], "why_it_matters": draft["why_it_matters"]})
	// Pilot's options lack the one that can be confirmed now, so they go, and the other words stay.
	p := problem("owner_gate")
	p.Action = action("release")
	a, err := r.Raise(ctx, r.next(), "owner_gate", map[string]string{"decision": "2"}, nil, p)
	delete(want, "options")
	delete(want, "cost")
	equal(t, r.item(t, a, err).Parts, want)
	// A sender's newer words replace the older ones, and only those.
	a, err = r.Observe(ctx, r.by(owner), problem("o"), whole(from(owner)))
	r.item(t, a, err)
	newer := draft["needed"]
	newer.Author, newer.Text = from(owner), "newer"
	a, err = r.Observe(ctx, r.by(owner), problem("o"), Parts{"needed": newer})
	want = whole(from(owner))
	want["needed"] = newer
	equal(t, r.item(t, a, err).Parts, want)
}

func TestEachSendersWordsStay(t *testing.T) {
	r := begin(t)
	a, err := r.Observe(ctx, r.by(owner), problem("o"), whole(from(owner)))
	first := r.item(t, a, err)
	a, err = r.NotClear(ctx, r.at(pilot, first), "what?")
	i, want := r.item(t, a, err), whole(from(owner))
	r.refused(t, ErrStale.Error())(r.Reword(ctx, r.at(pilot, first), Parts{"background": whole(from(pilot))["background"]}))
	c := r.at(pilot, i)
	a, err = r.Reword(ctx, c, Parts{"background": whole(from(pilot))["background"]})
	i, want["background"] = r.item(t, a, err), whole(from(pilot))["background"]
	equal(t, []any{i.Parts, i.Unclear}, []any{want, (*Unclear)(nil)})
	r.refused(t, publication.ErrConflict.Error())(r.Reword(ctx, c, Parts{"background": {Author: from(pilot), Text: "other words"}}))
	want["needed"] = Part{Author: from(owner), Text: "newer"}
	a, err = r.Observe(ctx, r.by(owner), problem("o"), Parts{"needed": want["needed"]})
	equal(t, r.item(t, a, err).Parts, want)
	// What happened is Factory's latest, also while Pilot's words about it are unclear.
	raise := func(found string) Item {
		a, err := r.Raise(ctx, r.next(), "factory_check", map[string]string{"found": found}, nil, problem("f"))
		return r.item(t, a, err)
	}
	a, err = r.Reword(ctx, r.at(pilot, raise("1")), Parts{"what_happened": whole(from(pilot))["what_happened"]})
	a, err = r.NotClear(ctx, r.at(owner, r.item(t, a, err)), "what?")
	r.item(t, a, err)
	i = raise("2")
	_, _, latest, _ := write("factory_check", map[string]string{"found": "2"}, nil)
	equal(t, []any{i.Parts, i.Unclear.Reply}, []any{latest, "what?"})
}

// Whatever Pilot wrote, a problem that comes back is recorded.
func TestWordsNeverStopARaise(t *testing.T) {
	r, draft, own := begin(t), whole(from(pilot)), whole(planner)
	r.asked(t)
	recommends := whole(planner)["options"]
	recommends.Recommendation.Option = "wait"
	costs := own["cost"]
	costs.Options = []Option{own["cost"].Options[1], own["cost"].Options[0]}
	for n, c := range []struct {
		first, reworded, again Parts
		action                 *Action
		want                   Parts // of the options and costs
	}{
		{nil, draft, nil, nil, draft},
		{nil, draft, nil, action("release"), nil},          // Pilot didn't draft that option
		{own, Parts{"cost": draft["cost"]}, nil, nil, nil}, // costs of nothing that is offered now
		{own, Parts{"cost": draft["cost"]}, own, nil, Parts{"options": own["options"], "cost": draft["cost"]}},                              // the same options
		{own, draft, Parts{"options": recommends}, nil, Parts{"options": recommends}},                                                       // the producer recommends another
		{nil, Parts{"options": draft["options"]}, Parts{"cost": costs}, nil, Parts{"cost": costs}},                                          // refused: these costs fit no options
		{nil, Parts{"options": draft["options"]}, Parts{"cost": own["cost"]}, nil, Parts{"options": draft["options"], "cost": own["cost"]}}, // and these do
	} {
		p := problem(fmt.Sprint(n))
		a, err := r.Ask(ctx, r.next(), "planner", p, c.first)
		a, err = r.Reword(ctx, r.at(pilot, r.item(t, a, err)), c.reworded)
		r.item(t, a, err)
		p.Action = c.action
		a, err = r.Ask(ctx, r.next(), "planner", p, c.again)
		if n == 5 { // what the raise itself brings has to agree
			if !errors.Is(err, ErrOption) {
				t.Error(a, err)
			}
			continue
		}
		got := r.item(t, a, err).Parts
		for _, name := range []string{"options", "cost"} {
			equal(t, got[name], c.want[name])
		}
	}
}

func TestOnlyAnObservationIsEndedByWhoeverSeesIt(t *testing.T) {
	r := begin(t)
	a, err := r.Ask(ctx, r.next(), "planner", problem("c"), nil)
	r.refused(t, ErrSource.Error())(r.End(ctx, r.at(owner, r.item(t, a, err)), "it ended"))
	a, err = r.Raise(ctx, r.next(), "factory_check", map[string]string{"found": "f"}, nil, problem("f"))
	r.refused(t, ErrSource.Error())(r.End(ctx, r.at(pilot, r.item(t, a, err)), "it ended"))
	a, err = r.Observe(ctx, r.by(pilot), problem("c"), nil)
	a, err = r.NotClear(ctx, r.at(owner, r.item(t, a, err)), "what?")
	want := r.item(t, a, err)
	c := r.at(owner, want)
	r.now = r.now.Add(time.Hour)
	a, err = r.End(ctx, c, "it ended")
	i := r.item(t, a, err)
	want.Revision, want.State, want.Closed = 3, "CLOSED", &Closed{r.now, "it ended"}
	equal(t, i, want)
	equal(t, r.event, "attention.close1 attention_item.closed")
	r.refused(t, ErrNoItem.Error())(r.End(ctx, r.at(pilot, i), "it ended"))
	r.refused(t, publication.ErrConflict.Error())(r.End(ctx, c, "another"))
	for n, by := range [][2]int{{owner, owner}, {owner, pilot}, {pilot, pilot}} { // who sends it, and who ends it
		a, err = r.Observe(ctx, r.by(by[0]), problem(fmt.Sprint(n)), nil)
		a, err = r.End(ctx, r.at(by[1], r.item(t, a, err)), "it ended")
		equal(t, r.item(t, a, err).State, "CLOSED")
	}
}

func TestAReplyIsReportedOncePublished(t *testing.T) {
	r := begin(t)
	a, err := r.Observe(ctx, r.by(pilot), problem("c"), whole(from(pilot)))
	i := r.item(t, a, err)
	reply := r.at(owner, i)
	i = unpublished(t, r, func(ctx context.Context) (publication.Answer, error) { return r.NotClear(ctx, reply, "what?") })
	equal(t, i.Unclear.Reply, "what?")
	reword := r.at(owner, i)
	i = unpublished(t, r, func(ctx context.Context) (publication.Answer, error) {
		return r.Reword(ctx, reword, Parts{"needed": whole(from(owner))["needed"]})
	})
	equal(t, i.Parts["needed"].Author, from(owner))
	end := r.at(owner, i)
	i = unpublished(t, r, func(ctx context.Context) (publication.Answer, error) { return r.End(ctx, end, "it ended") })
	equal(t, []any{i.State, i.Revision}, []any{"CLOSED", int64(4)})
}
