package attention

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// Ask raises a reviewed package's own question. Only Factory's step that raises it may call this, with the producer
// that Factory saved for that exact package.
func (d *Desk) Ask(ctx context.Context, c store.Command, producer string, p Problem, parts Parts) (publication.Answer, error) {
	return d.send(ctx, c, "OWNER_GATE", Author{Producer: producer}, p, parts)
}

// observed stands before the condition of everything that somebody noticed, and no other item's condition may start with
// it, so that nobody can take the place of an item of Factory's.
const observed = "observed: "

// Observe records what the owner or Pilot noticed, under the name of c's authenticated actor. If the other one has the
// condition open, that is refused: they can reword it, or end it. Nothing in it can be confirmed.
func (d *Desk) Observe(ctx context.Context, c store.Command, p Problem, parts Parts) (publication.Answer, error) {
	if strings.TrimSpace(p.Condition) == "" {
		return publication.Answer{}, ErrBlank
	}
	if p.Action != nil {
		return publication.Answer{}, ErrOption
	}
	p.Condition = observed + p.Condition
	return d.send(ctx, c, "OBSERVATION", sender(c), p, parts)
}

func (d *Desk) send(ctx context.Context, c store.Command, source string, by Author, p Problem, parts Parts) (publication.Answer, error) {
	if err := signed(parts, by); err != nil {
		return publication.Answer{}, err
	} else if parts == nil {
		parts = Parts{}
	}
	return d.raise(ctx, c, p, []any{source, by, parts}, func() (string, Author, Parts, error) { return source, by, parts, nil })
}

func sender(c store.Command) Author { return Author{Sender: Ref{Kind: "actor", ID: c.Actor}} }

// signed refuses parts that name nobody, or anybody but by.
func signed(parts Parts, by Author) error {
	if by == (Author{}) {
		return ErrAuthor
	}
	for name, p := range parts {
		if p.Author != by {
			return fmt.Errorf("%s: %w", name, ErrAuthor)
		}
	}
	return nil
}

func names(options []Option) (out []string) {
	for _, o := range options {
		out = append(out, o.Option)
	}
	return out
}

// agree refuses options that are offered twice, a recommendation or a package of one that isn't offered, and a cost
// that isn't of each option in turn.
func (i Item) agree() error {
	part, written := i.Parts["options"]
	offered := names(part.Offered)
	for n, o := range offered {
		if slices.Contains(offered[:n], o) {
			return ErrOption
		}
	}
	if cost, priced := i.Parts["cost"]; priced && !slices.Equal(names(cost.Options), offered) ||
		written && (!slices.Contains(offered, part.Recommendation.Option) || i.OwnerAction != nil && !slices.Contains(offered, i.OwnerAction.Option)) {
		return ErrOption
	}
	return nil
}
