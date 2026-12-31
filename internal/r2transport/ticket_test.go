package r2transport

import (
	"errors"
	"slices"
	"sync"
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

func TestATicketSaysWhatMayBeStored(t *testing.T) {
	for n, writes := range [][]int{nil, {403}, {404}, {412}, {200}, {503}, {0}, {503, 412}, {503, 403}} { // 0 is still under way
		k, _ := opened(t, func(*Grant) {}).Ticket(Room{9, 9, 9})
		round, _, _ := k.Round()
		for _, status := range writes {
			if ended, _ := k.First.Charge(put("a/x", 1)); status != 0 {
				ended(Record{Status: status})
			}
		}
		if k.Over("a/x") != (n > 3) || !errors.Is(charge(k.First, put("a/x", 1)), ErrNoRoom) || !errors.Is(charge(round.Retry, put("a/x", 1)), ErrNoRoom) {
			t.Error(writes)
		}
	}
}

func TestATicketGrows(t *testing.T) {
	a := opened(t, func(*Grant) {})
	k, err := a.Ticket(Room{100, 1, 10})
	a.Reserve(Room{Requests: a.left.Requests - 1000}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		to, first Room
		want      error
	}{
		{Room{150, 1, 20}, Room{150, 1, 20}, nil}, {Room{90, 3, 5}, Room{150, 3, 20}, nil}, {Room{160, 2, 5}, Room{160, 3, 20}, nil}, {Room{Bytes: -1}, Room{160, 3, 20}, ErrTooLarge},
		{Room{Bytes: 256 << 20}, Room{160, 3, 20}, ErrTooLarge}, {Room{Requests: 8000}, Room{160, 3, 20}, ErrNoRoom},
	} {
		if err := k.Grow(c.to); !errors.Is(err, c.want) || k.First.left != c.first || k.First.all != c.first || k.whole.all != Whole(c.first) || k.whole.left != (Room{}) {
			t.Fatalf("to %+v: %v, first %+v of %+v", c.to, err, k.First.left, k.whole.all)
		}
	}
	var others sync.WaitGroup
	others.Go(func() { // they use the grant meanwhile, for the race detector
		for range 100 {
			a.Reserve(Room{Requests: 1}, 0)
		}
	})
	for n := range 100 {
		k.Grow(Room{Requests: n})
	}
	others.Wait()
	if k.Release(); a.left != a.all.less(Room{Requests: a.all.Requests - 900 - 202}) {
		t.Errorf("%+v is left of %+v", a.left, a.all)
	}
	k, _ = a.Ticket(Room{})
	if a.until = time.Now(); !errors.Is(k.Grow(Room{Bytes: 1}), ErrNoRoom) {
		t.Error("a ticket grows after its grant's time")
	}
}
