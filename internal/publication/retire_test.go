package publication

import (
	"context"
	"errors"
	"math"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// before has n's grant published, as another adapter's.
func (p *funds) before(t *testing.T, n int, size int64, adapter string, prefixes ...any) {
	t.Helper()
	w := issue(n, size)
	w.Records[0]["adapter"], w.Records[0]["prefixes"] = adapter, prefixes
	p.submit(t, bg, w.Command, func(*store.View) (store.Write, error) { return store.Write{Records: w.Records, Events: w.Events}, nil })
}

// past is what the test's storage holds, and when the processes that used it ended.
type past struct {
	Gone
	ended  map[string]time.Time // by adapter, or by grant for the adapter "unknown"
	sizes  map[string]int64
	listed []string
	during func()
	more   <-chan struct{} // from while it was listed
}

// after two hours, the requests of adapter w can't arrive any more.
func (p *funds) after() *past {
	s := &past{ended: map[string]time.Time{"w": time.Now()}, sizes: map[string]int64{}, during: func() {}}
	s.SignedFor, s.Ahead = time.Hour, time.Minute
	s.Ended = func(grant, adapter string) (time.Time, error) {
		if adapter == "unknown" {
			adapter = grant
		}
		if at, ok := s.ended[adapter]; ok {
			return at, nil
		}
		return time.Unix(0, 0), errors.New("no proof")
	}
	s.Stored = func(_ context.Context, prefix string) (int64, error) {
		s.listed = append(s.listed, prefix)
		s.more = p.Meter.More()
		s.during()
		return s.sizes[prefix], p.lists(prefix)
	}
	return s
}

func (p *funds) lists(prefix string) error {
	ended, err := p.Meter.Charge(InventoryClient, r2transport.Request{Method: "GET", Query: url.Values{"prefix": {prefix}}})
	if err == nil {
		ended(r2transport.Record{Status: 200})
	}
	return err
}

// takes an inventory, which must keep so many grants and list these prefixes.
func (p *funds) takes(t *testing.T, s *past, kept int, listed ...string) {
	t.Helper()
	s.listed = nil
	still, err := p.Inventory(bg, p.lane, s.Gone)
	if err != nil || len(still) != kept || kept > 0 && (!errors.Is(still[kept-1], ErrStillOpen) || !strings.Contains(still[kept-1].Error(), tid("stg", 5))) || !slices.Equal(s.listed, listed) || p.lists("a/") == nil {
		t.Fatalf("%v, kept %v, listed %v, or its room stays open", err, still, s.listed)
	}
	if len(listed) > 0 {
		<-s.more // whoever waits for room hears of what it gave back
	}
}

func TestAnEarlierAdaptersGrantCountsUntilItIsProvedToBeOver(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.sends = func(*r2transport.Ticket) error { return nil }
		go p.Run(ctx, p.lane)
		s := p.after()
		s.ended["x"], s.ended["v"] = time.Now().Add(-24*time.Hour), time.Time{} // no time is no proof
		p.takes(t, s, 0)                                                        // its own grants aren't looked at
		p.before(t, 2, 1<<30, "w", "a/", "b/")
		p.before(t, 3, 1<<30, "w", "b/")
		p.before(t, 4, 1<<30, "v", "a/")
		p.before(t, 5, 1<<30, "unknown", "a/")
		s.sizes = map[string]int64{"a/": 200 * mib, "b/": 100 * mib}
		time.Sleep(time.Until(s.ended["w"].Add(time.Hour + time.Minute)))
		p.takes(t, s, 4) // a request that was signed last may still be taken
		time.Sleep(time.Second)
		for _, unknown := range [][2]time.Duration{{0, time.Minute}, {time.Hour, 0}, {-time.Hour, time.Minute}, {time.Hour, -time.Minute}} {
			s.SignedFor, s.Ahead = unknown[0], unknown[1]
			p.takes(t, s, 4)
		}
		never := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
		for _, odd := range []Gone{{SignedFor: time.Hour, Ahead: time.Minute}, {SignedFor: time.Hour, Ahead: math.MaxInt64}, {SignedFor: math.MaxInt64, Ahead: time.Minute}, {SignedFor: math.MaxInt64, Ahead: math.MaxInt64}} {
			for _, at := range []time.Time{never, time.Now().AddDate(400, 0, 0), time.Now().Add(time.Hour), s.ended["w"].Add(time.Minute)} {
				odds := *s
				odds.SignedFor, odds.Ahead = odd.SignedFor, odd.Ahead
				odds.Ended = func(string, string) (time.Time, error) { return at, nil }
				p.takes(t, &odds, 4)
			}
		}
		s.SignedFor, s.Ahead = time.Hour, time.Minute
		p.renews(t)
		p.takes(t, s, 2, "a/", "b/")
		p.counts(t, 0, 6<<30) // only the next renewal retires them
		p.renews(t)           // and an own one, which was replaced before
		p.counts(t, 300, 4<<30)
		p.takes(t, s, 2)
		s.sizes["b/"], s.ended["v"], s.ended[tid("stg", 5)] = 0, s.ended["w"], s.ended["w"]
		time.Sleep(time.Hour)
		p.takes(t, s, 0, "a/", "b/")
		p.renews(t)
		p.counts(t, 200, 2<<30)
		if p.takes(t, s, 0); len(p.held()) != 0 {
			t.Error(p.held())
		}
	})
}

func TestOnlyAWholeInventoryRetiresGrants(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.sends = func(k *r2transport.Ticket) error { return pay(k.First, 10) }
		go p.Run(ctx, p.lane)
		s := p.after()
		s.sizes["a/"] = 500 * mib
		p.before(t, 2, 1<<30, "w", "a/")
		time.Sleep(2 * time.Hour)
		s.during = func() { s.during = func() {}; p.renews(t) } // an own grant is retired meanwhile: what it stored may be missing from the list
		p.takes(t, s, 0, "a/", "b/")
		p.counts(t, 20, 3<<30)
		time.Sleep(time.Hour)
		if p.renews(t); p.found != nil {
			t.Error("an overtaken inventory is kept")
		}
		p.counts(t, 30, 3<<30)
		p.before(t, 3, 1<<30, "w", "b/")
		for _, size := range []int64{-1, math.MaxInt64, 0} { // the last one's list fails
			p.found = &inventory{} // from before
			s.sizes["b/"] = size
			gone := s.Gone
			if size == 0 {
				gone.Stored = func(context.Context, string) (int64, error) { return 0, r2transport.ErrNoInventory }
			}
			if _, err := p.Inventory(bg, p.lane, gone); !errors.Is(err, r2transport.ErrNoInventory) || p.found != nil {
				t.Error(size, err)
			}
		}
		p.takes(t, s, 0, "a/", "b/")
		found := p.found
		p.renews(t)
		p.snap.Read(func(v *store.View) (err error) { found.stored, _, err = v.Storage(bg); return err })
		p.found = found // as if nothing else said that it is spent
		if p.renews(t); p.found != nil || len(p.held()) != 0 {
			t.Error("grants are retired twice: ", p.held())
		}
	})
}

func TestAnInventoryWaitsForItsRoom(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		s := p.after()
		p.before(t, 2, 1<<30, "w", "a/")
		time.Sleep(2 * time.Hour) // the live grant is over, and nothing else asks for a renewal
		short, stop := context.WithTimeout(ctx, time.Minute)
		defer stop()
		if _, err := p.Inventory(short, p.lane, s.Gone); !errors.Is(err, context.DeadlineExceeded) || len(s.listed) != 0 {
			t.Error("no renewal comes: ", err)
		}
		go p.Run(ctx, p.lane)
		s.during = func() {
			if p.counting.TryLock() {
				t.Error("another can begin meanwhile")
			}
		}
		p.takes(t, s, 0, "a/", "b/")
		live := p.live.Load().ID
		p.before(t, 3, 1<<30, "w", "b/more/", "c/")
		time.Sleep(time.Hour) // the live grant is over, and nothing is waited for
		s.listed = nil
		if _, err := p.Inventory(bg, p.lane, s.Gone); !errors.Is(err, ErrNotNamed) || !strings.HasSuffix(err.Error(), `"c/"`) || s.listed != nil || p.live.Load().ID != live {
			t.Error("a prefix that the live grant doesn't name: ", err)
		}
		p.beside.Store(&r2transport.Room{Bytes: mib, Writes: 1, Requests: 1999}) // so a new grant wouldn't help
		for want, g := range map[error]*Grants{r2transport.ErrTooLarge: p.Grants, r2transport.ErrNoGrant: {Meter: p.Meter}} {
			if _, err := g.room(bg, inventoryRoom); !errors.Is(err, want) {
				t.Error("it waits for nothing: ", err)
			}
		}
	})
}

func TestAnInventoryFreesAFullStorage(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.sends = func(*r2transport.Ticket) error { return nil }
		s := p.after()
		s.ended["w"] = time.Now().Add(-2 * time.Hour)
		p.before(t, 2, 30<<30+1, "w", "a/") // the next 1 GiB doesn't fit beside it
		live := p.live.Load()
		go p.Run(ctx, p.lane)
		p.ask(live)
		for n, size := range []int64{32 << 30, mib} { // it is full by the first inventory too
			synctest.Wait()
			if holds := p.held(); len(holds) != n+1 || !errors.Is(holds[n], ErrStorageFull) || p.live.Load() != live {
				t.Fatal(holds)
			}
			s.sizes["a/"] = size
			p.takes(t, s, 0, "a/", "b/")
			time.Sleep(time.Minute) // the renewal is tried again by itself
		}
		if synctest.Wait(); p.live.Load() == live {
			t.Fatal(p.held())
		}
		p.counts(t, 1, 2<<30)
	})
}

func TestOneRenewalRetiresFortyGrants(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		s, all := p.after(), store.Write{}
		s.ended["w"] = time.Now().Add(-2 * time.Hour)
		for n := range 42 {
			w := issue(100+n, mib)
			if n > 0 { // one is its own
				w.Records[0]["adapter"] = "w"
			}
			all.Records, all.Events = append(all.Records, w.Records...), append(all.Events, w.Events...)
		}
		p.submit(t, ctx, command(900, "project.change", "b"), func(*store.View) (store.Write, error) { return all, nil })
		kept, err := p.Inventory(ctx, p.lane, s.Gone)
		if err != nil || len(kept) != 1 || errors.Is(kept[0], ErrStillOpen) {
			t.Fatal(err, kept)
		}
		old := &grant{record: p.live.Load().record, Grant: p.live.Load().Grant}
		old.ID = tid("stg", 100)
		old.Account, _ = p.Adapter.Open(old.Grant)
		p.old = append(p.old, old)
		time.Sleep(time.Hour)
		var w store.Write
		err = p.snap.Read(func(v *store.View) (err error) { w, err = p.next(ctx, v, tid("stg", 99)); return err })
		most, err2 := w.Most()
		if err := errors.Join(err, err2); err != nil || len(w.Records) != 41 || len(p.old) != 1 || most.New > renewalWrites.New || most.Old > renewalWrites.Old {
			t.Errorf("%d records, %+v, %v", len(w.Records), most, err)
		}
	})
}
