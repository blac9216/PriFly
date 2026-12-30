package publication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// Grants keeps an ordinary grant open for the lane and the uploads, and a ticket for the next renewal.
type Grants struct {
	Adapter *r2transport.Adapter
	Meter   *r2transport.Meter
	Clients []string // who is charged to the grant itself
	// Bound is the most that publishing one group uses, once later more groups are published.
	Bound func(v *store.View, later int) (r2transport.Room, error)

	mu      sync.Mutex
	all     r2transport.Room // of the live grant, and of the one after it
	renewal *r2transport.Ticket

	// These need no lock, because a grant that is asked while mu is held may lack room.
	live   atomic.Pointer[grant]
	beside atomic.Pointer[r2transport.Room] // what a new grant has beside the ticket for its renewal
	asked  chan struct{}                    // the live grant may have lacked room
}

// grant is an open grant.
type grant struct {
	*r2transport.Account
	lacks atomic.Bool // room that a new grant would have
}

// Open opens a published grant for everyone, in place of the one before, and sets aside a ticket for its renewal.
func (g *Grants) Open(ctx context.Context, v *store.View, id string) error {
	b, found, err := v.Record(ctx, id)
	if err != nil || !found {
		return errors.Join(err, fmt.Errorf("storage grant %s is not published", id))
	}
	var s struct {
		r2transport.Grant
		Seconds int64
		Retired any
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	} else if s.Retired != nil {
		return fmt.Errorf("storage grant %s is retired", id)
	}
	bound, err := g.Bound(v, 1)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.asked == nil {
		g.asked, g.Adapter.Short = make(chan struct{}, 1), g.short
	}
	s.Until = time.Now().Add(time.Duration(s.Seconds) * time.Second) // by Go's own clock, which nobody can set back
	live, err := g.Adapter.Open(s.Grant)
	if err != nil {
		return err
	}
	if g.renewal != nil {
		g.renewal.Release()
	}
	g.all = s.Room
	g.keeps(bound)
	g.renewal, _ = live.Ticket(bound) // before anybody else can ask
	g.live.Store(&grant{Account: live})
	for _, c := range g.Clients {
		g.Meter.Use(c, live)
	}
	g.Meter.Wake()
	return nil
}

// keeps notes what a renewal needs that comes after the next group.
func (g *Grants) keeps(bound r2transport.Room) {
	k := r2transport.Whole(bound)
	g.beside.Store(&r2transport.Room{Bytes: g.all.Bytes - k.Bytes, Writes: g.all.Writes - k.Writes, Requests: g.all.Requests - k.Requests})
}

// short is the Adapter's. A new grant doesn't help if the room doesn't fit beside the ticket for its own renewal: each
// would only bring the next. Of a grant that isn't live nothing is noted: whoever asked it can ask the live one.
func (g *Grants) short(a *r2transport.Account, r r2transport.Room) bool {
	live := g.live.Load()
	if live == nil || live.Account != a {
		return true
	}
	helps := g.beside.Load().Holds(r)
	if helps {
		g.ask(live)
	}
	return helps
}

// ask asks for a renewal of live.
func (g *Grants) ask(live *grant) {
	live.lacks.Store(true)
	select {
	case g.asked <- struct{}{}:
	default:
	}
}

// Take implements Tickets. It also makes sure that the ticket which is held for the renewal is enough after this group.
func (g *Grants) Take(ctx context.Context, v *store.View) (t *r2transport.Ticket, wait <-chan struct{}, err error) {
	if err := Admit(ctx, v, 0); err != nil {
		return nil, nil, err
	}
	now, err := g.Bound(v, 0)
	if err != nil {
		return nil, nil, err
	}
	next, err := g.Bound(v, 1)
	if err != nil {
		return nil, nil, err
	}
	wait = g.Meter.More()
	g.mu.Lock()
	defer g.mu.Unlock()
	live := g.live.Load()
	if live == nil {
		return nil, nil, r2transport.ErrNoGrant
	}
	g.keeps(next)
	if !g.beside.Load().Holds(r2transport.Whole(now)) {
		return nil, nil, fmt.Errorf("%w: %+v, and %+v for the renewal after it", r2transport.ErrTooLarge, now, next)
	}
	held := g.renewal
	if held == nil || !held.Holds(next) {
		held, err = live.Ticket(next)
	}
	if err == nil {
		if t, err = live.Ticket(now); err != nil && held != g.renewal {
			held.Release()
		}
	}
	if errors.Is(err, r2transport.ErrNoRoom) { // both fit a new grant
		g.ask(live)
		return nil, wait, nil
	} else if err != nil {
		return nil, nil, err
	}
	if held != g.renewal && g.renewal != nil {
		g.renewal.Release()
	}
	g.renewal = held
	return t, nil, nil
}

// Give implements Tickets.
func (g *Grants) Give(t *r2transport.Ticket) {
	t.Release()
	g.Meter.Wake()
}
