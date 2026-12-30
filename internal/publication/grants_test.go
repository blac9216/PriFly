package publication

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

const mib = 1 << 20

var fits = r2transport.Room{Bytes: 150 * mib, Writes: 100, Requests: 1000}

// issue saves a grant.
func issue(n int, size int64) store.Write {
	return store.Write{Command: command(900+n, "project.change", "b"), Records: []map[string]any{{"kind": "storage_grant", "schema_version": 1, "id": tid("stg", n), "revision": 1, "generation": 7,
		"adapter": "x", "class": "ORDINARY", "prefixes": []any{"a/"}, "bytes": size, "writes": 4096, "requests": 10_000, "seconds": 600}},
		Events: []store.Event{{ID: tid("evt", 900+n), Type: "storage_grant.issued", TypeVersion: 1, Subject: store.Ref{Kind: "storage_grant", ID: tid("stg", n), Revision: 1}}}}
}

// grants keeps grants whose groups are said to need what plan says.
func grants(plan func(later int) (r2transport.Room, error)) *Grants {
	return &Grants{Adapter: &r2transport.Adapter{Name: "x", Generation: 7}, Meter: &r2transport.Meter{}, Bound: func(_ *store.View, writes ...store.Size) (r2transport.Room, error) { return plan(len(writes) - 1) }}
}

func always(r r2transport.Room) func(int) (r2transport.Room, error) {
	return func(int) (r2transport.Room, error) { return r, nil }
}

func (r *rig) opens(g *Grants, n int) error {
	return r.snap.Read(func(v *store.View) error { return g.Open(bg, v, tid("stg", n)) })
}

// saves saves and publishes writes.
func (r *rig) saves(t *testing.T, writes ...store.Write) {
	t.Helper()
	for _, w := range writes {
		_, err := r.db.Write(bg, w)
		c, err2 := r.pub.committed(bg)
		if err := errors.Join(err, err2, r.pub.publish(bg, c, nil)); err != nil {
			t.Fatal(err)
		}
	}
}

// funds is a line whose publications are paid for from saved grants. Time is the test's.
type funds struct {
	*line
	*Grants
	plan  atomic.Value
	sends func(k *r2transport.Ticket) error
	lock  sync.Mutex
	holds []error // why renewals did not go through
}

func (p *funds) held() []error {
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.holds
}

// needs changes what a publication is said to use.
func (p *funds) needs(plan func(later int) (r2transport.Room, error)) {
	p.plan.Store(plan)
}

// funded runs test with one grant published and open. Each group sends 100 MiB.
func funded(t *testing.T, test func(t *testing.T, ctx context.Context, p *funds)) {
	unopened(t, func(t *testing.T, ctx context.Context, p *funds) {
		if err := p.opens(p.Grants, 1); err != nil {
			t.Fatal(err)
		}
		test(t, ctx, p)
	})
}

// unopened runs test with one grant published.
func unopened(t *testing.T, test func(t *testing.T, ctx context.Context, p *funds)) {
	synctest.Test(t, func(t *testing.T) {
		r := start(t)
		ctx, stop := context.WithCancel(context.Background())
		p := &funds{sends: func(k *r2transport.Ticket) error { return pay(k.First, 100) }}
		p.needs(always(fits))
		p.Grants = grants(func(later int) (r2transport.Room, error) {
			return p.plan.Load().(func(int) (r2transport.Room, error))(later)
		})
		l, err := New(ctx, r.db, r.port, r.snap, map[string]Type{"project.change": {}, RenewType: {}}, 7, r.dir, p.Grants)
		if err != nil {
			t.Fatal(err)
		}
		p.line = &line{r, l}
		p.Clients, p.Actor = []string{"factory"}, tid("act", 1)
		p.OnHold = func(err error, next time.Time) {
			p.lock.Lock()
			defer p.lock.Unlock()
			p.holds = append(p.holds, fmt.Errorf("%w, again in %s", err, time.Until(next)))
		}
		if _, _, err := p.try(ctx); !errors.Is(err, ErrStorageFull) {
			t.Fatalf("nobody knows what is stored: %v", err)
		}
		r.saves(t, issue(1, 1<<30))
		if _, _, err := p.try(ctx); !errors.Is(err, r2transport.ErrNoGrant) {
			t.Fatalf("no grant is open: %v", err)
		}
		p.port.set(func(Group) error {
			p.port.mu.Lock()
			k := p.port.paid[len(p.port.paid)-1]
			p.port.mu.Unlock()
			return p.sends(k)
		})
		defer func() { stop(); synctest.Wait(); r.snap.Read((*store.View).Discard) }()
		test(t, ctx, p)
	})
}

// Only a published grant opens, and its time runs from then. One that is refused changes nothing.
func TestOnlyAPublishedGrantOpens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := start(t)
		defer func() { r.snap.Read((*store.View).Discard) }()
		var unknown error
		g := grants(func(int) (r2transport.Room, error) { return fits, unknown })
		g.Clients = append(slices.Repeat([]string{"factory"}, 200_000), "litestream") // so many that opening takes a while
		spend := func(client string) error {
			ended, err := g.Meter.Charge(client, r2transport.Request{Key: "a/x"})
			if err == nil {
				ended(r2transport.Record{})
			}
			return err
		}
		publish := func(n int) {
			if _, err := r.db.Write(bg, issue(n, 1<<30)); err != nil {
				t.Fatal(err)
			}
			if err := r.opens(g, n); err == nil || !strings.Contains(err.Error(), "is not published") {
				t.Fatalf("a grant that is only saved: %v", err)
			}
			c, err := r.pub.committed(bg)
			if err := errors.Join(err, r.pub.publish(bg, c, nil)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			unknown = errors.New("no plan")
			if err := r.opens(g, n); !errors.Is(err, unknown) {
				t.Errorf("nobody knows what a renewal needs: %v", err)
			}
			unknown = nil
			more, woken := g.Meter.More(), make(chan error)
			go func() { <-more; woken <- spend("litestream") }()
			synctest.Wait()
			if err := r.opens(g, n); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(<-woken, spend("factory")); err != nil {
				t.Error("the new grant doesn't serve everyone who was woken: ", err)
			}
		}
		publish(1)
		other := grants(always(fits))
		other.Adapter.Name = "y"
		if err := r.opens(other, 1); err == nil {
			t.Error("another adapter's grant opens")
		}
		if err := lacks(control(t, other)); !errors.Is(err, r2transport.ErrNoRoom) { // before any grant is live
			t.Error(err)
		}
		time.Sleep(10*time.Minute - time.Second)
		if err := spend("factory"); err != nil {
			t.Error(err)
		}
		time.Sleep(time.Second)
		if err := spend("factory"); err == nil {
			t.Error("the grant is over")
		}
		publish(2) // it serves everyone in place of the one before
		live, held, w := g.live.Load(), g.renewal, issue(3, 1<<30)
		r.saves(t, w)
		w.Command, w.Events[0].ID, w.Events[0].Type, w.Events[0].Subject.Revision = command(950, "project.change", "b"), tid("evt", 950), "storage_grant.retired", 2
		w.Records[0]["revision"], w.Records[0]["retired"] = 2, map[string]any{"by": "INVENTORY", "bytes": 0}
		r.saves(t, w)
		if err := r.opens(g, 3); err == nil || !strings.Contains(err.Error(), "is retired") {
			t.Error("a retired grant: ", err)
		}
		if err := r.opens(g, 2); err == nil {
			t.Error("a grant opens twice")
		}
		if _, err := held.First.Reserve(fits, 0); err != nil || g.renewal != held || g.live.Load() != live || spend("factory") != nil {
			t.Error("a refused opening changed something: ", err)
		}
	})
}

// control opens a grant of another class with g's adapter.
func control(t *testing.T, g *Grants) *r2transport.Account {
	a, err := g.Adapter.Open(r2transport.Grant{ID: "c", Generation: 7, Adapter: g.Adapter.Name, Class: r2transport.Control, Prefixes: []string{"a/"}, Until: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// lacks asks a grant for a request more than it has. A new ordinary one has room for that, but not beside its renewal.
func lacks(a *r2transport.Account) error {
	a.Reserve(r2transport.Room{Requests: 1}, 0)
	_, err := a.Reserve(r2transport.Room{Requests: 10_000}, 0)
	return err
}

// A ticket for the renewal that comes after the next group is set aside at once. Nobody else can have its room.
func TestTheRenewalsTicketIsSetAside(t *testing.T) {
	r := start(t)
	g := grants(func(later int) (r2transport.Room, error) {
		return r2transport.Room{Bytes: int64(150+20*later) * mib, Writes: 100}, nil
	})
	opens := func(n int) {
		if err := r.opens(g, n); err != nil {
			t.Error(err)
		}
	}
	r.saves(t, issue(1, 1<<30), issue(2, 1<<30), issue(3, 1<<30), issue(4, 200*mib))
	opens(1)
	for _, room := range []r2transport.Room{{Bytes: 790*mib + 1}, {Writes: 3805}, {Requests: 9809}} {
		if _, err := g.live.Load().Reserve(room, 0); !errors.Is(err, r2transport.ErrTooLarge) || len(g.asked) != 0 || g.live.Load().lacks.Load() {
			t.Errorf("%+v: %v", room, err)
		}
	}
	live := g.live.Load()
	part, err := live.Reserve(r2transport.Room{Bytes: 790 * mib, Writes: 3804, Requests: 9808}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // nobody listens yet
		if _, err := live.Reserve(r2transport.Room{Bytes: 1}, 0); !errors.Is(err, r2transport.ErrNoRoom) || errors.Is(err, r2transport.ErrTooLarge) || len(g.asked) != 1 || !live.lacks.Load() {
			t.Error("a new grant would help: ", err)
		}
	}
	part.Release()
	var ready, both sync.WaitGroup
	ready.Add(2)
	bound := g.Bound
	g.Bound = func(v *store.View, writes ...store.Size) (r2transport.Room, error) {
		ready.Done()
		ready.Wait() // so that they go on together
		return bound(v, writes...)
	}
	both.Go(func() { opens(2) })
	opens(3)
	both.Wait()
	<-g.asked
	for _, other := range []*r2transport.Account{live.Account, control(t, g)} { // it says nothing of the live grant
		if err := lacks(other); !errors.Is(err, r2transport.ErrTooLarge) || len(g.asked) != 0 || g.live.Load().lacks.Load() {
			t.Error("another grant lacks room: ", err)
		}
	}
	if _, err := live.Reserve(r2transport.Room{Bytes: 1 << 30}, 0); err != nil {
		t.Error("the grant before still holds a ticket: ", err)
	}
	live = g.live.Load()
	g.asked <- struct{}{} // one that nobody has read
	_, err = live.Reserve(r2transport.Room{Bytes: 790 * mib}, 0)
	if _, err2 := live.Reserve(r2transport.Room{Bytes: 1}, 0); err != nil || err2 == nil || !live.lacks.Load() {
		t.Error("the new grant holds no ticket, or isn't marked: ", err, err2)
	}
	// The last one is too small for the ticket, so it tells while Open asks it. Nobody else can ask it before that.
	told, short := 0, g.Adapter.Short
	g.Clients, g.Bound = []string{"factory"}, bound
	g.Adapter.Short = func(a *r2transport.Account, room r2transport.Room) bool {
		g.Meter.Charge("factory", r2transport.Request{Key: "a/x"})
		if told++; told == 1 && (g.live.Load().Account == a || g.beside.Load().Bytes >= 0) {
			t.Error("live before the ticket is held, or before it is noted what a new grant has beside it")
		}
		return short(a, room)
	}
	opens(4)
	if _, err := g.live.Load().Reserve(r2transport.Room{Bytes: 200 * mib, Requests: 10_000}, 0); err != nil || told != 1 || g.renewal != nil {
		t.Error("charged before the ticket is held: ", err, told)
	}
	if _, err := g.live.Load().Reserve(r2transport.Room{Bytes: 1}, 0); !errors.Is(err, r2transport.ErrTooLarge) {
		t.Error("another one as small wouldn't help: ", err)
	}
}

// A clock that is set back can't make a grant last longer. (The time in synctest has no reading of Go's own clock.)
func TestAGrantEndsByGosOwnClock(t *testing.T) {
	r, g := start(t), grants(always(fits))
	r.saves(t, issue(1, 1<<30))
	if err := r.opens(g, 1); err != nil || reflect.ValueOf(g.live.Load().Account).Elem().FieldByName("until").Field(0).Uint()>>63 != 1 {
		t.Error("the end has no reading of Go's own clock: ", err)
	}
}

// pay sends so many MiB from an account.
func pay(a *r2transport.Account, size int) error {
	ended, err := a.Charge(r2transport.Request{Method: "PUT", Key: "a/x", Body: make([]byte, size*mib)})
	if err == nil {
		ended(r2transport.Record{Status: 200})
	}
	return err
}

func (p *funds) change(t *testing.T, n int, refused ...error) Answer {
	t.Helper()
	ctx, stop := context.WithTimeout(bg, time.Hour)
	defer stop()
	return p.submit(t, ctx, command(n, "project.change", "a"), change(n, int64(n)), refused...)
}

func (p *funds) try(ctx context.Context) (k *r2transport.Ticket, wait <-chan struct{}, err error) {
	err = p.snap.Read(func(v *store.View) (err error) { k, wait, err = p.Grants.Take(ctx, v, store.Size{}, nil); return err })
	return k, wait, err
}

// take asks for a ticket once, and gives it back.
func (p *funds) take(t *testing.T, room bool) (wait <-chan struct{}) {
	t.Helper()
	k, wait, err := p.try(bg)
	if err != nil || (k != nil) != room || (wait == nil) != room {
		t.Fatal(k, err)
	} else if room {
		p.Give(k)
	}
	return wait
}

// has checks that the live grant has this many MiB beside the ticket for its renewal.
func (p *funds) has(t *testing.T, size int64) {
	t.Helper()
	part, err := p.live.Load().Reserve(r2transport.Room{Bytes: size * mib}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.live.Load().Reserve(r2transport.Room{Bytes: 1}, 0); err == nil {
		t.Errorf("more than %d MiB is left", size)
	}
	part.Release()
}

// The ticket that is held for the renewal is always enough, and no room is lost.
func TestTheHeldTicketIsEnough(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		held := p.renewal
		part, _ := p.live.Load().Reserve(r2transport.Room{Bytes: 700 * mib}, 0)
		p.take(t, false)
		part.Release()
		p.has(t, 810)
		if p.take(t, true); p.renewal != held {
			t.Error("another ticket for nothing")
		}
		for i := range 3 { // a renewal that failed has used some of it, or has only read
			if i == 2 {
				ended, _ := held.Retry.Charge(r2transport.Request{Method: "GET", Key: "a/x"})
				ended(r2transport.Record{Status: 200})
			} else {
				pay([]*r2transport.Account{held.First, held.Retry}[i], 10)
			}
			p.take(t, true)
			if p.has(t, int64(800-10*min(i, 1))); p.renewal == held {
				t.Error("what was used is missing")
			}
			held = p.renewal
		}
		p.live.Load().lacks.Store(false)
		// One for the next renewal that a new grant holds once, and not twice.
		p.needs(func(later int) (r2transport.Room, error) { return r2transport.Room{Requests: 6000 * later}, nil })
		part, _ = p.live.Load().Reserve(r2transport.Room{Requests: 4000}, 0)
		p.take(t, false)
		if !p.live.Load().lacks.Load() {
			t.Error("nobody asked for a new grant")
		}
		part.Release()
		p.take(t, true)
	})
}

// A group's ticket grows with it, and so does the one that is held for the renewal after it. If either can't, both stay,
// the group is published as it is, and a new grant is asked for, so that the next group may be larger.
func TestTheGroupsTicketGrows(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		take := func(now, later int64, had *r2transport.Ticket) (k *r2transport.Ticket, wait <-chan struct{}, err error) {
			p.needs(func(n int) (r2transport.Room, error) {
				return r2transport.Room{Bytes: []int64{now, later}[n] * mib}, nil
			})
			err = p.snap.Read(func(v *store.View) (err error) { k, wait, err = p.Grants.Take(ctx, v, store.Size{}, had); return err })
			return k, wait, err
		}
		k, _, err := take(100, 100, nil)
		if more, _, err2 := take(180, 180, k); err != nil || err2 != nil || more != k || !k.Holds(r2transport.Room{Bytes: 180 * mib}) || !p.renewal.Holds(r2transport.Room{Bytes: 180 * mib}) {
			t.Fatal(err, err2)
		}
		p.has(t, 1024-2*(180+64))
		live, held := p.live.Load(), p.renewal
		part, _ := live.Reserve(r2transport.Room{Bytes: 526 * mib}, 0)
		for _, to := range [][2]int64{{190, 190}, {192, 180}} { // the renewal's has no room, and then the group's
			live.lacks.Store(false)
			if more, wait, err := take(to[0], to[1], k); more != nil || wait == nil || err != nil || k.Holds(r2transport.Room{Bytes: 181 * mib}) || p.renewal != held || !live.lacks.Load() {
				t.Errorf("it grew without room to %v, or nobody asks for a new grant: %v", to, err)
			}
		}
		part.Release()
		p.Give(k)
		p.has(t, 1024-180-64)
		k, _, _ = take(100, 180, nil)
		p.sends = func(*r2transport.Ticket) error { return nil }
		p.saves(t, issue(2, 1<<30))
		time.Sleep(11 * time.Minute)
		err = p.opens(p.Grants, 2)
		if more, _, err2 := take(180, 180, k); more != nil || err != nil || err2 != nil || p.live.Load().lacks.Load() {
			t.Error("a new grant pays for a ticket of the one before, or is asked to be renewed: ", err, err2)
		}
	})
}

func TestNothingCommitsWithoutRoom(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		unknown := errors.New("no plan")
		for what, c := range map[string]struct {
			plan func(int) (r2transport.Room, error)
			want error
		}{
			"a group too large with its reserve": {always(r2transport.Room{Bytes: 192*mib + 1}), r2transport.ErrTooLarge},
			"no ticket for the renewal after it": {func(later int) (r2transport.Room, error) {
				return r2transport.Room{Bytes: int64(1 + later*192*mib)}, nil
			}, r2transport.ErrTooLarge},
			"two tickets that no grant holds": {always(r2transport.Room{Bytes: 150 * mib, Requests: 4809}), r2transport.ErrTooLarge},
			"an unknown bound":                {func(later int) (r2transport.Room, error) { return fits, []error{unknown, nil}[later] }, unknown},
			"an unknown one after it": {func(later int) (r2transport.Room, error) {
				return r2transport.Room{Bytes: int64(150+20*later) * mib}, []error{nil, unknown}[later]
			}, unknown},
		} {
			p.needs(c.plan)
			t.Log(what)
			p.change(t, 1, c.want)
		}
		if g, err := p.pub.committed(ctx); err != nil || g.Last != 0 || len(p.port.groups) != 1 || len(p.asked) != 0 {
			t.Fatalf("something was committed, or a new grant is asked for: %+v, %v", g, err)
		}
		p.needs(always(fits))
		if want(t, p.change(t, 1), Released, 2, 2); len(p.asked) != 0 {
			t.Error("a new grant is asked for, though there was room")
		}
		p.port.set(nil)
		p.saves(t, issue(2, 31<<30)) // the last that the storage has room for
		p.take(t, true)
		p.needs(always(r2transport.Room{Requests: 4808})) // the last that fits a new grant twice
		p.take(t, false)
		p.saves(t, issue(3, 1))
		p.change(t, 2, ErrStorageFull)
	})
}

func TestTheTicketsTakeTurns(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.has(t, 810) // 1024 less 150 and the reserve of 64
		<-p.asked     // has asks for too much
		// A larger ticket for the renewal takes the place of the held one only if the group fits too.
		p.needs(func(later int) (r2transport.Room, error) {
			return r2transport.Room{Bytes: int64(150+20*later) * mib}, nil
		})
		part, _ := p.live.Load().Reserve(r2transport.Room{Bytes: 500 * mib}, 0)
		p.take(t, false)
		<-p.asked
		part.Release()
		p.has(t, 810)
		p.take(t, true)
		p.has(t, 790)
	})
}

// A group waits until a ticket comes back. What it has set aside outlasts the grant, and the next group gets nothing.
func TestAGroupOutlastsItsGrant(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		k, _, _ := p.try(ctx)
		p.live.Load().Reserve(r2transport.Room{Bytes: 500 * mib}, 0)
		p.sends = func(k *r2transport.Ticket) error {
			time.Sleep(20 * time.Minute)
			return errors.Join(pay(k.First, 100), pay(k.Retry, 60))
		}
		answer := make(chan Answer)
		go func() { answer <- p.change(t, 1) }()
		if synctest.Wait(); len(p.port.groups) != 1 {
			t.Error("sent without room")
		}
		p.Give(k)
		want(t, <-answer, Released, 2, 2)
		want(t, p.change(t, 2), Unresolved, 2, 0)
		if g, err := p.pub.committed(ctx); err != nil || g.Last != 0 || !p.live.Load().lacks.Load() {
			t.Errorf("committed without a grant, or nobody is asked for one: %+v, %v", g, err)
		}
	})
}

// A grant opens although nobody can hold the ticket for its renewal. Then a bound that fits is held after all.
// Room that comes back while a group asks is not missed.
func TestRoomThatComesBackIsNotMissed(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.port.set(nil)
		p.saves(t, issue(2, 1<<30))
		var part *r2transport.Account
		short := p.Adapter.Short
		p.Adapter.Short = func(a *r2transport.Account, r r2transport.Room) bool {
			part.Release()
			p.Meter.Wake()
			return short(a, r)
		}
		p.needs(always(r2transport.Room{Bytes: 192*mib + 1}))
		if err := p.opens(p.Grants, 2); err != nil || p.renewal != nil {
			t.Fatal("a grant that can't hold its renewal's ticket: ", err)
		}
		if _, _, err := p.try(ctx); !errors.Is(err, r2transport.ErrTooLarge) {
			t.Error(err)
		}
		renews := func() error {
			return p.snap.Read(func(v *store.View) error { _, _, err := p.Grants.held(ctx, v, store.Size{}, nil); return err })
		}
		if err := renews(); !errors.Is(err, r2transport.ErrNoRoom) {
			t.Error("a renewal without a ticket: ", err)
		}
		p.needs(always(fits))
		part, _ = p.live.Load().Reserve(r2transport.Room{Bytes: 700 * mib}, 0)
		<-p.take(t, false)
		p.take(t, true)
		unknown := errors.New("no plan")
		p.needs(func(int) (r2transport.Room, error) { return r2transport.Room{}, unknown })
		if err := renews(); !errors.Is(err, unknown) {
			t.Error("a renewal of unknown size: ", err)
		}
	})
}

// Groups, a renewal and an upload use the grant at once. No room is lost.
func TestTicketsAreTakenAtOnce(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		var n atomic.Int64
		p.needs(func(later int) (r2transport.Room, error) {
			time.Sleep(time.Duration(later)) // so that they all go on together
			return r2transport.Room{Bytes: 100*mib + n.Add(1)}, nil
		})
		var all sync.WaitGroup
		for n.Load() < 50 {
			held := p.renewal
			for range 3 {
				all.Go(func() {
					if k, _, err := p.try(ctx); err != nil {
						t.Error(err)
					} else if k != nil {
						p.Give(k)
					}
				})
			}
			all.Go(func() { time.Sleep(1); pay(held.First, 0) })
			all.Wait()
		}
		p.needs(always(fits))
		p.take(t, true)
		p.has(t, 810)
		p.live.Load().Reserve(r2transport.Room{Bytes: 500 * mib}, 0)
		k, _ := p.live.Load().Ticket(fits) // another one doesn't fit
		for range 2000 {                   // who is woken finds what was given back
			more := p.Meter.More()
			go p.Give(k)
			for woken := false; !woken; {
				select {
				case <-more:
					woken = true
				default: // it looks again at once
				}
			}
			if k, _ = p.live.Load().Ticket(fits); k == nil {
				t.Fatal("woken too early")
			}
		}
		p.mu.Lock() // the race detector tells if Give reads which ticket is held without the lock
		given, held := make(chan bool), p.renewal
		go func() { p.Give(k); close(given) }()
		p.renewal = held
		p.mu.Unlock()
		<-given
	})
}

func TestARenewalStartsOnlyWhenRoomIsAskedFor(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		go p.Run(ctx, p.lane)
		for n := 1; n <= 6; n++ { // 214 of 1024 MiB are held for the renewal, and a group needs as much
			want(t, p.change(t, n), Released, int64(n+1), 2)
		}
		if len(p.port.groups) != 7 {
			t.Fatalf("%d groups before the grant is used up", len(p.port.groups))
		}
		begun := time.Now()
		want(t, p.change(t, 7), Released, 9, 2) // the renewal goes before it
		if len(p.port.groups) != 9 || time.Since(begun) != 0 {
			t.Fatalf("%d groups after %s", len(p.port.groups), time.Since(begun))
		}
		if ended, err := p.Meter.Charge("factory", r2transport.Request{Key: "a/x"}); err != nil {
			t.Error(err)
		} else {
			ended(r2transport.Record{})
		}
		time.Sleep(time.Hour) // the grant is over
		p.Meter.Charge("factory", r2transport.Request{Key: "a/x"})
		if synctest.Wait(); len(p.port.groups) != 9 {
			t.Fatal("renewed with nothing waiting")
		}
		for _, r := range []r2transport.Room{{Bytes: 810*mib + 1}, {Writes: 3805}, {Bytes: 2 << 30}} { // no new grant has it beside its renewal's ticket
			if _, err := p.live.Load().Reserve(r, 0); !errors.Is(err, r2transport.ErrTooLarge) {
				t.Errorf("%+v: %v", r, err)
			} else if synctest.Wait(); len(p.port.groups) != 9 {
				t.Errorf("%+v renewed the grant", r)
			}
		}
		live, more := p.live.Load(), p.Meter.More()
		for range 3 { // three wait, and one renewal serves them
			live.Reserve(r2transport.Room{Bytes: 810 * mib}, 0)
		}
		<-more
		if synctest.Wait(); len(p.port.groups) != 10 || p.live.Load() == live || len(p.held()) != 0 {
			t.Errorf("%d groups, holds %v", len(p.port.groups), p.held())
		}
		p.has(t, 810)
		if _, final := live.Spent(); !final {
			t.Error("a ticket of the grant before is still held")
		}
		p.counts(t, 700, 2<<30) // the first grant paid for six groups and a renewal
	})
}

func TestARenewalOutlastsAnOutage(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		go p.Run(ctx, p.lane)
		sends := p.sends
		p.sends = func(*r2transport.Ticket) error { time.Sleep(time.Minute); return errors.New("no storage") }
		answers := make(chan Answer, 2)
		for n := 1; n <= 2; n++ {
			go func() { answers <- p.change(t, n) }()
			time.Sleep(time.Second)
		}
		again := func(after time.Duration) {
			time.Sleep(after)
			synctest.Wait()
			p.sends = sends
			if err := p.lane.Retry(ctx); err != nil {
				t.Fatal(err)
			}
		}
		again(20 * time.Minute) // the grant is over, with one group in the lane and one waiting
		want(t, <-answers, Released, 2, 2)
		want(t, <-answers, Released, 4, 2)
		time.Sleep(time.Hour)
		synctest.Wait()
		p.sends = func(*r2transport.Ticket) error { return errors.New("no storage") }
		go func() { answers <- p.change(t, 3) }()
		again(20 * time.Minute) // now it is the renewal that holds the lane, and the next grant's time runs from its opening
		want(t, <-answers, Released, 6, 2)
	})
}

// refusing is a database that refuses writes until why is io.EOF.
type refusing struct {
	Local
	why      *atomic.Value
	renewals *[]string // the IDs of each try
}

func (f refusing) Write(ctx context.Context, w store.Write) (store.Stored, error) {
	if w.Command.Type == RenewType {
		*f.renewals = append(*f.renewals, fmt.Sprint(w.Command.ID, w.Records[0]["id"]))
	}
	if why := f.why.Load(); why != io.EOF {
		return store.Stored{}, why.(error)
	}
	return f.Local.Write(ctx, w)
}

func TestARenewalThatFailsIsTriedAgain(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		go p.Run(ctx, p.lane)
		refuse := new(atomic.Value)
		refuse.Store(errors.New("no write"))
		var renewals []string
		p.lane.db = refusing{p.lane.db, refuse, &renewals}
		if _, err := p.lane.Submit(ctx, command(1, "project.change", "a"), change(1, 1)); err == nil {
			t.Fatal("written")
		}
		holds := func(n int, why string) {
			t.Helper()
			if synctest.Wait(); len(p.held()) != n || !strings.Contains(p.held()[n-1].Error(), why) {
				t.Fatalf("%d times: %v", n, p.held())
			}
		}
		p.has(t, 810) // no room is lost, and what this asks for starts a renewal
		holds(1, "no write, again in 30s")
		p.has(t, 810) // its ticket is held for the next try
		refuse.Store(errors.New("no write"))
		p.needs(always(r2transport.Room{Bytes: 180 * mib}))
		time.Sleep(30 * time.Second)
		holds(2, "the ticket held for the renewal, again in 1m0s")
		time.Sleep(59 * time.Second)
		holds(2, "")
		refuse.Store(store.ErrUnclear) // and nothing was committed
		p.needs(always(fits))
		time.Sleep(time.Second)
		holds(3, "ended as OUTCOME_UNRESOLVED, again in 2m0s")
		refuse.Store(io.EOF)
		live, unopened := p.live.Load(), errors.New("no plan")
		p.needs(func(later int) (r2transport.Room, error) { return fits, []error{nil, unopened}[later] })
		time.Sleep(2 * time.Minute) // the new grant is published, and can't be opened: that alone is tried again
		holds(4, "no plan, again in 4m0s")
		time.Sleep(4 * time.Minute)
		holds(5, "no plan, again in 5m0s")
		p.needs(always(fits))
		if k, _, err := p.try(ctx); err != nil {
			t.Fatal(err)
		} else {
			p.Give(k)
		}
		p.has(t, 710) // the renewal used 100 of its ticket, so another is held now
		time.Sleep(5 * time.Minute)
		if synctest.Wait(); len(p.port.groups) != 2 || p.live.Load() == live || len(p.held()) != 5 {
			t.Fatalf("%d groups, holds %v", len(p.port.groups), p.held())
		}
		if len(renewals) != 3 || len(slices.Compact(renewals)) != 1 {
			t.Errorf("a renewal could be saved twice, under other IDs: %v", renewals)
		}
		w := issue(2, 30<<30-1) // one byte is left, and not the next 1 GiB
		p.submit(t, ctx, w.Command, func(*store.View) (store.Write, error) { return store.Write{Records: w.Records, Events: w.Events}, nil })
		time.Sleep(time.Hour)
		if p.live.Load().Reserve(r2transport.Room{Bytes: 1}, 0); len(p.port.groups) != 3 {
			t.Fatal(len(p.port.groups))
		}
		holds(6, ErrStorageFull.Error())
	})
}

// With a renewal's ticket that has to grow, and no room for the larger one, only a new grant helps.
func TestALargerRenewalGetsItsGrant(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		go p.Run(ctx, p.lane)
		want(t, p.change(t, 1), Released, 2, 2)
		part, _ := p.live.Load().Reserve(r2transport.Room{Requests: 7000}, 0)
		p.needs(func(later int) (r2transport.Room, error) {
			return r2transport.Room{Bytes: 150 * mib, Writes: 1, Requests: 1000 + 5000*later}, nil
		})
		want(t, p.change(t, 2), Released, 4, 2)
		part.Release()
	})
}

// Who still asks an earlier grant is sent to the live one at once, and can't hide that a renewal is due. Nobody waits for
// a control grant.
func TestAnotherGrantHidesNothing(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		before, room := p.live.Load(), r2transport.Room{Bytes: 100 * mib}
		p.port.set(nil)
		p.saves(t, issue(2, 1023*mib))
		if err := p.opens(p.Grants, 2); err != nil {
			t.Fatal(err)
		}
		live := p.live.Load()
		asks := func(a *r2transport.Account, r r2transport.Room, large, woken bool) {
			t.Helper()
			a.Reserve(r2transport.Room{Bytes: 809 * mib}, 0)
			a.Reserve(r2transport.Room{Bytes: 150 * mib}, 0)
			more := p.Meter.More()
			_, err := a.Reserve(r, 0)
			select {
			case <-more:
			default:
				woken = !woken
			}
			if !errors.Is(err, r2transport.ErrNoRoom) || errors.Is(err, r2transport.ErrTooLarge) != large || !woken || !live.lacks.Load() {
				t.Errorf("%+v: woken %v, noted %v: %v", r, woken, live.lacks.Load(), err)
			}
		}
		asks(live.Account, room, false, false)
		asks(before.Account, room, false, true)
		asks(before.Account, r2transport.Room{Bytes: 811 * mib}, true, false)
		asks(control(t, p.Grants), room, true, false)
		go p.Run(ctx, p.lane)
		if synctest.Wait(); p.live.Load() == live || p.all.Bytes != 1023*mib || len(p.port.groups) != 3 {
			t.Fatal("not renewed, or not by one like it")
		}
		if _, err := p.live.Load().Reserve(room, 0); err != nil {
			t.Error(err)
		}
		p.asked <- struct{}{} // one that is left over
		if synctest.Wait(); len(p.port.groups) != 3 {
			t.Error("renewed for a grant that is gone")
		}
	})
}

// counts checks what counts against the storage: so many MiB that old grants stored, and the open grants in full.
func (p *funds) counts(t *testing.T, stored, grants int64) {
	t.Helper()
	p.snap.Read(func(v *store.View) error {
		if s, open, err := v.Storage(bg); s != stored*mib || open != grants || err != nil {
			t.Errorf("%d MiB stored and %d MiB open: %v", s/mib, open/mib, err)
		}
		return nil
	})
}

// renews has something ask for a new grant.
func (p *funds) renews(t *testing.T) {
	t.Helper()
	live := p.live.Load()
	p.ask(live)
	if synctest.Wait(); p.live.Load() == live {
		t.Fatal("not renewed", p.held())
	}
}

func TestAnOldGrantCountsUntilItIsOver(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		running, stop := context.WithCancel(ctx)
		go p.Run(running, p.lane)
		part, _ := p.live.Load().Reserve(r2transport.Room{Bytes: 100 * mib, Writes: 1, Requests: 1}, 0)
		p.renews(t)
		p.renews(t) // the first grant's time isn't over
		p.counts(t, 0, 3<<30)
		time.Sleep(time.Hour)
		p.renews(t) // a part of the first is still open
		p.counts(t, 100, 3<<30)
		pay(part, 10)
		part.Release()
		time.Sleep(time.Hour)
		stop()
		synctest.Wait()
		// A renewal that isn't saved forgets no grant, and one that nobody heard of has retired them.
		db, no, tries := p.lane.db, new(atomic.Value), []string{}
		no.Store(errors.New("no write"))
		p.lane.db = refusing{db, no, &tries}
		if err := p.renew(ctx, p.lane, tid("stg", 91), tid("cmd", 991)); err == nil || len(tries) != 1 {
			t.Fatal("saved")
		}
		p.lane.db, p.sends = db, func(*r2transport.Ticket) error { return nil }
		for n := range int64(2) {
			if err := p.renew(ctx, p.lane, tid("stg", 92+int(n)), tid("cmd", 992+int(n))); err != nil || n == 1 && len(p.old) != 0 {
				t.Fatal(err, len(p.old), "old grants are kept in mind")
			}
			p.counts(t, 310, (2+n)<<30)
		}
	})
}

func TestOrdinaryWorkGoesOnGrantAfterGrant(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.sends = func(k *r2transport.Ticket) error { return pay(k.First, 1) }
		go p.Run(ctx, p.lane)
		for n := 1; n <= 34; n++ {
			p.change(t, n)
			time.Sleep(10 * time.Minute)
		}
		if p.counts(t, 64, 2<<30); len(p.held()) != 0 {
			t.Error(p.held())
		}
	})
}

func TestARenewalMayFreeWhatItNeeds(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		w := issue(2, 30<<30-1<<29) // beside two more, the next 1 GiB only fits once an old one is retired
		p.submit(t, ctx, w.Command, func(*store.View) (store.Write, error) { return store.Write{Records: w.Records, Events: w.Events}, nil })
		go p.Run(ctx, p.lane)
		for range 2 {
			time.Sleep(time.Hour)
			p.renews(t)
		}
		if p.counts(t, 200, 63<<29); len(p.held()) != 0 {
			t.Error(p.held())
		}
	})
}

func TestARenewalRetiresFortyGrants(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		var all store.Write
		for n := range 41 {
			old := &grant{record: p.live.Load().record, Grant: p.live.Load().Grant}
			old.ID = tid("stg", 100+n)
			w := issue(100+n, 1<<30)
			all.Command, all.Records, all.Events = w.Command, append(all.Records, w.Records...), append(all.Events, w.Events...)
			old.Account, _ = p.Adapter.Open(old.Grant)
			p.old = append(p.old, old)
		}
		p.port.set(nil)
		p.saves(t, all)
		time.Sleep(time.Hour)
		var w store.Write
		err := p.snap.Read(func(v *store.View) (err error) { w, err = p.next(ctx, v, tid("stg", 99)); return err })
		most, err2 := w.Most()
		if err := errors.Join(err, err2); err != nil || len(w.Records) != 41 || most.New > renewalWrites.New || most.Old > renewalWrites.Old {
			t.Errorf("%d records, %+v, %v", len(w.Records), most, err)
		}
	})
}

// lists charges a part for so many pages of a list.
func lists(part *r2transport.Account, pages int) error {
	for range pages {
		ended, err := part.Charge(r2transport.Request{Method: "GET", Query: url.Values{"prefix": {"a/"}}})
		if err != nil {
			return err
		}
		ended(r2transport.Record{Status: 503})
	}
	return nil
}

func TestTheFirstGrantPaysForThePlan(t *testing.T) {
	unopened(t, func(t *testing.T, ctx context.Context, p *funds) {
		planned, away := false, errors.New("away")
		p.needs(func(int) (r2transport.Room, error) {
			if !planned {
				return r2transport.Room{}, ErrNoPlan
			}
			return fits, nil
		})
		if err := p.opens(p.Grants, 1); !errors.Is(err, ErrNoPlan) {
			t.Error("nobody can plan: ", err)
		}
		var part *r2transport.Account
		p.Measure = func(_ context.Context, a *r2transport.Account) error {
			part = a
			return errors.Join(lists(a, 1), away)
		}
		if err := p.opens(p.Grants, 1); !errors.Is(err, away) {
			t.Fatal(err)
		}
		if err := p.opens(p.Grants, 2); err == nil || !strings.Contains(err.Error(), "is not published") {
			t.Error("it goes on with another grant: ", err)
		}
		if err := lists(part, 1); err == nil {
			t.Error("the plan's room is still set aside")
		}
		if _, err := p.Meter.Charge("factory", r2transport.Request{Key: "a/x"}); !errors.Is(err, r2transport.ErrNoGrant) {
			t.Error("somebody uses the grant before there is a plan: ", err)
		}
		p.submit(t, ctx, command(1, "project.change", "a"), change(1, 1), ErrNoPlan)
		time.Sleep(20 * time.Minute) // the grant's own time is over, and what was set aside is not
		p.Measure = func(_ context.Context, a *r2transport.Account) error { planned = true; return lists(a, 1) }
		if err := p.opens(p.Grants, 1); err != nil {
			t.Fatal(err)
		}
		p.Measure = func(context.Context, *r2transport.Account) error { t.Error("planned again"); return nil }
		go p.Run(ctx, p.lane)
		want(t, p.change(t, 1), Released, 3, 2) // after a renewal
		if p.has(t, 710); len(p.held()) != 0 {
			t.Error(p.held())
		}
	})
}

func TestTheFirstPlansRoomIsBesideTheRenewals(t *testing.T) {
	largest := r2transport.Room{Bytes: 192 * mib, Writes: 800, Requests: 8000}
	for pause, bound := range map[time.Duration]r2transport.Room{time.Minute: largest, time.Second: fits} { // the grant is over at the end, or not
		unopened(t, func(t *testing.T, ctx context.Context, p *funds) {
			calls := 0
			p.Bound = func(_ *store.View, writes ...store.Size) (r2transport.Room, error) {
				if !slices.Equal(writes, []store.Size{renewalWrites, renewalWrites}) {
					t.Error("the first renewal has a ticket for ", writes)
				}
				if calls < 16 {
					return r2transport.Room{}, ErrNoPlan
				}
				return bound, nil
			}
			p.Measure = func(_ context.Context, part *r2transport.Account) error {
				calls++
				return errors.Join(lists(part, 64), []error{errors.New("away"), nil}[calls/16])
			}
			p.port.set(nil)
			p.saves(t, issue(2, 200*mib))
			if err := p.opens(p.Grants, 2); !errors.Is(err, r2transport.ErrTooLarge) || calls != 0 {
				t.Error("a grant that can't pay for the first plan: ", err)
			}
			var err error
			for range 16 {
				err = p.opens(p.Grants, 1)
				time.Sleep(pause)
			}
			if err != nil || calls != 16 || p.renewal == nil || p.begun != nil {
				t.Errorf("%v, %d calls", err, calls)
			}
			if bound == fits {
				p.has(t, 810) // what was set aside for planning is free again
			}
		})
	}
}

func TestALargeGroupIsRefusedBeforeItIsCommitted(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		var asked [][]store.Size
		plan, size := &Planner{files: 1, Position: func() uint64 { return 0 }}, int64(0)
		p.Bound = func(v *store.View, writes ...store.Size) (r2transport.Room, error) { // as if the database were at least so large
			asked = append(asked, writes)
			now, err := v.Size()
			room, err2 := plan.Bound(v, append([]store.Size{{New: max(size-now, 0)}}, writes...)...)
			return room, errors.Join(err, err2)
		}
		p.sends = func(k *r2transport.Ticket) error { return pay(k.First, 1) }
		p.submit(t, ctx, command(1, "project.change", "a"), func(*store.View) (store.Write, error) {
			w := project(1, 1)
			w.Records[0]["name"] = strings.Repeat("x", 70*mib)
			return w, nil
		}, r2transport.ErrTooLarge)
		text, err := os.ReadFile("../../docs/explanation/persistence-and-durability.md")
		if err != nil || !strings.Contains(string(text), "one record up to about 181, because the renewal's ticket has to fit as well") {
			t.Error("the documentation names another size of the database: ", err)
		}
		size = 182 * mib
		p.change(t, 1, r2transport.ErrTooLarge)
		if g, err := p.pub.committed(ctx); err != nil || g.Last != 0 {
			t.Fatalf("something was committed: %+v, %v", g, err)
		}
		size = 181 * mib
		want(t, p.change(t, 1), Released, 2, 2)
		w := project(1, 1)
		w.Command = command(1, "project.change", "a")
		most, err := w.Most()
		if err := errors.Join(err, p.renew(ctx, p.lane, tid("stg", 90), tid("cmd", 990))); err != nil {
			t.Fatal(err)
		}
		n := len(asked) - 1 // what the renewal asked for
		if !slices.Equal(asked[n-2], []store.Size{most}) || !slices.Equal(asked[n-1], []store.Size{most, renewalWrites}) || len(asked[n]) != 1 || asked[n][0].Old < 1<<16 {
			t.Errorf("asked for %v, and the group writes %v", asked, most)
		}
	})
}
