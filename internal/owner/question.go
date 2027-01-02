package owner

import (
	"context"

	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// say runs one command of the owner's about a question.
func (s *Server) say(ctx context.Context, c store.Command, r Request) (publication.Answer, error) {
	w := r.Question
	if w == nil {
		return publication.Answer{}, launcher.Final("unknown operation")
	}
	if r.Operation == "attention.allow" {
		c.Target = &store.Ref{Kind: "attention_item", ID: w.Item, Revision: w.Revision}
		return s.Held.Allow(ctx, c)
	}
	return s.Desk.Say(ctx, c, r.Operation, *w)
}
