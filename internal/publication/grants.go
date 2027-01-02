package publication

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	// Bound is the most that publishing the last of some groups uses, one after the other. writes has the most that each
	// writes to the database.
	Bound func(v *store.View, writes ...store.Size) (r2transport.Room, error)
	// Measure plans a restore on a part of the first grant, if Bound says ErrNoPlan.
	Measure func(ctx context.Context, part *r2transport.Account) error
	// OnHold is told why a renewal did not go through, and when it is tried again.
	OnHold func(error, time.Time)
	// Allow says whether a renewal may be published now: an Auditor's. If not, who needs it asks again when that ends.
	Allow func() error

	mu      sync.Mutex
	all     r2transport.Room // of the live grant
	renewal *r2transport.Ticket
	begun   *grant          // the first one, while nothing is planned
	old     []*grant        // replaced, and not known to be retired
	found   *inventory      // for the next renewal
	claimed string          // the standby grant that this adapter took
	like    *grant          // after a restart: what the first renewal issues again
	began   func() []*grant // a takeover's, whose first publication saves these too

	counting sync.Mutex // held during an inventory

	// These need no lock, because a grant that is asked while mu is held may lack room.
	live   atomic.Pointer[grant]
	beside atomic.Pointer[r2transport.Room] // what a new grant has beside the ticket for its renewal
	asked  chan struct{}                    // the live grant may have lacked room
}

// grant is an open grant.
type grant struct {
	*r2transport.Account
	r2transport.Grant
	record []byte
	at     int64                // the sequence that saved it, if newest found it
	first  *r2transport.Account // of the first one: for the first plan, and the first renewal
	lacks  atomic.Bool          // room that a new grant would have
}

// renewalWrites is the most that a renewal writes to the database, if it retires mostRetired grants. At 1 GiB each, no more
// can count against the storage.
var renewalWrites = store.Size{New: 1 << 20, Old: 8 << 20}

const mostRetired = 40

// planRoom is for planning a restore once: up to 64 pages of lists of the replica's files. firstRoom is for up to 16
// tries, and the largest ticket.
var planRoom, firstRoom = r2transport.Room{Requests: 64}, r2transport.Room{Bytes: 256 << 20, Writes: 1024, Requests: 8192 + 16*64}

// Open opens a published grant for everyone, in place of the one before, and sets aside a ticket for its renewal. If no
// restore is planned yet, the grant pays for that first, and nobody else can use it. If that fails, call Open again: it
// goes on with the same grant, also after its time, because what the plan and the first renewal need was set aside.
func (g *Grants) Open(ctx context.Context, v *store.View, id string) error {
	bound, err := g.Bound(v, renewalWrites, renewalWrites)
	if errors.Is(err, ErrNoPlan) && g.Measure != nil {
		if err = g.plan(ctx, v, id); err == nil {
			bound, err = g.Bound(v, renewalWrites, renewalWrites)
		}
	}
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	live, err := g.begin(ctx, v, id)
	if err != nil {
		return err
	}
	if g.renewal != nil {
		g.renewal.Release()
	}
	g.all = live.Room
	g.keeps(bound)
	from := live.Account
	if live.first != nil {
		from = live.first
		defer from.Release()
	}
	g.renewal, _ = from.Ticket(bound) // before anybody else can ask
	if before := g.live.Swap(live); before != nil {
		g.old = append(g.old, before)
	}
	for _, c := range g.Clients {
		g.Meter.Use(c, live.Account)
	}
	g.begun = nil
	g.Meter.Wake()
	return nil
}

// begin starts a published grant's time, or goes on with the one that has begun.
func (g *Grants) begin(ctx context.Context, v *store.View, id string) (*grant, error) {
	if g.begun != nil && g.begun.ID == id {
		return g.begun, nil
	}
	record, retired, err := saved(ctx, v, id)
	if err != nil {
		return nil, err
	} else if retired {
		return nil, fmt.Errorf("storage grant %s is retired", id)
	}
	var s struct {
		r2transport.Grant
		Seconds int64
	}
	if err := json.Unmarshal(record, &s); err != nil {
		return nil, err
	}
	if g.asked == nil {
		g.asked, g.Adapter.Short = make(chan struct{}, 1), g.short
	}
	s.Until = time.Now().Add(time.Duration(s.Seconds) * time.Second) // by Go's own clock, which nobody can set back
	a, err := g.Adapter.Open(s.Grant)
	return &grant{Account: a, Grant: s.Grant, record: record}, err
}

// saved is a grant as it is published, and whether it is retired.
func saved(ctx context.Context, v *store.View, id string) (record []byte, retired bool, err error) {
	b, found, err := v.Record(ctx, id)
	if err != nil || !found {
		return nil, false, errors.Join(err, fmt.Errorf("storage grant %s is not published", id))
	}
	var s struct{ Retired any }
	err = json.Unmarshal(b, &s)
	return b, s.Retired != nil, err
}

// plan has a restore planned, on room that is set aside from the first grant and outlasts its time.
func (g *Grants) plan(ctx context.Context, v *store.View, id string) error {
	g.mu.Lock()
	first, err := g.begin(ctx, v, id)
	if err == nil && first.first == nil {
		g.beside.CompareAndSwap(nil, &r2transport.Room{}) // nobody knows yet, and it can be asked for already
		first.first, err = first.Reserve(firstRoom, 0)
		g.begun = first
	}
	g.mu.Unlock()
	if err != nil {
		return err
	}
	return g.measure(ctx, first.first)
}

// measure plans a restore on a part of from.
func (g *Grants) measure(ctx context.Context, from *r2transport.Account) error {
	part, err := from.Reserve(planRoom, 0)
	if err != nil {
		return err
	}
	defer part.Release()
	return g.Measure(ctx, part)
}

// keeps notes what a renewal needs that comes after the next group.
func (g *Grants) keeps(bound r2transport.Room) {
	k := r2transport.Whole(bound)
	g.beside.Store(&r2transport.Room{Bytes: g.all.Bytes - k.Bytes, Writes: g.all.Writes - k.Writes, Requests: g.all.Requests - k.Requests})
}

// short is the Adapter's. A new grant doesn't help if the room doesn't fit beside the ticket for its own renewal: each
// would only bring the next. Only what the live grant is asked is noted. Whoever asks one before it is woken at once, to ask
// the live one. Nobody renews a standby grant, so it never helps to wait there.
func (g *Grants) short(a *r2transport.Account, r r2transport.Room) bool {
	if a.Class == r2transport.Standby || !g.beside.Load().Holds(r) {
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

// Admit implements Admitter. Each renewal looks for room anew. So once the live grant is over, a refusal asks for one: what
// it sent may be far less than it counts for.
func (g *Grants) Admit(ctx context.Context, published *store.View) error {
	live := g.live.Load()
	if live == nil { // Take says so
		return Admit(ctx, published, 0)
	}
	err := g.refuses(ctx, published, live)
	if err != nil && !time.Now().Before(live.Until) {
		g.ask(live)
	}
	return err
}

// refuses says why live isn't for ordinary work, if so.
func (g *Grants) refuses(ctx context.Context, published *store.View, live *grant) error {
	if live.Grant.Class != r2transport.Ordinary {
		return fmt.Errorf("%w: the open grant %s is for control work alone", ErrStorageFull, live.ID)
	}
	return Admit(ctx, published, 0)
}

// Take implements Tickets. It also makes sure that the ticket which is held for the renewal is enough after this group. It
// doesn't ask about the storage limit, because the live grant counts in full already.
func (g *Grants) Take(ctx context.Context, v *store.View, writes store.Size, had *r2transport.Ticket) (t *r2transport.Ticket, wait <-chan struct{}, err error) {
	now, err := g.Bound(v, writes)
	if err != nil {
		return nil, nil, err
	}
	next, err := g.Bound(v, writes, renewalWrites)
	if err != nil {
		return nil, nil, err
	}
	wait = g.Meter.More()
	g.mu.Lock()
	defer g.mu.Unlock()
	live := g.live.Load()
	if live == nil && g.like != nil { // the renewal after a restart comes first
		return nil, wait, nil
	} else if live == nil {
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
		if t = had; had != nil {
			err = had.Grow(now)
		} else {
			t, err = live.Ticket(now)
		}
		if err != nil && held != g.renewal {
			held.Release()
		}
	}
	if errors.Is(err, r2transport.ErrNoRoom) { // both fit a new grant
		if t == nil || t.From(live.Account) { // else live may have room
			g.ask(live)
		}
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
	id, command, published := name("stg"), name("cmd"), false
	for {
		select {
		case <-g.asked:
		case <-ctx.Done():
			return
		}
		for pause := 30 * time.Second; g.live.Load().lacks.Load(); pause = min(2*pause, 5*time.Minute) {
			var err error
			if !published {
				if g.Allow != nil && g.Allow() != nil {
					break
				}
				err = g.renew(ctx, l, id, command)
				published = err == nil
			}
			if published {
				err = l.snapshot.Read(func(v *store.View) error { return g.Open(ctx, v, id) })
			}
			if err == nil {
				id, command, published = name("stg"), name("cmd"), false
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
func (g *Grants) held(_ context.Context, v *store.View, writes store.Size, _ *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error) {
	bound, err := g.Bound(v, writes)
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

// next issues an ordinary grant, or a control grant from what is kept back if the storage has no room for that one. In the
// same command it retires each old grant whose charges can't change any more, and that makes room at once.
func (g *Grants) next(ctx context.Context, v *store.View, id string) (w store.Write, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	add := func(o *grant, id string, revision int64, event string, changed map[string]any) error {
		var rec map[string]any
		d := json.NewDecoder(bytes.NewReader(o.record))
		d.UseNumber()
		err := d.Decode(&rec)
		delete(rec, "provenance")
		rec["id"], rec["revision"] = id, revision
		maps.Copy(rec, changed)
		w.Records = append(w.Records, rec)
		w.Events = append(w.Events, store.Event{ID: name("evt"), Type: event, TypeVersion: 1, Subject: store.Ref{Kind: "storage_grant", ID: id, Revision: revision}})
		return err
	}
	freed, old := int64(0), g.old[:0:0]
	if err := g.fresh(ctx, v); err != nil {
		return w, err
	} else if g.found != nil {
		for _, o := range g.found.gone {
			if err := add(o, o.ID, 2, "storage_grant.retired", map[string]any{"retired": map[string]any{"by": "INVENTORY", "bytes": g.found.sum}}); err != nil {
				return w, err
			}
			freed += o.Bytes
		}
	}
	for _, o := range g.old {
		_, retired, err := saved(ctx, v, o.ID)
		if err != nil {
			return w, err
		} else if retired {
			continue // only now is that known, whatever came of the renewal that did it
		}
		old = append(old, o)
		if used, final := o.Spent(); final && len(w.Records) < mostRetired {
			if err := add(o, o.ID, 2, "storage_grant.retired", map[string]any{"retired": map[string]any{"by": "FINAL_SUM", "bytes": used.Bytes}}); err != nil {
				return w, err
			}
			freed += o.Bytes - used.Bytes
		}
	}
	g.old = old
	open, err := v.OpenGrants(ctx)
	stands, err2 := newest(open, r2transport.Standby)
	live, taken := cmp.Or(g.live.Load(), g.like), int64(0)
	if g.began != nil {
		for _, o := range g.began() {
			if err := add(o, o.ID, 1, "storage_grant.issued", nil); err != nil {
				return w, err
			}
			taken += o.Bytes
		}
	}
	beside := taken
	next := stands == nil || stands.ID == g.claimed || stands.Generation != live.Generation // else it is still there for whoever starts next
	if next {
		beside += standbyRoom.Bytes
	}
	class := r2transport.Ordinary
	if admit(ctx, v, beside+r2transport.Most(class).Bytes, keptBack, freed, g.found) != nil {
		class = r2transport.Control
		// Stopping and repair come before the next start: without room for both, a later renewal issues the standby grant.
		next = next && admit(ctx, v, beside+r2transport.Most(class).Bytes, 0, freed, g.found) == nil
		if err := admit(ctx, v, taken+r2transport.Most(class).Bytes, 0, freed, g.found); err != nil {
			if _, _, unread := v.Storage(ctx); unread == nil { // else no space that is freed helps
				err = fmt.Errorf("not even control work goes on, until the owner frees space or raises the limit. Nothing is deleted: %w", err)
			}
			return w, err
		}
	}
	if err = errors.Join(err, err2); err != nil { // the sum comes first, which says that nobody knows how much is stored
		return w, err
	}
	room := r2transport.Most(class)
	err = add(live, id, 1, "storage_grant.issued", map[string]any{"adapter": g.Adapter.Name, "class": string(class), // an earlier process may have had others
		"bytes": room.Bytes, "writes": room.Writes, "requests": room.Requests})
	if err != nil || !next {
		return w, err
	}
	spare := name("stg")
	b, err := json.Marshal(StandbyGrant(spare, live.Generation, live.Prefixes))
	return w, errors.Join(err, add(&grant{record: b}, spare, 1, "storage_grant.issued", nil))
}

// name is a new ID.
func name(prefix string) string {
	b := make([]byte, 16)
	rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}
