package saved

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// BlockType is the command type that opens a Work Item's blocker, for the lane.
const BlockType = "work_item.block"

// Stuck holds back the work that a Worker reported as blocked. Everything that it does follows from what is published, so a restart
// at any moment loses nothing and repeats nothing.
type Stuck struct {
	*Keeper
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
		return err
	})
	for _, step := range steps {
		err = errors.Join(err, step())
	}
	return err
}

// block opens the blocker for an attempt that ended without a completed result, after it reported one or more.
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

// longest is how many characters of one report a Work Item's blocker shows. The report has all of them.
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
