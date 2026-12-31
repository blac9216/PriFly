// Package held puts an upload that PriFly doesn't try again in front of the owner.
package held

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// condition is before the digest in the condition of a hold's item.
const condition = "held upload: "

// again is the pause before a hold is told again that could not be saved.
const again = 30 * time.Second

// Keeper is between the uploads and the owner. OnHold is for Uploads.
type Keeper struct {
	Desk  *attention.Desk
	Actor string // PriFly's own, which the items are about

	mu    sync.Mutex
	more  chan struct{}    // closed when holds has more
	holds []artifacts.Hold // that aren't saved yet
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
// upload starts anew, and is held again if it fails again.
func (k *Keeper) Run(ctx context.Context) {
	for {
		k.mu.Lock()
		holds, more := k.holds, k.changed()
		k.holds = nil
		k.mu.Unlock()
		var failed []artifacts.Hold
		for _, h := range holds {
			if !k.tell(ctx, h) {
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
func (k *Keeper) tell(ctx context.Context, h artifacts.Hold) bool {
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
	a, _ := k.Desk.Raise(ctx, store.Command{ID: id, Actor: k.Actor, Correlation: id}, name, facts, nil, attention.Problem{
		Condition: condition + h.Digest, Scope: []attention.Ref{{Kind: "actor", ID: k.Actor}}, Urgency: "ACTION_REQUIRED",
		NextAction: "Find out why, then allow another try or leave it held.", Answer: "NEEDED"})
	return a.Disposition == publication.Released // after an error it has none
}

func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails
	return fmt.Sprintf("%s_%x", prefix, v)
}
