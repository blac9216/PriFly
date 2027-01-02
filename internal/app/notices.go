//go:build linux

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// How the conditions of the owner's items begin. The rest says which one it is.
const (
	unclear = "the provider's outcome of "
	stopped = "PriFly stopped "
)

// changes says in words what a kind of change does.
var changes = map[string]string{gittransport.Branches.Name: " (it publishes a branch)"}

// look asks what became of all that may have been sent. The owner has one open item for each that is still unknown then,
// until its outcome is known.
func (d *Deliveries) look(ctx context.Context) error {
	err := d.Broker.Reconcile(ctx)
	open, e := d.Broker.Open(ctx)
	for _, o := range open {
		if o.Step == providerops.Unknown {
			err = errors.Join(err, d.raise(ctx, unclear+o.ID, "provider_outcome", map[string]string{"change": o.Profile.Name + changes[o.Profile.Name],
				"target": o.Target, "why": o.Unknown, "place": o.Conflict}, []providerops.Obligation{o}, "Look there whether it was carried out."))
		}
	}
	over := map[string]string{}
	err = errors.Join(err, e, d.Broker.Published.Read(func(v *store.View) error {
		return each(ctx, v, "OPEN", func(i attention.Item) error {
			id, is := strings.CutPrefix(i.Condition, unclear)
			if !is {
				return nil
			}
			now, err := providerops.Record(ctx, v, id)
			if err == nil && now.Step != providerops.Unknown {
				over[i.Condition] = now.Evidence
			}
			return err
		})
	}))
	for condition, evidence := range over {
		err = errors.Join(err, d.end(ctx, condition, "The outcome is known: "+evidence))
	}
	return err
}

// each gives do every item of the owner's in a state.
func each(ctx context.Context, v *store.View, state string, do func(attention.Item) error) error {
	for after := ""; ; {
		items, err := v.List(ctx, "attention_item", state, after, 100)
		if err != nil || len(items) == 0 {
			return err
		}
		for _, raw := range items {
			var i attention.Item
			if err := json.Unmarshal(raw, &i); err != nil {
				return err
			} else if err := do(i); err != nil {
				return err
			}
			after = i.ID
		}
	}
}

// stop says why nothing more is sent for a Work Item's result in a conflict scope, and tells the owner.
func (d *Deliveries) stop(ctx context.Context, item, scope string, failed []providerops.Obligation) error {
	why := ""
	for _, o := range failed {
		why += "\n- " + o.Evidence
	}
	return errors.Join(fmt.Errorf("%w:%s", ErrStopped, why),
		d.raise(ctx, stopping(item, scope), "provider_stopped", map[string]string{"item": item, "place": scope, "why": why}, failed, "Put right what the reasons name."))
}

func stopping(item, scope string) string { return stopped + item + " at " + scope }

// raise opens a condition's item, or changes the open one. What this run has told already changes nothing.
func (d *Deliveries) raise(ctx context.Context, condition, template string, facts map[string]string, about []providerops.Obligation, next string) error {
	var scope, evidence []attention.Ref
	for _, o := range about {
		scope = append(scope, attention.Ref{Kind: o.Kind, ID: o.ID})
		evidence = append(evidence, attention.Ref{Kind: o.Kind, ID: o.ID, Revision: o.Revision})
	}
	words := fmt.Sprint(facts, evidence)
	is, err := d.open(ctx, condition)
	if was, _ := d.told.Load(condition); err != nil || is && was == words {
		return err
	}
	err = answered(d.Desk.Raise(ctx, d.command(condition), template, facts, evidence, attention.Problem{Condition: condition, Scope: scope, Urgency: "BLOCKING", NextAction: next, Answer: "NONE"}))
	if err == nil {
		d.told.Store(condition, words)
	}
	return err
}

// end closes the open item of a condition, if there is one.
func (d *Deliveries) end(ctx context.Context, condition, why string) error {
	if is, err := d.open(ctx, condition); err != nil || !is {
		return err
	}
	return answered(d.Desk.Close(ctx, d.command(condition), condition, why))
}

func (d *Deliveries) open(ctx context.Context, condition string) (is bool, err error) {
	err = d.Broker.Published.Read(func(v *store.View) (err error) { _, is, err = v.Attention(ctx, condition); return err })
	return is, err
}

// command is one of PriFly's own.
func (d *Deliveries) command(about string) store.Command {
	var id [16]byte
	rand.Read(id[:])
	return store.Command{ID: "cmd_" + hex.EncodeToString(id[:]), Actor: d.Broker.Actor, Correlation: about}
}

func answered(a publication.Answer, err error) error {
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("the owner's item is not published: %v", a.Disposition)
	}
	return err
}
