package r2transport

import (
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func full(id string) Grant {
	return Grant{ID: id, Generation: 7, Adapter: "a1", Class: Ordinary, Prefixes: []string{"a/", "db/"}, Room: Room{1 << 30, 4096, 10_000}, Until: time.Now().Add(10 * time.Minute)}
}

func opened(t *testing.T, change func(*Grant)) *Account {
	t.Helper()
	g := full("g")
	change(&g)
	a, err := (&Adapter{Name: "a1", Generation: 7}).Open(g)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func put(key string, size int) Request {
	return Request{Method: "PUT", Key: key, Body: make([]byte, size)}
}

func charge(a *Account, r Request) error { _, err := a.Charge(r); return err }

func TestAGrantIsForOneAdapterOnce(t *testing.T) {
	a, control := &Adapter{Name: "a1", Generation: 7}, Room{768 << 20, 3072, 24_576}
	for name, change := range map[string]func(*Grant){
		"no ID":                 func(g *Grant) { g.ID = "" },
		"no class":              func(g *Grant) { g.Class, g.Room = "", Room{} },
		"no prefix":             func(g *Grant) { g.Prefixes = nil },
		"every prefix":          func(g *Grant) { g.Prefixes = append(g.Prefixes, "") },
		"no adapter":            func(g *Grant) { g.Adapter = "" },
		"an earlier start's":    func(g *Grant) { g.Adapter = "a0" },
		"another generation":    func(g *Grant) { g.Generation = 6 },
		"an unclaimed standby":  func(g *Grant) { g.Class, g.Adapter, g.Room = Standby, "", control },
		"too many bytes":        func(g *Grant) { g.Bytes++ },
		"too many writes":       func(g *Grant) { g.Writes++ },
		"too many requests":     func(g *Grant) { g.Requests++ },
		"control's bytes":       func(g *Grant) { g.Class, g.Room = Control, Room{control.Bytes + 1, 1, 1} },
		"control's writes":      func(g *Grant) { g.Class, g.Room = Control, Room{1, control.Writes + 1, 1} },
		"control's requests":    func(g *Grant) { g.Class, g.Room = Control, Room{1, 1, control.Requests + 1} },
		"standby's bytes":       func(g *Grant) { g.Class, g.Until, g.Room = Standby, time.Time{}, Room{control.Bytes + 1, 1, 1} },
		"a standby with a time": func(g *Grant) { g.Class, g.Room = Standby, control },
		"no time":               func(g *Grant) { g.Until = time.Time{} },
		"less than nothing":     func(g *Grant) { g.Bytes = -1 },
		"over":                  func(g *Grant) { g.Until = time.Now() },
		"too long":              func(g *Grant) { g.Until = g.Until.Add(time.Second) },
	} {
		g := full("g")
		if change(&g); g.ID != "" {
			g.ID = name
		}
		if _, err := a.Open(g); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if _, err := (&Adapter{Generation: 7}).Open(Grant{ID: "g", Generation: 7, Class: Standby, Prefixes: []string{"a/"}}); err == nil {
		t.Error("an adapter without a name opened a grant without one")
	}
	for i, id := range []string{"g", "g", "h", "control", "standby", "too long"} {
		g := full(id)
		if class := map[string]Class{"control": Control, "standby": Standby}[id]; class != "" {
			if g.Class, g.Room = class, control; class == Standby {
				g.Until = time.Time{} // it has none before its claim
			}
		} // "too long" was refused above, which doesn't use a grant up
		if _, err := a.Open(g); (err == nil) != (i != 1) {
			t.Errorf("grant %d: %v", i, err)
		}
	}
}

// Nobody knows how long a standby grant waits, so its time runs from its claim.
func TestAStandbyGrantsTimeBeginsWithItsClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := full("s")
		g.Class, g.Room, g.Until = Standby, Room{100, 1, 10}, time.Time{}
		a, err := (&Adapter{Name: "a1", Generation: 7}).Open(g)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(24 * time.Hour)
		part, err := a.Reserve(Room{40, 1, 1}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if a.Holds(g.Room) || !a.Holds(Room{60, 0, 9}) || (&Ticket{First: a, Retry: part}).Holds(Room{}) {
			t.Error("it holds what is reserved, or a ticket without its reserve is enough")
		}
		if part.Release(); a.Holds(Room{101, 0, 0}) || !a.Holds(g.Room) {
			t.Error("it holds what it has")
		}
		if _, final := a.Spent(); final {
			t.Error("a final sum before the claim")
		}
		now := time.Now()
		for _, bad := range []time.Time{{}, now, now.Add(grantLife + 1)} {
			if a.Claimed(bad) == nil {
				t.Error("claimed until", bad)
			}
		}
		if part.Claimed(now.Add(time.Minute)) == nil || a.Claimed(now.Add(time.Minute)) != nil || a.Claimed(now.Add(2*time.Minute)) == nil {
			t.Error("only a whole grant, once")
		}
		time.Sleep(time.Minute)
		if _, err := a.Reserve(Room{}, 0); !errors.Is(err, ErrNoRoom) {
			t.Error("after its time:", err)
		}
		if used, final := a.Spent(); used != (Room{}) || !final {
			t.Error(used, final)
		}
	})
}

func TestEverySendIsChargedWhole(t *testing.T) {
	var given []string
	a := opened(t, func(g *Grant) { g.Room, given = Room{10, 2, 5}, g.Prefixes })
	given[0] = "b/" // too late
	for i, c := range []struct {
		r    Request
		left Room // or none, if it is refused
	}{
		{put("a/x", 11), Room{}},
		{put("b/x", 1), Room{}},
		{Request{Method: "GET", Query: query("prefix=b/")}, Room{}},
		{Request{Method: "GET", Query: query("prefix=db/1")}, Room{10, 2, 4}},
		{put("a/x", 4), Room{6, 1, 3}},
		{put("a/x", 4), Room{2, 0, 2}}, // the same again
		{put("a/x", 0), Room{}},
		{Request{Method: "HEAD", Key: "a/x"}, Room{2, 0, 1}},
		{Request{Method: "GET", Key: "db/x"}, Room{2, 0, 0}},
		{Request{Method: "GET", Key: "db/x"}, Room{}},
	} {
		before := a.left
		ended, err := a.Charge(c.r)
		if c.left == (Room{}) {
			if !errors.Is(err, ErrNoRoom) || a.left != before {
				t.Errorf("request %d: %v, left %+v", i, err, a.left)
			}
			continue
		}
		if err != nil || a.left != c.left {
			t.Fatalf("request %d: %v, left %+v", i, err, a.left)
		}
		if ended(Record{Err: errors.New("no answer")}); a.left != c.left {
			t.Errorf("request %d came back: %+v", i, a.left)
		}
	}
}

func TestALostAnswerStaysCharged(t *testing.T) {
	w, a := newWorld(t), opened(t, func(g *Grant) { g.Room = Room{10, 2, 3} })
	w.Charge = func(_ string, r Request) (func(Record), error) { return a.Charge(r) }
	w.answer = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	for i, r := range []Request{put("a/x", 4), put("a/x", 7), {Method: "GET", Key: "a/x"}, {Method: "GET", Query: query("list-type=2&prefix=a/")}} {
		if _, _, _, err := w.send(t, "factory", r); errors.Is(err, ErrNoRoom) != (i == 1) || errors.Is(err, ErrNoAnswer) != (i != 1) {
			t.Errorf("request %d: %v", i, err)
		}
	}
	if a.left != (Room{6, 1, 0}) || len(w.came) != 3 {
		t.Errorf("left %+v, %d arrived", a.left, len(w.came))
	}
}

func TestAPartKeepsItsRoom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := opened(t, func(g *Grant) { g.Room = Room{100, 10, 20} })
		for i, r := range []Room{{101, 1, 1}, {1, 11, 1}, {1, 1, 21}, {-1, 1, 1}, {1, 1, 1}} {
			if _, err := a.Reserve(r, -(i / 4)); !errors.Is(err, ErrNoRoom) || a.left != (Room{100, 10, 20}) {
				t.Errorf("%+v: %v, left %+v", r, err, a.left)
			}
		}
		ticket, err := a.Reserve(Room{60, 6, 12}, 0)
		step, err2 := ticket.Reserve(Room{30, 3, 6}, 1)
		if err != nil || err2 != nil || a.left != (Room{40, 4, 8}) || ticket.left != (Room{30, 3, 6}) {
			t.Fatalf("%v, %v, left %+v and %+v", err, err2, a.left, ticket.left)
		}
		for i, r := range []Request{put("a/x", 10), put("a/x", 1), put("a/y", 21), put("c/x", 1), put("a/y", 5), {Method: "GET", Key: "a/x"}, {Method: "GET", Key: "a/z"}} {
			err := charge(step, r)
			if refused := i >= 1 && i <= 3; errors.Is(err, ErrNoRoom) != refused || (err == nil) == refused {
				t.Fatalf("request %d: %v", i, err)
			}
		}
		if step.left != (Room{15, 1, 2}) || a.left != (Room{40, 4, 8}) {
			t.Errorf("left %+v and %+v", step.left, a.left)
		}
		time.Sleep(10 * time.Minute) // the grant is over, but not what was reserved before
		_, late := a.Reserve(Room{1, 0, 1}, 0)
		direct := charge(a, Request{Method: "GET", Key: "a/x"})
		_, inside := ticket.Reserve(Room{1, 0, 1}, 0)
		if err := charge(step, put("a/z", 1)); err != nil || inside != nil || !errors.Is(late, ErrNoRoom) || !errors.Is(direct, ErrNoRoom) {
			t.Errorf("after the deadline: %v, %v, %v, %v", err, inside, late, direct)
		}
		for range 2 {
			step.Release()
		}
		if ticket.left != (Room{30 - 1 + 14, 3 + 0, 6 - 1 + 1}) {
			t.Errorf("given back: %+v", ticket.left)
		}
		if err := charge(step, put("a/w", 0)); !errors.Is(err, ErrNoRoom) {
			t.Errorf("after its release: %v", err)
		}
		if _, err := step.Reserve(Room{}, 0); !errors.Is(err, ErrNoRoom) {
			t.Errorf("a part of what was released: %v", err)
		}
	})
}

func TestAPartOfAPart(t *testing.T) {
	a := opened(t, func(g *Grant) { g.Room = Room{100, 10, 20} })
	ticket, err := a.Reserve(Room{60, 6, 12}, 1)
	step, err2 := ticket.Reserve(Room{30, 3, 6}, 0)
	other, err3 := ticket.Reserve(Room{10, 2, 2}, 0)
	if err := errors.Join(err, err2, err3, charge(step, put("a/x", 2))); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Room{{21, 0, 0}, {0, 2, 0}, {0, 0, 5}} {
		if _, err := ticket.Reserve(r, 0); !errors.Is(err, ErrNoRoom) {
			t.Errorf("%+v, more than the ticket has left: %v", r, err)
		}
	}
	twice := func(key string) {
		for i, part := range []*Account{step, other, ticket} {
			if err := charge(part, put(key, 0)); !errors.Is(err, ErrNoRoom) {
				t.Errorf("%s sent twice where once is allowed, by %d: %v", key, i, err)
			}
		}
	}
	twice("a/x")
	ticket.Release() // before its steps, which keep their room and its limit
	if err := charge(step, put("a/y", 3)); err != nil || a.left != (Room{60, 5, 12}) {
		t.Errorf("%v, left %+v", err, a.left)
	}
	twice("a/y")
	other.Release()
	if step.Release(); a.left != (Room{95, 8, 18}) {
		t.Errorf("at the end, left %+v", a.left)
	}
}

func TestFourSendersAtOnce(t *testing.T) {
	adapter, a := &Adapter{Name: "a1", Generation: 7}, opened(t, func(g *Grant) { g.Room = Room{9000, 3000, 3000} })
	var sent, opens atomic.Int64
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			if _, err := adapter.Open(full("g")); err == nil {
				opens.Add(1)
			}
			for range 2000 {
				if part, err := a.Reserve(Room{3, 1, 1}, 0); err == nil {
					if charge(part, put("a/x", 1)) == nil {
						sent.Add(1)
					}
					part.Release()
				}
				if charge(a, put("a/x", 1)) == nil {
					sent.Add(1)
				}
				if part, err := a.Reserve(Room{1, 0, 0}, 0); err == nil {
					part.Release() // unused
				}
			}
		})
	}
	if all.Wait(); sent.Load() != 3000 || opens.Load() != 1 || a.left != (Room{6000, 0, 0}) {
		t.Errorf("sent %d, opened %d times, left %+v", sent.Load(), opens.Load(), a.left)
	}
}
