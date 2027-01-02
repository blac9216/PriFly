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
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/github"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// Accepted is a candidate whose result was accepted.
type Accepted struct {
	Item   string    // the Work Item
	Source store.Ref // the record that says so
	Tree   string    // where the commit is, or "" if PriFly made it in its own copy
	gittransport.Candidate
	Target      string // the branch that it is for
	Title, Text string // of its pull request
}

// Why something isn't at the provider.
var (
	ErrWaits   = errors.New("an earlier change has no known outcome yet") // asking again later may help
	ErrOld     = errors.New("a later result is there already")
	ErrStopped = errors.New("nothing more is sent for this result") // somebody has to look
)

const tries = 3 // of one result in one conflict scope

// Deliveries brings accepted candidates to the provider.
type Deliveries struct {
	Broker *providerops.Broker
	Hub    interface {
		Publish(context.Context, *providerops.Book, store.Command, string, string, store.Ref, string, gittransport.Candidate) (string, error)
		Refresh(ctx context.Context, branch string) (string, error)
	}
	Repo     *github.Repo
	Remote   string // the repository's https address
	Identity string // as whom it is sent
	// Later says whether a is a later result than b. Of two results, one is always the later one.
	Later func(ctx context.Context, v *store.View, a, b store.Ref) (bool, error)
	Every time.Duration // how often it looks at what has no known outcome
	Log   func(string)  // what goes wrong then
	one   sync.Mutex    // one candidate at a time is delivered
}

// Run asks what became of all that may have been sent, at once and then at intervals, until ctx ends.
func (d *Deliveries) Run(ctx context.Context) {
	tick := time.NewTicker(d.Every)
	defer tick.Stop()
	for ctx.Err() == nil {
		if err := d.Broker.Reconcile(ctx); err != nil && ctx.Err() == nil {
			d.Log(err.Error())
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// Branch publishes a candidate as its Work Item's branch, and returns the obligation that did it. Whoever calls it again,
// also after a restart, gets the same one, and nothing is sent twice. A later candidate goes to the same branch.
func (d *Deliveries) Branch(ctx context.Context, a Accepted) (providerops.Obligation, error) {
	d.one.Lock()
	defer d.one.Unlock()
	return d.branch(ctx, a)
}

func (d *Deliveries) branch(ctx context.Context, a Accepted) (providerops.Obligation, error) {
	return d.once(ctx, gittransport.Scope(d.Remote, a.Item), a.Source, func(cmd store.Command, last *providerops.Obligation) (string, error) {
		if _, err := d.Hub.Refresh(ctx, a.Target); err != nil { // the copy needs the commit that it is built on
			return "", fmt.Errorf("%s can't be read: %w", a.Target, err)
		}
		if last != nil {
			var was struct{ Commit string }
			if err := json.Unmarshal([]byte(last.Payload), &was); err != nil {
				return "", err
			}
			a.Before = was.Commit
		}
		return d.Hub.Publish(ctx, d.Broker.Book, cmd, d.Identity, a.Item, a.Source, a.Tree, a.Candidate)
	})
}

// done is the last obligation that succeeded, or the last for source.
func done(all []providerops.Obligation, source *store.Ref) *providerops.Obligation {
	for i, o := range all {
		if o.Step == providerops.Succeeded && (source == nil || o.Source == *source) {
			return &all[i]
		}
	}
	return nil
}

// used is how many tries a failure takes. Only a definite no takes one, or a commit that couldn't be checked. If a change
// gave way, or nothing was sent because a sign-in or a read failed, nobody has refused it. A refused commit takes all.
func used(o providerops.Obligation) int {
	why, never := strings.CutPrefix(o.Evidence, providerops.NeverArmed)
	switch {
	case never && strings.HasPrefix(why, gittransport.NotTaken):
		return tries
	case never && !strings.HasPrefix(why, gittransport.NotChecked) || strings.HasPrefix(o.Evidence, providerops.Unsent):
		return 0
	}
	return 1
}

// once gives the obligation that succeeded for source in a conflict scope. If there is none, it prepares and sends one.
// All that it knows of earlier ones, it reads from what is saved. prepare gets the one that succeeded last there.
func (d *Deliveries) once(ctx context.Context, scope string, source store.Ref, prepare func(store.Command, *providerops.Obligation) (string, error)) (out providerops.Obligation, err error) {
	var had []providerops.Obligation
	old := false
	if err := d.Broker.Published.Read(func(v *store.View) (err error) {
		had, err = providerops.History(ctx, v, scope)
		for i := 0; i < len(had) && err == nil && !old; i++ {
			old, err = d.Later(ctx, v, had[i].Source, source)
		}
		return err
	}); err != nil {
		return out, err
	} else if o := done(had, &source); o != nil {
		return *o, nil
	} else if old {
		return out, ErrOld
	}
	id, n, failed := "", 0, []string{}
	for _, o := range had {
		switch {
		case o.Step == providerops.Succeeded:
		case o.Step == providerops.Failed:
			if o.Source == source && used(o) > 0 {
				n, failed = n+used(o), append(failed, o.ID+": "+o.Evidence)
			}
		case o.Step != providerops.Prepared:
			return out, fmt.Errorf("%w: %s", ErrWaits, o.ID)
		case o.Source == source:
			id = o.ID // the controller stopped before it was armed
		default: // if it is armed at the same moment, that wins
			if err := d.Broker.Withdraw(ctx, o.ID, "a later result replaces it"); err != nil {
				return out, fmt.Errorf("%w: %s: %w", ErrWaits, o.ID, err)
			}
		}
	}
	if n >= tries {
		return out, fmt.Errorf("%w: %q", ErrStopped, failed)
	}
	if id == "" {
		var v [16]byte
		rand.Read(v[:])
		if id, err = prepare(store.Command{ID: "cmd_" + hex.EncodeToString(v[:]), Actor: d.Broker.Actor, Correlation: source.ID}, done(had, nil)); err != nil {
			return out, err
		}
	}
	if err := d.Broker.Send(ctx, id); err != nil {
		if e := d.Broker.Withdraw(ctx, id, strings.ToValidUTF8("it may not be sent: "+err.Error(), "\ufffd")); e != nil && !errors.Is(e, store.ErrStep) {
			err = errors.Join(err, e)
		}
		return out, err
	}
	if err := d.Broker.Published.Read(func(v *store.View) (err error) { out, err = providerops.Record(ctx, v, id); return err }); err != nil {
		return out, err
	}
	switch out.Step {
	case providerops.Succeeded:
		return out, nil
	case providerops.Failed:
		return out, fmt.Errorf("%s failed: %s", id, out.Evidence)
	}
	return out, fmt.Errorf("%w: %s: %s", ErrWaits, id, out.Unknown)
}
