package attention

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// ErrStale is returned for a rewording of a revision that isn't the current one.
var ErrStale = errors.New("the item has changed since")

// NotClear records the reply of c's actor that c's target, the revision they read, isn't clear. It is no answer: the
// item stays open and keeps its age.
func (d *Desk) NotClear(ctx context.Context, c store.Command, reply string) (publication.Answer, error) {
	return d.submit(ctx, c, NotClearType, []any{reply}, func(v *store.View) (Item, string, error) {
		i, err := target(ctx, v, c)
		i.Unclear = &Unclear{sender(c).Sender, d.Now().UTC(), reply}
		return i, "attention_item.not_clear", err
	})
}

// Reword puts the parts that c's actor wrote in place of the same parts of c's target, which must be the current
// revision, or adds them if they are missing. It can't change which options there are, or which one is recommended.
func (d *Desk) Reword(ctx context.Context, c store.Command, parts Parts) (publication.Answer, error) {
	if len(parts) == 0 {
		return publication.Answer{}, ErrBlank
	}
	if err := signed(parts, sender(c)); err != nil {
		return publication.Answer{}, err
	}
	return d.submit(ctx, c, RewordType, []any{parts}, func(v *store.View) (Item, string, error) {
		i, err := current(ctx, v, c)
		if err != nil {
			return i, "", err
		}
		is, was := parts["options"], i.Parts["options"]
		if is.Offered != nil && was.Offered != nil && (!slices.Equal(names(is.Offered), names(was.Offered)) || is.Recommendation.Option != was.Recommendation.Option) {
			return i, "", fmt.Errorf("a rewording changes them: %w", ErrOption)
		}
		maps.Copy(i.Parts, parts)
		i.Unclear = nil
		return i, "attention_item.reworded", nil
	})
}

// End closes the observation that c's target is, as c's actor sees that it has ended. Factory sees that of every other
// item itself.
func (d *Desk) End(ctx context.Context, c store.Command, reason string) (publication.Answer, error) {
	return d.submit(ctx, c, CloseType, []any{reason}, func(v *store.View) (Item, string, error) {
		i, err := target(ctx, v, c)
		if err == nil && i.Source != "OBSERVATION" {
			err = ErrSource
		}
		i.State, i.Closed = "CLOSED", &Closed{d.Now().UTC(), reason}
		return i, "attention_item.closed", err
	})
}

// Answer closes the item that c's target is, if that is still the revision that the owner read.
func (d *Desk) Answer(ctx context.Context, c store.Command, reason string) (publication.Answer, error) {
	return d.submit(ctx, c, CloseType, []any{reason}, func(v *store.View) (Item, string, error) {
		i, err := current(ctx, v, c)
		i.State, i.Closed = "CLOSED", &Closed{d.Now().UTC(), reason}
		return i, "attention_item.closed", err
	})
}

// current is target, if c names its revision too.
func current(ctx context.Context, v *store.View, c store.Command) (Item, error) {
	i, err := target(ctx, v, c)
	if err == nil && i.Revision != c.Target.Revision {
		err = ErrStale
	}
	return i, err
}

// target is the open item that c is aimed at, as it is now.
func target(ctx context.Context, v *store.View, c store.Command) (Item, error) {
	if c.Target == nil || c.Target.Kind != "attention_item" {
		return Item{}, ErrNoItem
	}
	return Open(v.Record(ctx, c.Target.ID))
}

// keep puts now in place of the item's parts, as by raises it again. What the owner or Pilot wrote stays, unless they
// send it anew or nothing is asked any more, but what happened is always Factory's template's. Their options and costs go
// if by offers or recommends another option, or if they don't fit what is raised: no wording may stop a problem from
// being recorded.
func (i *Item) keep(now Parts, by Author) {
	was, is := i.Parts["options"], now["options"]
	other := is.Offered != nil && (!slices.Equal(names(is.Offered), names(was.Offered)) || is.Recommendation.Option != was.Recommendation.Option)
	all := maps.Clone(now)
	for _, l := range layout {
		p, written := i.Parts[l.name]
		_, brought := now[l.name]
		newer := brought && (by.Sender != Ref{} || by.Template != "" && l.name == "what_happened")
		gone := l.question && i.Answer == "NONE" || other && (l.name == "options" || l.name == "cost")
		if written && p.Author.Sender != (Ref{}) && !newer && !gone {
			all[l.name] = p
		}
	}
	if i.Parts = all; i.agree() != nil {
		for _, name := range []string{"options", "cost"} {
			if delete(all, name); now[name].Author != (Author{}) {
				all[name] = now[name]
			}
		}
	}
}
