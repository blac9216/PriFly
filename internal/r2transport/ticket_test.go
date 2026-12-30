package r2transport

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestATicketHoldsTheRetryReserveApart(t *testing.T) {
	a := opened(t, func(*Grant) {})
	most := Room{192 << 20, 832, 8000}
	for _, r := range []Room{{192<<20 + 1, 1, 1}, {1, 833, 1}, {1, 1, 8001}, {-1, 1, 1}, {1, -1, 1}, {1, 1, -1}, {1<<63 - 1, 1, 1}} {
		if k, err := a.Ticket(r); !errors.Is(err, ErrTooLarge) || k != nil || a.left != a.all {
			t.Errorf("%+v: %v, left %+v", r, err, a.left)
		}
	}
	k, err := a.Ticket(most)
	if err != nil || a.left != a.all.less(Room{256 << 20, 1024, 8192}) || k.First.left != most || k.Retry.left != (Room{64 << 20, 192, 192}) {
		t.Fatalf("%v, left %+v", err, a.left)
	}
	if second, err := a.Ticket(most); !errors.Is(err, ErrNoRoom) || second != nil || a.left != a.all.less(Room{256 << 20, 1024, 8192}) {
		t.Errorf("a second that doesn't fit the grant: %v, left %+v", err, a.left)
	}
	if _, err := k.First.Reserve(most, 0); err != nil { // the first round takes everything, and gives nothing back
		t.Fatal(err)
	}
	if err := charge(k.First, put("a/x", 0)); !errors.Is(err, ErrNoRoom) || k.Retry.left != (Room{64 << 20, 192, 192}) {
		t.Errorf("a first round used the reserve: %v, %+v", err, k.Retry.left)
	}
	k.Release()
	if a.left != a.all.less(most) {
		t.Errorf("a step that is still open was given back: %+v", a.left)
	}
	a = opened(t, func(*Grant) {})
	k, err = a.Ticket(most)
	if err := errors.Join(err, charge(k.First, put("a/x", 7)), charge(k.Retry, put("a/x", 5))); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		k.Release()
	}
	if a.left != a.all.less(Room{12, 2, 2}) || *a.out != 2 { // the two requests whose end nobody told
		t.Errorf("left %+v, %d open", a.left, *a.out)
	}
}

func TestAGrantTellsWhenANewOneWouldHelp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a *Account
		var told []Room
		g, ad := full("g"), &Adapter{Name: "a1", Generation: 7}
		g.Room = Room{100, 10, 20} // smaller than a new one may be
		ad.Short = func(of *Account, r Room) bool {
			if told = append(told, r); of != a || !of.mu.TryLock() {
				t.Error("told of another account, or while the grant is locked")
				return false
			}
			of.mu.Unlock()
			return r.Requests != 12
		}
		a, err := ad.Open(g)
		if err != nil {
			t.Fatal(err)
		}
		ask := func(of *Account, r Room, each int, want ...Room) {
			t.Helper()
			told = nil
			large := r.Bytes > a.most.Bytes || r.Writes > a.most.Writes || r.Requests > a.most.Requests || r.Requests == 12
			if _, err := of.Reserve(r, each); !errors.Is(err, ErrNoRoom) || errors.Is(err, ErrTooLarge) != large || !slices.Equal(told, want) {
				t.Errorf("%+v: %v, told %+v", r, err, told)
			}
		}
		part, err := a.Reserve(Room{90, 9, 9}, 0)
		if err != nil || told != nil {
			t.Fatal(err, told)
		}
		ask(part, Room{91, 1, 1}, 0) // not asked of the grant
		for _, r := range []Room{{1<<30 + 1, 1, 1}, {1, 4097, 1}, {1, 1, 10_001}, {-1, 1, 1}, {11, -1, 1}, {11, 1, -1}} {
			ask(a, r, 0)
		}
		ask(a, Room{1, 1, 1}, -1)
		for _, r := range []Room{{1 << 30, 4096, 10_000}, {11, 1, 1}, {1, 2, 1}, {1, 1, 12}} {
			ask(a, r, 0, r)
		}
		g.ID, g.Class = "c", Control // a new one of its class has other limits
		if a, err = ad.Open(g); err != nil {
			t.Fatal(err)
		}
		for _, r := range []Room{{768<<20 + 1, 1, 1}, {1, 3073, 1}, {1, 1, 24_577}} {
			ask(a, r, 0)
		}
		ask(a, Room{768 << 20, 3072, 24_576}, 0, Room{768 << 20, 3072, 24_576})
		time.Sleep(10 * time.Minute)
		ask(a, Room{0, 0, 1}, 0, Room{0, 0, 1})
	})
}
