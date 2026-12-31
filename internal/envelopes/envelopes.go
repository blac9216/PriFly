//go:build linux

// Package envelopes says what a Work Item may still spend on attempts, and refuses an attempt that
// would pass it. Nothing keeps a count: each answer is made from the saved attempts, so no restart can set it back.
package envelopes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/correction"
	"github.com/blac9216/PriFly/internal/store"
)

// runMinutes is the longest that an attempt for a Validation Run may take (P9). How many a target may have is validation's.
const runMinutes = 30

// Book answers from what is published.
type Book struct {
	// Exact reads one revision of a record, as store.View.Revision does, and says whether there is one.
	Exact func(ctx context.Context, v *store.View, r store.Ref) (raw []byte, found bool, err error)
}

// Spent is what attempts took, or may take.
type Spent struct {
	Attempts int64 `json:"attempts"`
	Minutes  int64 `json:"worker_minutes"`
}

func (s Spent) plus(o Spent) Spent { return Spent{s.Attempts + o.Attempts, s.Minutes + o.Minutes} }

// over says what of s passes most, or "".
func (s Spent) over(most Spent) string {
	switch {
	case s.Attempts > most.Attempts:
		return "attempts"
	case s.Minutes > most.Minutes:
		return "minutes"
	}
	return ""
}

// Exhausted refuses an attempt: its Work Item has too little left. It is no failure, but an
// ErrNotYet, and only the owner can give more.
type Exhausted struct {
	Of                 string // whose limit it is: the Work Item's ID
	What               string // "attempts" or "minutes"
	Spent, Takes, Most Spent
}

func (e *Exhausted) Unwrap() error { return candidate.ErrNotYet }

func (e *Exhausted) Error() string {
	return fmt.Sprintf("%s has too few %s left. Spent: %d of %d attempts, and %d of %d minutes. The next attempt takes 1 attempt and up to %d minutes",
		e.Of, e.What, e.Spent.Attempts, e.Most.Attempts, e.Spent.Minutes, e.Most.Minutes, e.Takes.Minutes)
}

type envelope struct {
	Bounds struct {
		Spent
		Each int64 `json:"attempt_minutes"`
	}
}

type attempt struct {
	store.Ref
	Item   *store.Ref `json:"work_item"`
	State  string
	Role   string
	Result string `json:"terminal_result"`
	Job    string `json:"job_contract"`
	Inputs []store.Ref
}

// envelope is a Work Item's own.
func (b Book) envelope(ctx context.Context, v *store.View, item string) (e envelope, err error) {
	rec, err := candidate.Record(ctx, v, item)
	if err != nil {
		return e, err
	}
	raw, err := json.Marshal(rec["execution_envelope"])
	var at store.Ref
	if err = errors.Join(err, json.Unmarshal(raw, &at)); err != nil {
		return e, err
	}
	return e, b.exact(ctx, v, at, &e)
}

func (b Book) exact(ctx context.Context, v *store.View, r store.Ref, to any) error {
	raw, found, err := b.Exact(ctx, v, r)
	if err == nil && !found {
		err = fmt.Errorf("%s is not published, so nobody knows its limits", r.ID)
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, to)
}

// spent is what an attempt took. One that was never claimed never ran. While it isn't known how long it ran, that is all
// that it may take.
func (b Book) spent(ctx context.Context, v *store.View, a attempt) (s Spent, err error) {
	raw, claimed, err := v.Launch(ctx, a.ID)
	if err != nil || !claimed && a.State == "TERMINATED" {
		return s, err
	}
	var ran struct {
		Started time.Time
		Exit    json.RawMessage
	}
	var exit struct{ Finished time.Time }
	if claimed {
		if err := json.Unmarshal(raw, &ran); err != nil {
			return s, err
		}
		_ = json.Unmarshal(ran.Exit, &exit) // or it is gone, and nobody saw when
	}
	if exit.Finished.After(ran.Started) {
		return Spent{1, int64((exit.Finished.Sub(ran.Started) + time.Minute - 1) / time.Minute)}, nil
	}
	if a.Item == nil {
		return Spent{1, runMinutes}, nil
	}
	e, err := b.envelope(ctx, v, a.Item.ID)
	return Spent{1, e.Bounds.Each}, err
}

// attempts is the bytes of every Worker Attempt of a Work Item.
func attempts(ctx context.Context, v *store.View, item string) ([][]byte, error) {
	all, err := v.Attempts(ctx, item)
	for i, id := range all {
		raw, _, e := v.Record(ctx, string(id))
		all[i], err = raw, errors.Join(err, e)
	}
	return all, err
}

func (b Book) sum(ctx context.Context, v *store.View, raw [][]byte, err error) (s Spent, _ error) {
	for _, one := range raw {
		var a attempt
		err = errors.Join(err, json.Unmarshal(one, &a))
		took, e := b.spent(ctx, v, a)
		s, err = s.plus(took), errors.Join(err, e)
	}
	return s, err
}

// Afford refuses the attempt that step asks for if it could pass a limit. It is correction.Starter's.
func (b Book) Afford(ctx context.Context, v *store.View, _ *store.Write, _ string, step correction.Step) error {
	return b.Item(ctx, v, step.Item)
}

// Item refuses an attempt for a Work Item, if it could pass the item's own limits.
func (b Book) Item(ctx context.Context, v *store.View, item string) error {
	e, err := b.envelope(ctx, v, item)
	if err != nil {
		return err
	}
	raw, err := attempts(ctx, v, item)
	spent, err := b.sum(ctx, v, raw, err)
	if err != nil {
		return err
	}
	x := &Exhausted{Of: item, Spent: spent, Takes: Spent{1, e.Bounds.Each}, Most: e.Bounds.Spent}
	if x.What = spent.plus(x.Takes).over(x.Most); x.What != "" {
		return x
	}
	return nil
}
