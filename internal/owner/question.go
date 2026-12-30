package owner

import (
	"context"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/held"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// Words is what the owner says about a question, or an observation of theirs. Every part of it is in their own name.
type Words struct {
	Item       string          `json:"item,omitempty"`
	Revision   int64           `json:"revision,omitempty"` // that they read
	Reply      string          `json:"reply,omitempty"`    // why it isn't clear, or why an observation ended
	Condition  string          `json:"condition,omitempty"`
	Scope      []attention.Ref `json:"scope,omitempty"`
	Urgency    string          `json:"urgency,omitempty"`
	NextAction string          `json:"next_action,omitempty"`
	Answer     string          `json:"answer,omitempty"`
	Parts      attention.Parts `json:"parts,omitempty"`
}

// refusals are the errors after which nothing is saved, and never will be.
var refusals = []error{attention.ErrAuthor, attention.ErrOption, attention.ErrBlank, attention.ErrSource, attention.ErrNoItem, attention.ErrStale, store.ErrReference, held.ErrNotWaiting}

// say runs one command of the owner's about a question.
func (s *Server) say(ctx context.Context, c store.Command, r Request) (a publication.Answer, err error) {
	w := r.Question
	if w == nil {
		return a, launcher.Final("unknown operation")
	}
	c.Target = &store.Ref{Kind: "attention_item", ID: w.Item, Revision: w.Revision}
	for name, p := range w.Parts {
		if p.Author.Sender == (attention.Ref{}) { // another's name is refused
			p.Author.Sender = attention.Ref{Kind: "actor", ID: s.Actor}
		}
		w.Parts[name] = p
	}
	switch r.Operation {
	case "attention.not_clear":
		return s.Desk.NotClear(ctx, c, w.Reply)
	case "attention.reword":
		return s.Desk.Reword(ctx, c, w.Parts)
	case "attention.end":
		return s.Desk.End(ctx, c, w.Reply)
	case "attention.allow":
		return s.Held.Allow(ctx, c)
	case "attention.observe":
		c.Target = nil
		return s.Desk.Observe(ctx, c, attention.Problem{Condition: w.Condition, Scope: w.Scope, Urgency: w.Urgency, NextAction: w.NextAction, Answer: w.Answer}, w.Parts)
	}
	return a, launcher.Final("unknown operation")
}
