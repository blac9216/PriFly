//go:build linux

package correction

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/store"
)

// base is the commit of the target branch that a step's work is compared with. A first attempt and a Rebaser have it from the
// step, whoever goes on from a candidate from that, also if Factory joined it, and everybody else from the attempt before.
func base(ctx context.Context, v *store.View, s Step) (string, error) {
	is, err := cmp.Or(s.Target, s.Of.Base), error(nil)
	if is == "" && s.Pattern != "" {
		var before map[string]any
		before, err = candidate.Record(ctx, v, s.Pattern)
		is, _ = before["base"].(string)
	}
	if err == nil && is == "" {
		err = fmt.Errorf("%s: %w: the commit that its work begins on", s.Item, candidate.ErrInputs)
	}
	return is, err
}

// Given is what an attempt was given to work on.
type Given struct {
	Item                   string // whose folder it has. A Reviewer has a view of its own
	gittransport.Candidate        // its Base, Before and Paths are what the result is compared with
	From                   string // the commit that its folder is made from
}

// GivenTo reads it from saved records alone.
func GivenTo(ctx context.Context, v *store.View, attempt string) (g Given, err error) {
	raw, _, err := v.Record(ctx, attempt)
	if err != nil {
		return g, err
	}
	var a struct {
		Base   string
		Item   store.Ref `json:"work_item"`
		Inputs []store.Ref
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return g, fmt.Errorf("%q: %w", attempt, err)
	} else if a.Base == "" {
		return g, fmt.Errorf("%s: %w: the commit that its work began on", attempt, candidate.ErrInputs)
	}
	g.Item, g.Base, g.From = a.Item.ID, a.Base, a.Base
	for _, in := range a.Inputs {
		if in.Kind == "candidate" {
			rec, err := candidate.Record(ctx, v, in.ID)
			if err != nil {
				return g, err
			}
			if g.Before, _ = rec["commit"].(string); g.Before == "" {
				return g, fmt.Errorf("%s goes on from %s: %w: its commit", attempt, in.ID, candidate.ErrInputs)
			}
			g.From = g.Before
		}
	}
	item, err := candidate.Record(ctx, v, g.Item)
	if err != nil {
		return g, err
	}
	envelope, _ := item["implementation_envelope"].(map[string]any)
	n, _ := envelope["revision"].(json.Number)
	revision, _ := n.Int64()
	raw, err = v.Revision(ctx, store.Ref{ID: candidate.ID(envelope), Revision: revision})
	if err != nil {
		return g, fmt.Errorf("the files that %s may change: %w", g.Item, err)
	}
	var may struct{ Paths []string } // its base is the plan's
	err = json.Unmarshal(raw, &may)
	g.Paths = may.Paths
	return g, err
}
