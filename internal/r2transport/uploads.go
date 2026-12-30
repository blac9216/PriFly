package r2transport

import (
	"context"
	"errors"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/storage"
)

// Uploads reserves the rounds of uploads under the grant that is open for a client. It is artifacts.Grants.
type Uploads struct {
	*Transport
	*Meter
	Client string
}

// reservation sends for one round, and charges the part of a grant that it was given.
type reservation struct {
	storage.Transport
	part *Account
	m    *Meter
}

func (r reservation) Release() {
	r.part.Release()
	r.m.Wake()
}

// Reserve waits until a live grant has the room, or fails if none can: somebody gives some back, or a renewal comes.
func (u Uploads) Reserve(ctx context.Context, bytes int64, writes, reads int) (artifacts.Reservation, error) {
	for {
		more := u.More()
		if a := u.of(u.Client); a != nil {
			part, err := a.Reserve(Room{bytes, writes, writes + reads}, 0)
			if err == nil {
				t := *u.Transport
				t.Charge = func(_ string, r Request) (func(Record), error) {
					u.Meter.mu.Lock()
					defer u.Meter.mu.Unlock()
					return u.Meter.charge(part, r)
				}
				return reservation{t.For(u.Client), part, u.Meter}, nil
			} else if errors.Is(err, ErrTooLarge) {
				return nil, err
			}
		}
		select {
		case <-more:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
