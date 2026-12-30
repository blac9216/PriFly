package publication

import (
	"errors"
	"reflect"
	"strings"
	"sync"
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

// Only a published grant opens, and its time runs from then.
func TestOnlyAPublishedGrantOpens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := start(t)
		defer func() { r.snap.Read((*store.View).Discard) }()
		g := &Grants{Adapter: &r2transport.Adapter{Name: "x", Generation: 7}, Meter: &r2transport.Meter{}, Clients: []string{"factory", "litestream"}, Bound: func(*store.View, int) (r2transport.Room, error) { return fits, nil }}
		opens := func(n int) error {
			return r.snap.Read(func(v *store.View) error { return g.Open(bg, v, tid("stg", n)) })
		}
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
			if err := opens(n); err == nil || !strings.Contains(err.Error(), "is not published") {
				t.Fatalf("a grant that is only saved: %v", err)
			}
			c, err := r.pub.committed(bg)
			if err := errors.Join(err, r.pub.publish(bg, c, nil)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			unknown, known := errors.New("no plan"), g.Bound
			g.Bound = func(*store.View, int) (r2transport.Room, error) { return fits, unknown }
			if err := opens(n); !errors.Is(err, unknown) {
				t.Errorf("nobody knows what a renewal needs: %v", err)
			}
			g.Bound = known
			more := g.Meter.More()
			if err := opens(n); err != nil {
				t.Fatal(err)
			}
			<-more
			for _, c := range g.Clients {
				if err := spend(c); err != nil {
					t.Errorf("%s: %v", c, err)
				}
			}
		}
		publish(1)
		other := &Grants{Adapter: &r2transport.Adapter{Name: "y", Generation: 7}, Meter: g.Meter, Bound: g.Bound}
		if err := r.snap.Read(func(v *store.View) error { return other.Open(bg, v, tid("stg", 1)) }); err == nil {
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
	g := &Grants{Adapter: &r2transport.Adapter{Name: "x", Generation: 7}, Meter: &r2transport.Meter{}, Bound: func(_ *store.View, later int) (r2transport.Room, error) {
		return r2transport.Room{Bytes: int64(150+20*later) * mib, Writes: 100}, nil
	}}
	opens := func(n int) {
		if err := r.snap.Read(func(v *store.View) error { return g.Open(bg, v, tid("stg", n)) }); err != nil {
			t.Error(err)
		}
	}
	for n := 1; n <= 3; n++ {
		_, err := r.db.Write(bg, issue(n, 1<<30))
		c, err2 := r.pub.committed(bg)
		if err := errors.Join(err, err2, r.pub.publish(bg, c, nil)); err != nil {
			t.Fatal(err)
		}
	}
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
	var both sync.WaitGroup
	both.Go(func() { opens(2) })
	opens(3)
	both.Wait()
	<-g.asked
	for _, other := range []*r2transport.Account{live.Account, control(t, g)} { // it says nothing of the live grant
		if err := lacks(other); !errors.Is(err, r2transport.ErrNoRoom) || errors.Is(err, r2transport.ErrTooLarge) || len(g.asked) != 0 || g.live.Load().lacks.Load() {
			t.Error("another grant lacks room: ", err)
		}
	}
	if _, err := live.Reserve(r2transport.Room{Bytes: 1 << 30}, 0); err != nil {
		t.Error("the grant before still holds a ticket: ", err)
	}
}

// A clock that is set back can't make a grant last longer. (The time in synctest has no reading of Go's own clock.)
func TestAGrantEndsByGosOwnClock(t *testing.T) {
	r := start(t)
	_, err := r.db.Write(bg, issue(1, 1<<30))
	c, err2 := r.pub.committed(bg)
	g := &Grants{Adapter: &r2transport.Adapter{Name: "x", Generation: 7}, Meter: &r2transport.Meter{}, Bound: func(*store.View, int) (r2transport.Room, error) { return fits, nil }}
	err = errors.Join(err, err2, r.pub.publish(bg, c, nil), r.snap.Read(func(v *store.View) error { return g.Open(bg, v, tid("stg", 1)) }))
	if err != nil || reflect.ValueOf(g.live.Load().Account).Elem().FieldByName("until").Field(0).Uint()>>63 != 1 {
		t.Error("the end has no reading of Go's own clock: ", err)
	}
}
