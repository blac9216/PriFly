package publication

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// ErrRecover says that no start can finish what an earlier one left, also not a later one. Nothing local is published
// then, and what goes on is an explicit recovery from the published position.
var ErrRecover = errors.New("only a recovery from the published position goes on, and starting PriFly again doesn't help")

// ErrUnsure says that a start ended before it knew whether its claim, or later its renewal, is stored. The next one finds out.
var ErrUnsure = errors.New("this start may have been the last one that could go on: if the next one can't, only a recovery helps")

// plansRoom is for planning the restore up to 100 times, and what that leaves for Reread. The rest beside the two tickets
// is for the record and the claim.
var plansRoom = r2transport.Room{Requests: 100 * 64}

// Restart takes up what an earlier process of the same generation left. That one must have ended, and the database must be
// the one that it wrote. Nobody else uses the parts meanwhile.
type Restart struct {
	*Grants
	DB     Local
	Prover *Prover
	// Open reads the coordination record, and charges a. What the others are told of the published position is its.
	Open func(ctx context.Context, a *r2transport.Account) (*Frontier, error)
	// Reread finds out whether the stored files are why no restore worked: an Auditor's.
	Reread func(ctx context.Context, part *r2transport.Account) error
	Dir    string      // of the copies that readers were served from
	Left   func(error) // is told of an old copy that can't be deleted

	pending *r2transport.Ticket // for the seed and the pending group. The renewal's is Grants.renewal
	key     string              // of the coordination record
}

// Claim sets both tickets aside, takes the standby grant, and restores the published position on the first ticket. It
// returns the copy for readers. An outage only delays it. After the claim no other start can go on until Finish has
// renewed the grant, so every error from then on is ErrRecover, and ErrUnsure while nobody knows whether it is stored.
// Each start needs an adapter with a name of its own: two with one name would send the same claim, and each could read the
// other's as its own.
func (r *Restart) Claim(ctx context.Context) (*Frontier, *store.View, error) {
	var stands *grant
	if err := r.DB.Now(ctx, func(v *store.View) error {
		open, err := v.OpenGrants(ctx)
		if err == nil {
			stands, err = newest(open, r2transport.Standby)
		}
		return err
	}); err != nil {
		return nil, nil, err
	} else if stands == nil {
		return nil, nil, fmt.Errorf("%w: no standby grant is saved", ErrRecover)
	}
	r.like = stands // an ordinary one may be missing at the storage limit, or be of an earlier generation
	stands.Adapter = r.Adapter.Name
	var err error
	if stands.Account, err = r.Adapter.Open(stands.Grant); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrRecover, err)
	}
	one, err1 := stands.LargestTicket() // before the claim, so that no outage after it can take their time away
	two, err2 := stands.LargestTicket()
	plans, err3 := stands.Reserve(plansRoom, 0)
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrRecover, err)
	}
	var f *Frontier
	unsure := false
	if err := r.Start(ctx, func() (err error) {
		if f == nil {
			if f, err = r.Open(ctx, stands.Account); err != nil {
				f = nil
				return err
			}
		}
		if at := f.Now().Sequence; stands.at > at {
			return fmt.Errorf("%w: the last standby grant is of sequence %d, and %d is published", ErrRecover, stands.at, at)
		}
		err = f.Claim(ctx, stands.ID, r.Adapter.Name, stands.Account)
		unsure = f.claim != nil && f.claim.Sent && !errors.Is(err, storage.ErrLost)
		if errors.Is(err, storage.ErrLost) || errors.Is(err, storage.ErrOvertaken) {
			f = nil // whoever was first has published, or claimed
		}
		return err
	}, ErrRecover, ErrStopped, ErrClaimed, r2transport.ErrNoRoom, replica.ErrMismatch); errors.Is(err, ErrClaimed) {
		return nil, nil, fmt.Errorf("%w: %w", ErrRecover, err)
	} else if err != nil && unsure {
		return nil, nil, fmt.Errorf("%w: %w", ErrUnsure, err)
	} else if err != nil {
		return nil, nil, err
	}
	err = stands.Claimed(time.Now().Add(10 * time.Minute))
	r.claimed, r.old, r.key = stands.ID, append(r.old, stands), f.key
	var v *store.View
	if err == nil {
		err = r.shrink(ctx, f.Now().Sequence, one, two, plans)
	}
	if err == nil {
		v, err = r.restore(ctx, f.Now().Sequence, plans)
	}
	plans.Release()
	if at, image, _ := f.Proven(); errors.Is(err, replica.ErrMismatch) && r.Prover.Restored != nil {
		r.Prover.Restored(at, image, err) // for good
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrRecover, err)
	}
	return f, v, nil
}

// shrink makes both tickets as large as they have to be: for the published position seq and what is pending, and for a renewal.
func (r *Restart) shrink(ctx context.Context, seq int64, one, two, plans *r2transport.Account) error {
	if err := r.Start(ctx, func() error { return r.measure(ctx, plans) }, r2transport.ErrNoRoom, replica.ErrMismatch); err != nil {
		return err
	}
	return r.DB.Now(ctx, func(v *store.View) error {
		writes, err := r.DB.Wrote(ctx, seq)
		if err != nil {
			return err
		}
		first, err1 := r.Bound(v, writes)
		second, err2 := r.Bound(v, writes, renewalWrites)
		if err = errors.Join(err1, err2); err == nil {
			r.pending, err1 = one.Ticket(first)
			r.renewal, err2 = two.Ticket(second)
			err = errors.Join(err1, err2)
		}
		one.Release()
		two.Release()
		return err
	})
}

// restore restores the published position seq on the first ticket, and returns the copy for readers.
func (r *Restart) restore(ctx context.Context, seq int64, plans *r2transport.Account) (v *store.View, err error) {
	err = r.Start(ctx, func() error { return r.Prover.seed(ctx, r.pending.First) }, ErrNoRestore, replica.ErrMismatch)
	if errors.Is(err, ErrNoRestore) && !errors.Is(err, replica.ErrMismatch) {
		err = errors.Join(err, r.Start(ctx, func() error {
			part, err := plans.Reserve(r.Prover.Whole(), 0)
			if err != nil {
				return err
			}
			defer part.Release()
			return r.Reread(ctx, part)
		}, replica.ErrMismatch, r2transport.ErrNoRoom))
	}
	if err != nil {
		return nil, err
	}
	err = r.Start(ctx, func() (err error) { v, err = serve(ctx, r.Dir, r.Prover.Image.Path, seq, r.Left); return err })
	return v, err
}

// Finish publishes what was pending on the first ticket, or proves what is stored if nothing was, and renews the grant on
// the second straight after it. Commands may be submitted meanwhile, and wait. Lane.Keep must run, for the later rounds.
func (r *Restart) Finish(ctx context.Context, l *Lane) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	last := r.renewal // after the first question it isn't sent any more, so the answer stays true
	why := sync.OnceValue(func() error { return map[bool]error{true: ErrUnsure, false: ErrRecover}[last.Over(r.key)] })
	l.resume(r.pending, why, stop)
	_ = l.Retry(ctx) // the renewal waits for the lane, as every command does
	id, command := name("stg"), name("cmd")
	if err := r.Start(ctx, func() error { return r.renew(ctx, l, id, command) }); err != nil {
		return fmt.Errorf("%w: %w", why(), err)
	}
	l.resume(nil, nil, nil)
	return r.Start(ctx, func() error {
		return l.snapshot.Read(func(v *store.View) error { return r.Grants.Open(ctx, v, id) })
	})
}
