package saved

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// The command types of a Work Item's blockers, for the lane.
const (
	BlockType   = "work_item.block"
	UnblockType = "work_item.unblock"
)

// Stuck puts what stops the work in front of the owner. Everything that it does follows from what is published, so a restart
// at any moment loses nothing and repeats nothing.
type Stuck struct {
	*Keeper
	Desk *attention.Desk
	// Released is the sequence at which the owner's last execution release that proposes the Work Item was saved, or 0.
	Released func(ctx context.Context, v *store.View, item string) (int64, error)
}

// blocker is work_item_blocker.1.json, as far as this needs it.
type blocker struct {
	ID         string
	Revision   int64
	WorkItem   ref `json:"work_item"`
	Reason     string
	Clears     string `json:"clear_condition"`
	Provenance struct {
		Sequence int64 `json:"application_sequence"`
	}
}

// errDone says that a step was taken since it was planned.
var errDone = errors.New("it is done already")

// Look takes each step that is due, one command each, and goes on after one that fails. Whoever runs the controller calls it
// again and again.
func (s *Stuck) Look(ctx context.Context) error {
	var steps []func() error
	err := s.Published.Read(func(v *store.View) error {
		ended, err := v.EndedBlocked(ctx)
		for _, id := range ended {
			steps = append(steps, func() error { return s.block(ctx, string(id)) })
		}
		raw, err2 := v.OpenedByWorkers(ctx)
		for _, one := range raw {
			next, bad := s.next(ctx, v, one)
			steps, err = append(steps, next...), errors.Join(err, bad) // the others go on
		}
		over, err3 := v.StuckOver(ctx)
		later, err4 := v.Later(ctx)
		for _, pair := range later {
			condition, attempt, _ := bytes.Cut(pair, []byte(" "))
			done, bad := completed(ctx, v, string(attempt))
			if err = errors.Join(err, bad); done && !slices.ContainsFunc(over, func(one []byte) bool { return bytes.Equal(one, condition) }) {
				over = append(over, condition)
			}
		}
		for _, condition := range over {
			steps = append(steps, func() error { return s.close(ctx, string(condition), "It no longer stops the work.") })
		}
		return errors.Join(err, err2, err3, err4)
	})
	for _, step := range steps {
		err = errors.Join(err, step())
	}
	return err
}

// next is what an active blocker needs: an item for the owner once, and its end when the owner released a newer plan. If that
// plan divides the Work Item, only the question ends. The blocker stays, because the pieces do its work. What can't be read of
// the plans counts as no plan, so the owner is asked all the same.
func (s *Stuck) next(ctx context.Context, v *store.View, raw []byte) (steps []func() error, err error) {
	var b blocker
	if err := whole(raw, nil, &b); err != nil {
		return nil, err
	}
	condition := "work_item_blocker/" + b.ID
	at, err := s.Released(ctx, v, b.WorkItem.ID)
	pieces, err2 := v.Pieces(ctx, b.WorkItem.ID)
	divided := false
	for _, piece := range pieces {
		of, err := s.Released(ctx, v, string(piece))
		err2, divided = errors.Join(err2, err), divided || of > b.Provenance.Sequence
	}
	raised, open, err3 := v.Raised(ctx, condition)
	switch {
	case at > b.Provenance.Sequence:
		steps = append(steps, func() error { return s.unblock(ctx, b.ID) })
	case divided && open:
		steps = append(steps, func() error { return s.close(ctx, condition, "A newer released plan divides this work.") })
	case !raised && !divided:
		steps = append(steps, func() error {
			return s.raise(ctx, condition, attempts.Ref{Kind: "work_item", ID: b.WorkItem.ID}, attention.Ref{Kind: "work_item_blocker", ID: b.ID, Revision: b.Revision}, b.Reason, b.Clears)
		})
	}
	return steps, errors.Join(err, err2, err3)
}

// block opens the blocker for an attempt that ended without a completed result, after it reported one or more. An attempt with
// no Work Item has no blocker, so its item names what it worked on.
func (s *Stuck) block(ctx context.Context, attempt string) error {
	var a looked
	var said string
	var done bool
	if err := s.Published.Read(func(v *store.View) (err error) {
		if done, err = completed(ctx, v, attempt); done || err != nil {
			return err
		}
		var err2 error
		a, err = look(ctx, v, attempt)
		said, err2 = words(ctx, v, attempt)
		return errors.Join(err, err2)
	}); done || err != nil {
		return err
	} else if a.WorkItem.ID == "" {
		return s.raise(ctx, "worker_attempt/"+attempt, a.Subject, attention.Ref{Kind: "worker_attempt", ID: attempt, Revision: a.Revision}, said, "A later attempt on the same subject that completes its work.")
	}
	c := s.command(BlockType, attempt)
	c.Attempt, c.Route = attempt, a.Route.ID
	return s.submit(ctx, c, func(v *store.View) (store.Write, error) {
		if due, err := v.EndedBlocked(ctx); err != nil || !slices.ContainsFunc(due, func(id []byte) bool { return string(id) == attempt }) {
			return store.Write{}, errors.Join(err, errDone)
		}
		return written(nil, change{"work_item_blocker.opened", map[string]any{"kind": "work_item_blocker", "schema_version": 1, "id": "", "revision": 1,
			"work_item": a.WorkItem, "state": "ACTIVE", "reason": said, "clear_condition": "A newer released plan that proposes or divides the Work Item."}})
	})
}

// completed says whether an attempt that ended has a result that its Worker calls completed. One that can't be read isn't.
func completed(ctx context.Context, v *store.View, attempt string) (bool, error) {
	r, _, _, err := load(ctx, v, attempt)
	if err != nil || r.Result == nil {
		return false, err
	}
	var m attempts.Message
	raw, err := v.Body(ctx, r.Result.Digest)
	return err == nil && json.Unmarshal(raw, &m) == nil && m.Status == "completed", err
}

func (s *Stuck) unblock(ctx context.Context, id string) error {
	return s.submit(ctx, s.command(UnblockType, id), func(v *store.View) (store.Write, error) {
		b, err := next(ctx, v, id)
		if err != nil || b["state"] != "ACTIVE" {
			return store.Write{}, errors.Join(err, errDone)
		}
		b["state"] = "CLEARED"
		return written(nil, change{"work_item_blocker.cleared", b})
	})
}

func (s *Stuck) raise(ctx context.Context, condition string, subject attempts.Ref, shows attention.Ref, reason, clears string) error {
	return answered(s.Desk.Raise(ctx, s.command("", ""), "work_stopped", map[string]string{"reason": reason, "clears": clears}, []attention.Ref{shows}, attention.Problem{Condition: condition,
		Scope: []attention.Ref{{Kind: subject.Kind, ID: subject.ID, Revision: subject.Revision}}, Urgency: "BLOCKING", NextAction: "Say how this work can go on.", Answer: "NEEDED"}))
}

func (s *Stuck) close(ctx context.Context, condition, reason string) error {
	return answered(s.Desk.Close(ctx, s.command("", ""), condition, reason))
}

func (s *Stuck) command(kind, about string) store.Command {
	return store.Command{ID: newID("cmd"), Type: kind, TypeVersion: 1, Actor: s.Actor, Correlation: "stuck work", RequestDigest: digest(kind, about)}
}

func (s *Stuck) submit(ctx context.Context, c store.Command, decide func(*store.View) (store.Write, error)) error {
	if err := answered(s.Lane.Submit(ctx, c, decide)); !errors.Is(err, errDone) {
		return err
	}
	return nil
}

// answered is an error unless the step is published. If it is saved, the next look finds nothing left to do.
func answered(a publication.Answer, err error) error {
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("a step for stuck work is %s", a.Disposition)
	}
	return err
}

// longest is how many characters of one report the owner's item shows. The report has all of them.
const longest = 2000

// words is what an attempt's blockers say, each quoted, because it is a Worker's text and no fact.
func words(ctx context.Context, v *store.View, attempt string) (string, error) {
	raw, err := v.Stopped(ctx, attempt)
	said := []string{}
	for _, one := range raw {
		var m attempts.Message
		if err = errors.Join(err, json.Unmarshal(one, &m)); err != nil {
			return "", err
		}
		r, bad := results.ParseReport(m)
		b, ok := r.(results.Blocker)
		if bad != nil || !ok {
			return "", errors.Join(errors.New("a saved blocker can't be read"), bad)
		}
		text := b.Blocked
		for _, c := range b.Causes {
			text += fmt.Sprintf(" [%s %s: %s, revision %s]", c.Sort, c.Problem, c.Source.Name, c.Source.Revision)
		}
		if cut := []rune(text); len(cut) > longest {
			text = string(cut[:longest]) + " ..."
		}
		said = append(said, fmt.Sprintf("%q", text))
	}
	return "A Worker stopped and said, in its own words: " + strings.Join(said, "; and then: "), err
}
