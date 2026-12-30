package providerops

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/blac9216/PriFly/internal/store"
)

// Whoever asks the Broker for something that is refused can also get one of these. Nothing is sent then.
var (
	ErrProfile = errors.New("no such operation profile is admitted")
	ErrSending = errors.New("it is being sent")
)

// Outcome is what a profile knows of an obligation. Without an Evidence that somebody can read,
// nothing is proved, and Why says what is missing.
type Outcome struct {
	Done     bool
	Evidence string
	Why      string
}

// Profile is one kind of operation at one provider. Conflict scopes are compared letter by letter, so it must settle on one
// spelling of each: GitHub, for one, takes a repository's name in capitals for the same.
type Profile interface {
	// Allowed says why the change may not be sent any more, from what is published. It is asked in the moment of arming,
	// while the lane waits, so it asks nobody else.
	Allowed(context.Context, *store.View, Obligation) error
	// Send sends the change once. It never repeats a request that may have arrived.
	Send(context.Context, Obligation) Outcome
	// Look says what became of a change that may have been sent. That the effect is not found, or can't be read, proves
	// nothing by itself: the request may still arrive. Look changes nothing, with one exception: if the provider is proved
	// to carry out at most one of several equal requests, whenever they arrive, it may send the same one again.
	Look(context.Context, Obligation) Outcome
}

// Broker sends what its Book has. One process has one.
type Broker struct {
	*Book
	Profiles map[ProfileID]Profile
	sending  sync.Map // the obligations that this process is sending, or asks about
}

// Send arms a prepared obligation and sends it, once. Without an error it was sent, and what is known of its outcome is
// saved. With one it may have been sent if it is armed. An obligation that was armed before is never sent: see Reconcile.
func (b *Broker) Send(ctx context.Context, id string) error {
	if _, busy := b.sending.LoadOrStore(id, true); busy {
		return ErrSending
	}
	defer b.sending.Delete(id)
	var armed Obligation
	if err := b.step(ctx, id, func(v *store.View, o *Obligation) error {
		if b.Profiles[o.Profile] == nil {
			return ErrProfile
		} else if err := b.Profiles[o.Profile].Allowed(ctx, v, *o); err != nil {
			return err
		}
		o.Step, o.ArmedBy = Armed, b.Generation // the store refuses this for one that was armed before
		armed = *o
		return nil
	}); err != nil {
		return err // it is not known to be published, so nothing is sent
	}
	armed.Revision++ // as it is published now
	got := b.Profiles[armed.Profile].Send(ctx, armed)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute) // what is known is saved, even if the caller has gone
	defer cancel()
	return b.settle(ctx, id, got)
}

// Reconcile asks what became of every obligation that may have been sent, also by an earlier generation, and sends
// nothing. The caller repeats it at intervals. What is not proved keeps its conflict scope.
func (b *Broker) Reconcile(ctx context.Context) (err error) {
	all, err := b.Open(ctx)
	for _, o := range all {
		if o.Step == Prepared {
			continue
		} else if _, busy := b.sending.LoadOrStore(o.ID, true); busy {
			continue
		}
		if failed := b.look(ctx, o.ID); failed != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", o.ID, failed))
		}
		b.sending.Delete(o.ID)
	}
	return err
}

// look asks about one. It may have been proved since the list was read. Then nobody asks any more: a profile that sends
// the same request again could send it into a scope that belongs to the next one by now.
func (b *Broker) look(ctx context.Context, id string) error {
	all, err := b.Open(ctx)
	i := slices.IndexFunc(all, func(o Obligation) bool { return o.ID == id })
	if err != nil || i < 0 {
		return err
	}
	p, got := b.Profiles[all[i].Profile], Outcome{Why: ErrProfile.Error()}
	if p != nil {
		got = p.Look(ctx, all[i])
	}
	return b.settle(ctx, id, got)
}

// settled says that there is nothing to save.
var settled = errors.New("nothing new is known")

// settle saves what is known now. A proved outcome is final: an older observation that comes later changes nothing. What a
// provider said may be no valid text. That must not keep its proof from being saved.
func (b *Broker) settle(ctx context.Context, id string, got Outcome) error {
	got.Evidence, got.Why = strings.ToValidUTF8(got.Evidence, "\ufffd"), strings.ToValidUTF8(got.Why, "\ufffd")
	if !strings.ContainsFunc(got.Evidence, readable) {
		got.Evidence = ""
	}
	err := b.step(ctx, id, func(_ *store.View, o *Obligation) error {
		switch {
		case o.Step == Succeeded || o.Step == Failed || got.Evidence == "" && o.Step == Unknown:
			return settled
		case got.Evidence == "":
			o.Step, o.Unknown = Unknown, "nothing proves its outcome: "+got.Why
		case got.Done:
			o.Step, o.Evidence = Succeeded, got.Evidence
		default:
			o.Step, o.Evidence = Failed, got.Evidence
		}
		return nil
	})
	if errors.Is(err, settled) {
		return nil
	}
	return err
}

// readable says whether r alone can say something: it is no space, nothing hidden, and not in place of a broken one.
func readable(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) && r != utf8.RuneError }
