package attention

import (
	"context"
	"errors"
	"slices"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Words is what the owner or Pilot says about a question, or an observation of theirs. Every part of it is in the sender's name.
type Words struct {
	Item       string `json:"item,omitempty"`
	Revision   int64  `json:"revision,omitempty"` // that they read
	Reply      string `json:"reply,omitempty"`    // why it isn't clear, or why an observation ended
	Condition  string `json:"condition,omitempty"`
	Scope      []Ref  `json:"scope,omitempty"`
	Urgency    string `json:"urgency,omitempty"`
	NextAction string `json:"next_action,omitempty"`
	Answer     string `json:"answer,omitempty"`
	Parts      Parts  `json:"parts,omitempty"`
}

// ErrOperation is returned for what isn't said of a question.
var ErrOperation = errors.New("unknown operation")

// Refused says whether nothing was saved after err, and never will be.
func Refused(err error) bool {
	return errors.As(err, new(*jsonschema.ValidationError)) || slices.ContainsFunc([]error{ErrAuthor, ErrOption, ErrBlank, ErrSource, ErrNoItem, ErrStale, store.ErrReference, publication.ErrConflict},
		func(one error) bool { return errors.Is(err, one) })
}

// Say runs one command of c's actor about a question. It decides nothing.
func (d *Desk) Say(ctx context.Context, c store.Command, operation string, w Words) (publication.Answer, error) {
	c.Target = &store.Ref{Kind: "attention_item", ID: w.Item, Revision: w.Revision}
	for name, p := range w.Parts {
		if p.Author.Sender == (Ref{}) { // another's name is refused
			p.Author.Sender = sender(c).Sender
		}
		w.Parts[name] = p
	}
	switch operation {
	case "attention.not_clear":
		return d.NotClear(ctx, c, w.Reply)
	case "attention.reword":
		return d.Reword(ctx, c, w.Parts)
	case "attention.end":
		return d.End(ctx, c, w.Reply)
	case "attention.observe":
		c.Target = nil
		return d.Observe(ctx, c, Problem{Condition: w.Condition, Scope: w.Scope, Urgency: w.Urgency, NextAction: w.NextAction, Answer: w.Answer}, w.Parts)
	}
	return publication.Answer{}, ErrOperation
}
