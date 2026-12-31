//go:build linux

// Package conversation keeps the exchange about a Work Item: what each review said. What was answered, and how it was
// integrated, come later. Each step is one record, and its text is made from what the step is about.
package conversation

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/blac9216/PriFly/internal/store"
)

// Entry is one step of the exchange. It never changes.
type Entry struct {
	store.Ref
	Item           store.Ref `json:"work_item"`
	Entry          string    // what kind of step it is
	Round          int64     // the review that it is, or that it follows
	Source         store.Ref // what it is about
	Predecessor    store.Ref // the step before it, if there is one
	Before, Commit string    // the commit of the step before, if that was another one, and its own
	Author         struct {
		Role    string
		Attempt store.Ref
	}
	Findings, Evidence []store.Ref
	Renderer           int64    // the version of what makes its text
	Destinations       []string // where it is shown
}

// Entries is the exchange about a Work Item, in order.
func Entries(ctx context.Context, v *store.View, item string) ([]Entry, error) {
	all, err := v.Conversation(ctx, item)
	out := make([]Entry, len(all))
	for i, raw := range all {
		err = errors.Join(err, json.Unmarshal(raw, &out[i]))
	}
	return out, err
}
