package attention

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// Conditions tells the owner what PriFly itself found, for the parts of the program that only know a condition and what is true of it.
type Conditions struct {
	Desk      *Desk
	Published interface {
		Read(func(*store.View) error) error
	}
	Actor string // PriFly's own. A condition that doesn't end with a record's ID is about it
	Kinds []Kind // the first that fits counts

	mu   sync.Mutex
	each map[string]*told
}

// Kind is what conditions that begin alike have in common. One that no Kind names waits for the owner, so that nobody is
// told that nothing is asked while something waits.
type Kind struct {
	Begins   string
	Template string // factory_check, if it has no words of its own. It gets the fact "found"
	Settles  bool   // PriFly settles it by itself, and the owner only has to know
}

// told is what this run knows of a condition. Whoever holds its turn may look at it and change it.
type told struct {
	turn  chan struct{}
	known bool // the item has these facts for certain. After an outcome that isn't known it may get others later
	facts string
}

// take waits for the condition's turn, but not longer than ctx. So a condition that waits for the storage holds up no other.
func (c *Conditions) take(ctx context.Context, condition string) (*told, error) {
	if strings.TrimSpace(condition) == "" {
		return nil, fmt.Errorf("the condition: %w", ErrBlank)
	}
	c.mu.Lock()
	if c.each == nil {
		c.each = map[string]*told{}
	}
	t := c.each[condition]
	if t == nil {
		t = &told{turn: make(chan struct{}, 1)}
		c.each[condition] = t
	}
	c.mu.Unlock()
	select {
	case t.turn <- struct{}{}:
		return t, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// open says whether the condition has an open item that PriFly's own checks raised, and what the condition is about.
func (c *Conditions) open(ctx context.Context, condition string) (is bool, about Ref, err error) {
	about = Ref{Kind: "actor", ID: c.Actor}
	err = c.Published.Read(func(v *store.View) error {
		words := strings.Fields(condition)
		raw, found, err := v.Record(ctx, words[len(words)-1])
		if err == nil && found {
			about = Ref{}
			err = json.Unmarshal(raw, &about)
			about.Revision = 0
		}
		if err != nil {
			return err
		}
		var i Item
		if raw, is, err = v.Attention(ctx, condition); err == nil && is {
			err = json.Unmarshal(raw, &i)
		}
		is = is && i.Source == "FACTORY_CHECK"
		return err
	})
	return is, about, err
}

// Raise opens the condition's item, or changes the open one. The same facts change nothing, at most once more after a start.
func (c *Conditions) Raise(ctx context.Context, condition, facts string) error {
	t, err := c.take(ctx, condition)
	if err != nil {
		return err
	}
	defer func() { <-t.turn }()
	open, about, err := c.open(ctx, condition)
	if err != nil || open && t.known && t.facts == facts {
		return err
	}
	kind := Kind{}
	if i := slices.IndexFunc(c.Kinds, func(k Kind) bool { return strings.HasPrefix(condition, k.Begins) }); i >= 0 {
		kind = c.Kinds[i]
	}
	p := Problem{Condition: condition, Scope: []Ref{about}, Urgency: "BLOCKING", NextAction: "Read what PriFly found, and answer it.", Answer: "NEEDED"}
	if kind.Settles {
		p.NextAction, p.Answer = "Nothing. PriFly goes on by itself once this is over.", "NONE"
	}
	err = published(c.Desk.Raise(ctx, c.command(condition), cmp.Or(kind.Template, "factory_check"), map[string]string{"found": facts}, nil, p))
	t.known, t.facts = err == nil, facts
	return err
}

// End closes the condition's open item, if PriFly's own checks raised it.
func (c *Conditions) End(ctx context.Context, condition string) error {
	t, err := c.take(ctx, condition)
	if err != nil {
		return err
	}
	defer func() { <-t.turn }()
	open, _, err := c.open(ctx, condition)
	if err == nil && open {
		t.known = false
		err = published(c.Desk.Close(ctx, c.command(condition), condition, "It isn't so any more."))
	}
	return err
}

// Open lists the conditions with an open item that PriFly's own checks raised.
func (c *Conditions) Open(ctx context.Context) (all []string, err error) {
	err = c.Published.Read(func(v *store.View) error {
		for after := ""; ; {
			items, err := v.List(ctx, "attention_item", "OPEN", after, 100)
			if err != nil || len(items) == 0 {
				return err
			}
			for _, raw := range items {
				var i Item
				if err := json.Unmarshal(raw, &i); err != nil {
					return err
				}
				after = i.ID
				if i.Source == "FACTORY_CHECK" {
					all = append(all, i.Condition)
				}
			}
		}
	})
	return all, err
}

func (c *Conditions) command(about string) store.Command {
	return store.Command{ID: newID("cmd"), Actor: c.Actor, Correlation: about}
}

func published(a publication.Answer, err error) error {
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("the owner's item isn't published: %v", a.Disposition)
	}
	return err
}
