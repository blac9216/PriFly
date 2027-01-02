// Package held puts an upload that PriFly doesn't try again in front of the owner, keeps it held over a restart, and lets
// the owner allow another total.
package held

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// condition is before the digest in the condition of a hold's item.
const condition = "held upload: "

// again is the pause before a hold is told again that could not be saved.
const again = 30 * time.Second

// look is the pause between two looks for what a cancelled command came to.
const look = 100 * time.Millisecond

// Keeper is between the uploads and the owner. OnHold is for Uploads.
type Keeper struct {
	Uploads   *artifacts.Uploads
	Waits     *artifacts.Waits // of Uploads
	Desk      *attention.Desk
	Published *query.Snapshot
	Actor     string // PriFly's own, which the items are about

	mu    sync.Mutex
	more  chan struct{}    // closed when holds has more
	holds []artifacts.Hold // that aren't saved yet
	ends  map[string]bool  // the commands whose holds are about to end
}

// ErrPending says that what the last run saved isn't published yet. That may be a hold, or the end of one.
var ErrPending = errors.New("the lane's group from before the restart isn't published yet")

// Resume holds again what was published as held. It has to be called before any upload starts, and once the lane has no
// group from before the restart any more.
func (k *Keeper) Resume(ctx context.Context) error {
	if _, _, holds := k.Desk.Lane.Pending(); holds {
		return ErrPending
	}
	return k.Published.Read(func(v *store.View) error {
		for after := ""; ; {
			items, err := v.List(ctx, "attention_item", "OPEN", after, 100)
			if err != nil || len(items) == 0 {
				return err
			}
			for _, b := range items {
				var i attention.Item
				if err := json.Unmarshal(b, &i); err != nil {
					return err
				}
				if digest, is := held(i); is {
					k.Uploads.KeepHeld(digest, errors.New(i.Parts["what_happened"].Facts))
				}
				after = i.ID
			}
		}
	})
}

// held is the file whose hold an item is about. Only Factory's own check raises one.
func held(i attention.Item) (digest string, is bool) {
	digest, is = strings.CutPrefix(i.Condition, condition)
	return digest, is && i.Source == "FACTORY_CHECK"
}

// OnHold takes a hold. Run publishes it.
func (k *Keeper) OnHold(h artifacts.Hold) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.holds = append(k.holds, h)
	close(k.changed())
	k.more = nil
}

// changed is closed at the next hold. Its caller has the lock.
func (k *Keeper) changed() chan struct{} {
	if k.more == nil {
		k.more = make(chan struct{})
	}
	return k.more
}

// Run tells the owner of each hold, until ctx ends. What isn't saved by then is forgotten: after a restart the
// upload starts anew, and is held again if it fails again. onError hears why one can't be saved, for the log.
func (k *Keeper) Run(ctx context.Context, onError func(error)) {
	for {
		k.mu.Lock()
		holds, more := k.holds, k.changed()
		k.holds = nil
		k.mu.Unlock()
		var failed []artifacts.Hold
		for _, h := range holds {
			if !k.tell(ctx, h, onError) {
				failed = append(failed, h)
			}
		}
		var pause <-chan time.Time
		if len(failed) > 0 {
			k.mu.Lock()
			k.holds = append(failed, k.holds...)
			k.mu.Unlock()
			more, pause = nil, time.After(again)
		}
		select {
		case <-more:
		case <-pause:
		case <-ctx.Done():
			return
		}
	}
}

// tell says whether the owner has heard of the hold.
func (k *Keeper) tell(ctx context.Context, h artifacts.Hold, onError func(error)) bool {
	name, facts := "held_upload", map[string]string{"digest": h.Digest, "why": h.Why.Error(), "sends": fmt.Sprint(h.Sends)}
	if errors.Is(h.Why, storage.ErrOtherBytes) {
		name, facts["damage"] = "other_bytes", "No saved record names this file, so no saved evidence is damaged."
		if h.Unknown != nil {
			facts["damage"] = "It is not known if saved evidence is damaged: " + h.Unknown.Error()
		} else if h.Damaged {
			facts["damage"] = "A saved record names this file, so evidence that PriFly needs is damaged."
		}
	}
	id := newID("cmd")
	a, err := k.Desk.Raise(ctx, store.Command{ID: id, Actor: k.Actor, Correlation: id}, name, facts, nil, attention.Problem{
		Condition: condition + h.Digest, Scope: []attention.Ref{{Kind: "actor", ID: k.Actor}}, Urgency: "ACTION_REQUIRED",
		NextAction: "Find out why, then allow another try or leave it held.", Answer: "NEEDED"})
	if err != nil && ctx.Err() == nil {
		onError(fmt.Errorf("the hold of %s can't be saved: %w", h.Digest, err))
	}
	return a.Disposition == publication.Released // after an error it has none
}

// Allow is the owner's decision that a held upload is tried again, with another total. c's target is the item as they
// read it. The hold's end is published first: after a restart in between, the upload starts anew as well. If ctx ends
// before that is published, the upload goes on as soon as it is. The same command again gets its first answer.
func (k *Keeper) Allow(ctx context.Context, c store.Command) (publication.Answer, error) {
	digest, known := "", false
	if err := k.Published.Read(func(v *store.View) error {
		var i attention.Item
		b, _, err := v.Record(ctx, c.Target.ID)
		_ = json.Unmarshal(b, &i) // of anything else, it is no hold
		if err == nil {
			_, known, err = v.Result(ctx, c.ID)
		}
		is := false
		if digest, is = held(i); err == nil && !is {
			err = attention.ErrNoItem
		}
		return err
	}); err != nil {
		return publication.Answer{}, err
	}
	k.mu.Lock()
	if known = known || k.ends[c.ID]; !known {
		if k.ends == nil {
			k.ends = map[string]bool{}
		}
		k.ends[c.ID] = true
	}
	k.mu.Unlock()
	end := func(ctx context.Context) (publication.Answer, error) {
		return k.Desk.Answer(ctx, c, "The owner allowed another try.")
	}
	if known { // it frees nothing twice
		return end(ctx)
	}
	type answer struct {
		publication.Answer
		err error
	}
	done := make(chan answer, 1)
	go func() {
		a, err := end(context.WithoutCancel(ctx))
		for err == nil && a.Disposition == publication.Unresolved { // its commit had no effect, so it is saved anew
			time.Sleep(again)
			a, err = end(context.WithoutCancel(ctx))
		}
		if err == nil {
			err = k.Uploads.Allow(digest)
		}
		k.mu.Lock()
		delete(k.ends, c.ID)
		k.mu.Unlock()
		done <- answer{a, err}
	}()
	select {
	case a := <-done:
		return a.Answer, a.err
	case <-ctx.Done():
		return publication.Answer{Command: c.ID, Disposition: publication.Unresolved}, nil
	}
}

// ErrNotWaiting refuses to cancel a command.
var ErrNotWaiting = errors.New("no command with this ID waits for a file to be stored")

// Cancel is the owner's decision that a command doesn't wait for its upload any longer. The answer is RELEASED once the
// command's rejection is published, also when it is asked for again. Every other command goes on as it was.
func (k *Keeper) Cancel(ctx context.Context, command string) (a publication.Answer, err error) {
	for {
		waits := k.Waits.Cancel(command) // before what is saved is read: its end may be saved in between
		var r struct{ Rejected struct{ Reason string } }
		err := k.Published.Read(func(v *store.View) error {
			s, found, err := v.Result(context.WithoutCancel(ctx), command)
			if err != nil || !found {
				return err
			}
			a = publication.Answer{Command: command, Disposition: publication.Released, Sequence: v.Sequence()}
			return json.Unmarshal(s.Result, &r)
		})
		if err != nil || r.Rejected.Reason == publication.Cancelled {
			return a, err
		} else if a.Command == "" && !waits { // its end may be saved, and wait to be published
			s, _, err := k.Desk.Lane.Result(context.WithoutCancel(ctx), command)
			if err != nil {
				return publication.Answer{}, err
			}
			_ = json.Unmarshal(s.Result, &r) // nothing is saved of a command that nobody knows
			waits = r.Rejected.Reason == publication.Cancelled
		}
		if a.Command != "" || !waits {
			return publication.Answer{}, ErrNotWaiting
		}
		select {
		case <-time.After(look):
		case <-ctx.Done():
			return publication.Answer{Command: command, Disposition: publication.Unresolved}, nil
		}
	}
}

func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails
	return fmt.Sprintf("%s_%x", prefix, v)
}
