package publication

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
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
	Actor   string   // who renews
	// Bound is the most that publishing one group uses, once later more groups are published.
	Bound func(v *store.View, later int) (r2transport.Room, error)
	// OnHold is told why a renewal did not go through, and when it is tried again.
	OnHold func(error, time.Time)

	mu      sync.Mutex
	all     r2transport.Room // of the live grant, and of the one after it
	record  []byte           // the live grant's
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
	g.all, g.record = s.Room, b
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
// would only bring the next. Only what the live grant is asked is noted. Whoever asks one before it is woken at once, to ask
// the live one. Nobody renews a grant of another class, so it never helps to wait there.
func (g *Grants) short(a *r2transport.Account, r r2transport.Room) bool {
	if a.Class != r2transport.Ordinary || !g.beside.Load().Holds(r) {
		return false
	}
	if live := g.live.Load(); live != nil && live.Account == a {
		g.ask(live)
	} else {
		g.Meter.Wake()
	}
	return true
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

// Give implements Tickets. The renewal's ticket stays held, in case nothing was committed.
func (g *Grants) Give(t *r2transport.Ticket) {
	g.mu.Lock()
	if t != g.renewal {
		t.Release()
	}
	g.mu.Unlock()
	g.Meter.Wake()
}

// Run renews the live grant each time that it lacks room which a new one has, until ctx ends. The first grant must be
// open. A renewal keeps its IDs until it goes through, so it never saves two grants.
func (g *Grants) Run(ctx context.Context, l *Lane) {
	for {
		select {
		case <-g.asked:
		case <-ctx.Done():
			return
		}
		id, command, published := name("stg"), name("cmd"), false
		for pause := 30 * time.Second; g.live.Load().lacks.Load(); pause = min(2*pause, 5*time.Minute) {
			var err error
			if !published {
				err = g.renew(ctx, l, id, command)
				published = err == nil
			}
			if published {
				err = l.snapshot.Read(func(v *store.View) error { return g.Open(ctx, v, id) })
			}
			if err == nil {
				break
			}
			g.OnHold(err, time.Now().Add(pause))
			select {
			case <-time.After(pause):
			case <-ctx.Done():
				return
			}
		}
	}
}

// RenewType is the command that renews the storage grant. It is always published alone.
const RenewType = "storage.renew"

// renew publishes the next grant alone, on the ticket that is held for it.
func (g *Grants) renew(ctx context.Context, l *Lane, id, command string) error {
	c := store.Command{ID: command, Type: RenewType, TypeVersion: 1, Actor: g.Actor, Correlation: "storage grant", RequestDigest: command[4:] + id[4:]}
	a, err := l.submit(ctx, c, func(v *store.View) (store.Write, error) { return g.next(ctx, v, id) }, g.held)
	if err == nil && a.Disposition != Released {
		err = fmt.Errorf("the renewal ended as %s", a.Disposition)
	}
	return err
}

// held hands out the renewal's ticket, if it is still enough.
func (g *Grants) held(_ context.Context, v *store.View) (*r2transport.Ticket, <-chan struct{}, error) {
	bound, err := g.Bound(v, 0)
	if err != nil {
		return nil, nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.renewal == nil || !g.renewal.Holds(bound) {
		return nil, nil, fmt.Errorf("%w: the ticket held for the renewal", r2transport.ErrNoRoom)
	}
	return g.renewal, nil, nil
}

// next issues a grant like the live one, if the storage has room for it. Every earlier one counts in full.
func (g *Grants) next(ctx context.Context, v *store.View, id string) (w store.Write, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := Admit(ctx, v, g.all.Bytes); err != nil {
		return w, err
	}
	var rec map[string]any
	d := json.NewDecoder(bytes.NewReader(g.record))
	d.UseNumber()
	err = d.Decode(&rec)
	delete(rec, "provenance")
	rec["id"], rec["revision"] = id, 1
	return store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: name("evt"), Type: "storage_grant.issued", TypeVersion: 1,
		Subject: store.Ref{Kind: "storage_grant", ID: id, Revision: 1}}}}, err
}

// name is a new ID.
func name(prefix string) string {
	b := make([]byte, 16)
	rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}
