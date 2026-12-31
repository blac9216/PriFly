package publication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// asks submits a command that changes the project once more.
func (p *funds) asks(t *testing.T, kind string, n int, refused ...error) Disposition {
	t.Helper()
	ctx, stop := context.WithTimeout(bg, time.Minute)
	defer func() { stop(); synctest.Wait() }()
	return p.submit(t, ctx, command(n, kind, "a"), func(v *store.View) (store.Write, error) {
		var last struct{ Revision int64 }
		b, found, err := v.Record(ctx, tid("prj", 1))
		if found {
			err = json.Unmarshal(b, &last)
		}
		return project(n, last.Revision+1), err
	}, refused...).Disposition
}

// refused submits ordinary work, which must be refused with nothing saved.
func (p *funds) refused(t *testing.T) {
	t.Helper()
	p.asks(t, "project.change", 1, ErrStorageFull)
	if _, saved, err := p.db.Result(bg, tid("cmd", 1)); saved || err != nil {
		t.Error("it is saved: ", err)
	}
}

func (p *funds) released(t *testing.T, kind string, n int) {
	t.Helper()
	if d := p.asks(t, kind, n); d != Released {
		t.Fatalf("%s %d is %s, holds %v", kind, n, d, p.held())
	}
}

// is checks the live grant's class, and that no renewal was held up.
func (p *funds) is(t *testing.T, class r2transport.Class) *grant {
	t.Helper()
	synctest.Wait()
	g := p.live.Load()
	if g.Grant.Class != class || g.Grant.Room != r2transport.Most(class) || !strings.Contains(string(g.record), `"adapter":"x"`) || len(p.held()) != 0 {
		t.Fatalf("not %s: %+v, holds %v", class, g.Grant, p.held())
	}
	return g
}

func TestAtTheLimitOnlyControlWorkGoesOn(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.sends = func(*r2transport.Ticket) error { return nil }
		s := p.after()
		s.ended["w"] = time.Now().Add(-2 * time.Hour)
		p.before(t, 2, 30<<30+1, "w", "a/") // the next 1 GiB doesn't fit beside it
		p.live.Load().record = bytes.Replace(p.live.Load().record, []byte(`"adapter":"x"`), []byte(`"adapter":"w"`), 1)
		p.live.Load().Reserve(r2transport.Room{Bytes: 700 * mib}, 0) // so no group fits
		go p.Run(ctx, p.lane)
		p.refused(t) // it waited for a renewal
		live := p.is(t, r2transport.Control)
		p.counts(t, 0, 31<<30+768*mib+1)
		p.refused(t) // though there is room for a while
		for n := 2; n < 5; n++ {
			p.released(t, "test.cancel", n)
		}
		if p.is(t, r2transport.Control) != live {
			t.Error("a refusal brings a grant")
		}
		for i := range 40 { // grant after grant
			p.live.Load().Reserve(r2transport.Room{Bytes: 700 * mib}, 0)
			p.released(t, "test.cancel", 10+i)
			time.Sleep(10 * time.Minute)
		}
		p.is(t, r2transport.Control)
		s.sizes["a/"] = 32 << 30 // it is full by the inventory too
		live = p.live.Load()
		p.takes(t, s, 0, "a/", "b/")
		if p.is(t, r2transport.Control) == live {
			t.Error("nobody looks for room after an inventory")
		}
		p.refused(t)
		w := issue(3, 1) // as another adapter's
		w.Records[0]["adapter"] = "w"
		w.Command.Type = "test.cancel"
		p.submit(t, bg, w.Command, func(*store.View) (store.Write, error) { return store.Write{Records: w.Records, Events: w.Events}, nil })
		s.sizes["a/"] = 5 * mib
		p.takes(t, s, 0, "a/", "b/")
		p.is(t, r2transport.Ordinary)
		p.released(t, "project.change", 1)
	})
}

// A renewal is published, and its grant opens only once the next command was admitted.
func TestNoOrdinaryWorkOnAControlGrantThatOpensLate(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		w := issue(2, 768*mib)
		w.Records[0]["class"], w.Records[0]["writes"], w.Records[0]["requests"] = "CONTROL", 3072, 24_576
		p.port.set(nil)
		p.saves(t, w, issue(3, 1<<30))
		admit := p.lane.admit
		p.lane.admit = func(ctx context.Context, v *store.View) error {
			p.lane.admit = admit
			return errors.Join(admit(ctx, v), p.opens(p.Grants, 2))
		}
		p.refused(t)
		p.is(t, r2transport.Control)
		p.has(t, 768-214) // its ticket is given back
		// An ordinary grant opens while a group on the control grant takes members.
		p.lane.types["test.cancel"] = Type{Needs: []string{}, Control: true}
		p.lane.types["project.change"] = Type{Needs: []string{}}
		p.port.set(func(Group) error { // the group's ticket still pays
			p.port.mu.Lock()
			defer p.port.mu.Unlock()
			return pay(p.port.paid[len(p.port.paid)-1].First, 1)
		})
		change := change(1, 1)
		second := make(chan Disposition, 1)
		p.submit(t, ctx, command(4, "test.cancel", "a"), func(v *store.View) (store.Write, error) {
			go func() {
				a, _ := p.lane.Submit(ctx, command(5, "project.change", "a"), func(*store.View) (store.Write, error) {
					if p.live.Load().ID != tid("stg", 3) { // its first turn, with the other one saved
						return project(5, 2), p.opens(p.Grants, 3)
					}
					return project(5, 2), nil
				})
				second <- a.Disposition
			}()
			synctest.Wait()
			return change(v)
		})
		if d := <-second; d != Released || len(p.port.groups[len(p.port.groups)-1].Commands) != 1 {
			t.Errorf("%s, in the groups %+v", d, p.port.groups)
		}
	})
}

// The live grant may be ordinary when the limit is reached.
func TestAnInventoryEndsARefusalAtOnce(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.sends = func(*r2transport.Ticket) error { return nil }
		s := p.after()
		s.ended["w"] = time.Now().Add(-2 * time.Hour)
		p.before(t, 2, 31<<30+1, "w", "a/")
		go p.Run(ctx, p.lane)
		live := p.live.Load()
		p.refused(t)
		p.released(t, "test.cancel", 2)
		if p.is(t, r2transport.Ordinary) != live {
			t.Error("renewed with room left, and time")
		}
		p.takes(t, s, 0, "a/", "b/")
		p.is(t, r2transport.Ordinary)
		p.counts(t, 0, 2<<30)
		p.released(t, "project.change", 1)
	})
}

func TestARefusalLooksForRoomOnceTheGrantIsOver(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.sends = func(k *r2transport.Ticket) error { return pay(k.First, 1) }
		go p.Run(ctx, p.lane)
		p.renews(t) // two of its grants count in full, and hardly anything was sent
		p.before(t, 3, 30<<30-768*mib+1, "w", "a/")
		live := p.live.Load()
		if p.refused(t); p.live.Load() != live {
			t.Fatal("the grant isn't over")
		}
		time.Sleep(10*time.Minute - 1)
		if p.refused(t); p.live.Load() != live {
			t.Fatal("the grant isn't over, by a moment")
		}
		time.Sleep(1)
		p.refused(t)
		p.is(t, r2transport.Control) // what it replaced counts until the next
		time.Sleep(10 * time.Minute)
		p.refused(t)
		p.is(t, r2transport.Ordinary)
		p.released(t, "project.change", 1)
	})
}

func TestWhatIsKeptBackIsUsedUpToo(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.before(t, 2, 39<<30-1536*mib, "w", "a/")
		go p.Run(ctx, p.lane)
		p.renews(t) // the last byte of the 40 GiB is granted
		p.is(t, r2transport.Control)
		p.counts(t, 0, 40<<30-768*mib)
		live, n := p.live.Load(), 1
		for ; n < 20 && p.asks(t, "test.cancel", n) == Released; n++ { // what is left is used first
		}
		if n < 3 || n == 20 || p.live.Load() != live || len(p.held()) == 0 || !errors.Is(p.held()[0], ErrStorageFull) {
			t.Errorf("after %d, holds %v", n, p.held())
		}
		p.counts(t, 0, 40<<30-768*mib)
		s := p.after()
		s.ended["w"] = time.Now().Add(-2 * time.Hour)
		for _, size := range []int64{39 << 30, 36 << 30} { // by an inventory it is as full, and then not
			if p.live.Load() != live {
				t.Error("more than 40 GiB would count")
			}
			s.sizes["a/"] = size
			p.takes(t, s, 0, "a/", "b/")
			time.Sleep(4 * time.Minute)
			synctest.Wait()
		}
		if p.live.Load() == live {
			t.Error(p.held())
		}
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
		p.claimed = tid("stg", 90) // so the next one for a restart is in it too
		time.Sleep(time.Hour)
		var w store.Write
		err = p.snap.Read(func(v *store.View) (err error) { w, err = p.next(ctx, v, tid("stg", 99)); return err })
		most, err2 := w.Most()
		if err := errors.Join(err, err2); err != nil || len(w.Records) != 42 || len(p.old) != 1 || most.New > renewalWrites.New || most.Old > renewalWrites.Old {
			t.Errorf("%d records, %+v, %v", len(w.Records), most, err)
		}
		stands, live := &grant{}, p.live.Load()
		for _, r := range w.Records {
			if b, _ := json.Marshal(r); r["class"] == "STANDBY" {
				err = json.Unmarshal(b, stands)
			}
		}
		if err != nil || stands.Generation != 7 || !slices.Equal(stands.Prefixes, live.Prefixes) {
			t.Error("the next one for a restart:", stands, err)
		}
		none := start(t) // no grant for a restart is saved there
		none.saves(t, issue(1, 1<<30))
		p.old, p.found, p.claimed = nil, nil, ""
		if err := none.snap.Read(func(v *store.View) (err error) {
			w, err = p.next(ctx, v, tid("stg", 98))
			return errors.Join(err, v.Discard())
		}); err != nil || len(w.Records) != 2 {
			t.Error("the first one for a restart:", err, len(w.Records))
		}
	})
}

// What is committed is stored already, so a restart publishes it however full the storage is.
func TestARestartAtTheLimitPublishesWhatIsCommitted(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		p.before(t, 2, 31<<30+1, "w", "a/")
		_, err := p.db.Write(ctx, project(1, 1))
		l, err2 := New(ctx, p.db, p.port, p.snap, p.lane.types, 7, p.dir, p.Grants)
		if err := errors.Join(err, err2); err != nil {
			t.Fatal(err)
		}
		if err := p.snap.Read(func(v *store.View) error { return l.admit(ctx, v) }); !errors.Is(err, ErrStorageFull) {
			t.Fatalf("not at the limit: %v", err)
		}
		before := p.shows(t)
		if err := l.Retry(ctx); err != nil || p.shows(t) == before {
			t.Errorf("%v, readers see %s", err, p.shows(t))
		}
		gone, stop := context.WithCancel(ctx)
		stop()
		if err := p.snap.Read(func(v *store.View) error { _, err := p.next(gone, v, tid("stg", 9)); return err }); !errors.Is(err, context.Canceled) || !errors.Is(err, ErrStorageFull) || strings.Contains(err.Error(), "frees space") {
			t.Errorf("a sum that can't be read: %v", err)
		}
	})
}

func TestNoInventoryForTheSpareGrant(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		var asked []string
		ask := func() {
			asked = nil
			if _, err := p.Inventory(ctx, p.lane, Gone{Ended: func(grant, _ string) (time.Time, error) {
				asked = append(asked, grant)
				return time.Time{}, errors.New("unknown")
			}}); err != nil {
				t.Error(err)
			}
		}
		p.Adapter.Name = "y" // the live grant is another's then
		if ask(); fmt.Sprint(asked) != fmt.Sprint([]string{tid("stg", 1)}) {
			t.Error(asked)
		}
		p.Adapter.Name, p.claimed = "x", tid("stg", 90)
		if ask(); len(asked) != 0 {
			t.Error("its own:", asked)
		}
		go p.Run(ctx, p.lane)
		for range 2 { // the first issues the next one, so that its own isn't the last any more. The second issues none
			p.renews(t)
		}
		if ask(); len(asked) != 0 {
			t.Error("its own, once there is another:", asked)
		}
		p.claimed = ""
		if ask(); fmt.Sprint(asked) != fmt.Sprint([]string{tid("stg", 90)}) {
			t.Error("claimed by an earlier process:", asked)
		}
	})
}

// The next one for a restart has to fit too, beside the ordinary one. A control grant goes first.
func TestARenewalNeedsRoomForTheSpareGrant(t *testing.T) {
	for _, c := range []struct {
		claimed string
		left    int64             // below the 32 GiB for ordinary work. 8 GiB more are kept back
		class   r2transport.Class // none: not renewed
		next    bool              // for a restart
		freed   bool              // and renewed once more, when the first grant is over
	}{
		{"", 1024 * mib, r2transport.Ordinary, false, false}, {tid("stg", 90), 1792*mib - 1, r2transport.Control, true, false}, {tid("stg", 90), 1792 * mib, r2transport.Ordinary, true, false},
		{tid("stg", 90), 1536*mib - 8<<30, r2transport.Control, true, false}, {tid("stg", 90), 1536*mib - 8<<30 - 1, r2transport.Control, false, false},
		{tid("stg", 90), 1536*mib - 8<<30 - 1, r2transport.Control, true, true},
		{tid("stg", 90), 768*mib - 8<<30, r2transport.Control, false, false}, {tid("stg", 90), 768*mib - 8<<30 - 1, "", false, false},
	} {
		funded(t, func(t *testing.T, ctx context.Context, p *funds) {
			p.claimed = c.claimed
			go p.Run(ctx, p.lane)
			w, live := issue(2, 30<<30+256*mib-c.left), p.live.Load()
			p.submit(t, ctx, w.Command, func(*store.View) (store.Write, error) { return store.Write{Records: w.Records, Events: w.Events}, nil })
			p.ask(live)
			if synctest.Wait(); (p.live.Load() != live) != (c.class != "") || c.class != "" && p.live.Load().Grant.Class != c.class || (c.class == "") == (len(p.held()) == 0) {
				t.Errorf("%+v: %+v, %v", c, p.live.Load().Grant, p.held())
			}
			if c.freed {
				time.Sleep(time.Hour)
				p.renews(t)
			}
			p.snap.Read(func(v *store.View) error {
				open, err := v.OpenGrants(ctx)
				if last, err2 := newest(open, r2transport.Standby); err != nil || err2 != nil || (last.ID != tid("stg", 90)) != c.next {
					t.Errorf("%+v: %+v, %v, %v", c, last, err, err2)
				}
				return nil
			})
		})
	}
}

func TestTheNewestGrantOfAClass(t *testing.T) {
	var open [][]byte // in the order of their IDs
	for i, at := range []int64{4, 7, 5, 9} {
		g := StandbyGrant(tid("stg", i), 7, nil)
		if g["provenance"] = map[string]any{"application_sequence": at}; i == 3 {
			g["class"] = "ORDINARY"
		}
		b, _ := json.Marshal(g)
		open = append(open, b)
	}
	if g, err := newest(open, r2transport.Standby); err != nil || g.ID != tid("stg", 1) {
		t.Error(g, err)
	}
}
