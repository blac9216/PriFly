package publication

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/store"
)

// restarted is a new process over it.
type restarted struct {
	*halted
	*Restart
	f     *Frontier
	holds []error
}

func (h *halted) restart(name string) *restarted {
	r := &restarted{halted: h}
	h.grant = nil // the old process's
	plan := &Planner{Position: func() uint64 { at, _, _ := r.f.Proven(); return at }, Meter: h.Meter, Plan: func(_ context.Context, client string, _ uint64) (int, error) {
		ended, err := h.Meter.Charge(client, r2transport.Request{Method: "GET", Query: map[string][]string{"prefix": {"db/1/"}}})
		if err == nil {
			ended(r2transport.Record{Status: 200})
		}
		return 3, err
	}}
	h.Prover.Published = func() (uint64, string, error) { return r.f.Proven() }
	h.Prover.synced, h.Prover.at = 0, 0
	r.Restart = &Restart{DB: h.db, Prover: h.Prover,
		Open: func(ctx context.Context, a *r2transport.Account) (f *Frontier, err error) {
			if f, err = OpenFrontier(ctx, "coordination.json", 7, h.Prover, h.coordinates, a); err == nil {
				r.f = f
			}
			return f, err
		},
		Grants: &Grants{Adapter: &r2transport.Adapter{Name: name, Generation: 7}, Meter: h.Meter, Clients: []string{LitestreamClient, CompactionClient}, Actor: tid("act", 1),
			Bound: plan.Bound, Measure: plan.Measure, OnHold: func(err error, _ time.Time) { r.holds = append(r.holds, err) }}}
	return r
}

// updates has answer say what becomes of each write of the record, and counts them.
func (h *halted) updates(answer func(n int) int) *int {
	n := new(int)
	h.s3.Answer = func(q *http.Request) int {
		if q.Method != "PUT" || q.URL.Path != "/b/coordination.json" {
			return 0
		}
		*n++
		return answer(*n)
	}
	return n
}

// The claim changes nothing else, and is made once, also if its answer is lost.
func TestAClaimMovesNothing(t *testing.T) {
	t.Parallel()
	p, _ := copied(t)
	h := halt(t, p, func(w *store.Write) { w.Records, w.Events = w.Records[1:], w.Events[1:] }) // at the storage limit there may be no ordinary grant
	h.commit(t)
	before, r := h.record(t), h.restart("new")
	stored := h.updates(func(n int) int { return map[bool]int{true: 1503}[n == 1] })
	if _, err := r.Claim(t.Context()); err != nil {
		t.Fatal(err)
	}
	after := h.record(t)
	if after.Claim == nil || *after.Claim != (Claim{tid("stg", 90), "new"}) || *stored != 1 {
		t.Fatalf("%+v after %d writes", after.Claim, *stored)
	}
	after.Claim = nil
	a, _ := after.encode()
	if b, _ := before.encode(); string(a) != string(b) {
		t.Errorf("%s\n%s", b, a)
	}
	// It stopped then. Nobody may use the grant again.
	if _, err := h.restart("newer").Claim(t.Context()); !errors.Is(err, ErrRecover) || !errors.Is(err, ErrClaimed) || h.record(t).Claim.Adapter != "new" || h.record(t).Sequence != 1 {
		t.Errorf("%v, %+v", err, h.record(t))
	}
}

func TestOnlyRecoveryGoesOn(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(t *testing.T, h *halted, r *restarted)
		says string
	}{
		"room for one ticket": {func(t *testing.T, h *halted, r *restarted) {
			bound := r.Bound
			r.Bound = func(v *store.View, w ...store.Size) (r2transport.Room, error) {
				b, err := bound(v, w...)
				if len(w) == 2 {
					b.Bytes = 193 * mib
				}
				return b, err
			}
		}, "beyond what any storage grant has"},
		"the pending group's own size is too much": {func(t *testing.T, h *halted, r *restarted) {
			r.Bound = func(_ *store.View, w ...store.Size) (r2transport.Room, error) {
				return r2transport.Room{Bytes: map[bool]int64{true: 193 * mib}[len(w) == 1 && w[0].New > 0]}, nil
			}
		}, "beyond what any storage grant has"},
		"the next grant isn't published": {func(t *testing.T, h *halted, r *restarted) {
			w := issue(2, 1<<30)
			w.Records[0] = StandbyGrant(tid("stg", 2), 7, []string{"db/1/", "coordination.json"})
			if _, err := h.db.Write(t.Context(), w); err != nil {
				t.Fatal(err)
			}
		}, "is of sequence 3, and 1 is published"},
		"another generation": {func(t *testing.T, h *halted, r *restarted) { r.Adapter.Generation = 8 }, "of generation 7"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _ := copied(t)
			h := halt(t, p)
			h.commit(t)
			r := h.restart("new")
			c.set(t, h, r)
			if _, err := r.Claim(t.Context()); !errors.Is(err, ErrRecover) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%v", err)
			}
			if h.record(t).Sequence != 1 {
				t.Error("something was published")
			}
		})
	}
}

func TestATooSmallGrantIsNotClaimed(t *testing.T) {
	for _, c := range []struct {
		change func(w *store.Write)
		says   string
	}{
		{func(w *store.Write) { w.Records[1]["bytes"] = 300 * mib }, "beyond what the storage grant allows"},
		{func(w *store.Write) { w.Records[1]["requests"] = 2 * 8192 }, "beyond what the storage grant allows"},
		{func(w *store.Write) { w.Records, w.Events = w.Records[:1], w.Events[:1] }, "no standby grant"},
	} {
		p, _ := copied(t)
		h := halt(t, p, c.change)
		if _, err := h.restart("new").Claim(t.Context()); !errors.Is(err, ErrRecover) || !strings.Contains(err.Error(), c.says) || h.record(t).Claim != nil {
			t.Errorf("%v, %+v", err, h.record(t).Claim)
		}
	}
}

// Some errors end a start before its claim: damage that an earlier process found, a newer generation, no room to ask again.
func TestWhatEndsAStartEarly(t *testing.T) {
	p, _ := copied(t)
	h := halt(t, p)
	for _, want := range []error{replica.ErrMismatch, ErrStopped, r2transport.ErrNoRoom} {
		r := h.restart("new")
		r.Open = func(context.Context, *r2transport.Account) (*Frontier, error) { return nil, want }
		if _, err := r.Claim(t.Context()); !errors.Is(err, want) || errors.Is(err, ErrRecover) || len(r.holds) != 0 {
			t.Error(err, r.holds)
		}
	}
}

// Neither an outage before the claim nor one after it takes the grant's time away. If another process claims the grant
// after this one read the record, the record is read again, and says so.
func TestAnOutageOnlyDelaysARestart(t *testing.T) {
	const away, first, before, noPlan = 2, 0, -1, -4 // another process claims first, and also while this one can't write; no plan ever succeeds
	for restores, want := range map[int]struct {
		plans int
		err   error
	}{
		away:   {150, nil},
		first:  {0, ErrClaimed},
		before: {0, ErrClaimed},
		noPlan: {6400, r2transport.ErrNoRoom},
	} {
		synctest.Test(t, func(t *testing.T) {
			r, o := start(t), &one{}
			defer func() { r.snap.Read((*store.View).Discard) }()
			w := issue(1, 1<<30)
			w.Records, w.Events = append(w.Records, StandbyGrant(tid("stg", 90), 7, []string{"a/"})), append(w.Events, store.Event{ID: tid("evt", 990), Type: "storage_grant.issued", TypeVersion: 1, Subject: store.Ref{Kind: "storage_grant", ID: tid("stg", 90), Revision: 1}})
			if _, err := r.db.Write(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			g, err := r.pub.committed(t.Context())
			if err := errors.Join(err, r.pub.publish(t.Context(), g, nil)); err != nil {
				t.Fatal(err)
			}
			begins := begun()
			begins.Sequence, begins.Receipt.First, begins.Receipt.Last, begins.Receipt.Image = 1, 1, 1, digest("image")
			if err := Begin(t.Context(), o.on(nil), "coordination.json", begins); err != nil {
				t.Fatal(err)
			}
			var f *Frontier
			began, plans := time.Now(), 0
			for range 60 {
				o.do = append(o.do, "503")
			}
			asks := func(charge func(r2transport.Request) (func(r2transport.Record), error)) error {
				ended, err := charge(r2transport.Request{Method: "GET", Key: "a/x"})
				if err == nil {
					ended(r2transport.Record{Status: 200})
				}
				return err
			}
			again := &Restart{DB: r.db,
				Open: func(ctx context.Context, a *r2transport.Account) (_ *Frontier, err error) {
					if f, err = OpenFrontier(ctx, "coordination.json", 7, o, o.on, a); err == nil && (restores == first || restores == before) && o.record(t).Claim == nil {
						other, err2 := OpenFrontier(ctx, "coordination.json", 7, o, o.on, a)
						if err = errors.Join(err2, other.Claim(ctx, tid("stg", 90), "other", a)); restores == before {
							o.do = []string{"503"}
						}
					}
					return f, err
				},
				Grants: &Grants{Adapter: &r2transport.Adapter{Name: "new", Generation: 7}, Meter: &r2transport.Meter{}, OnHold: func(error, time.Time) {},
					Bound: func(*store.View, ...store.Size) (r2transport.Room, error) {
						return r2transport.Room{Bytes: mib, Writes: 1, Requests: 302}, nil
					},
					Measure: func(_ context.Context, a *r2transport.Account) error {
						if restores == noPlan {
							part, err := a.Reserve(planRoom, 0)
							for ; err == nil && asks(part.Charge) == nil; plans++ {
							}
							return errors.Join(err, errors.New("away"))
						}
						plans++ // each try has requests of its own
						return errors.Join(asks(a.Charge), map[bool]error{true: errors.New("away")}[plans < 150])
					}}}
			_, err = again.Claim(t.Context())
			if !errors.Is(err, want.err) || errors.Is(err, ErrRecover) != (want.err != nil) || plans != want.plans || time.Since(began) < time.Hour && plans > 0 {
				t.Errorf("%d: %v after %d plans and %s", restores, err, plans, time.Since(began))
			}
			if by := map[bool]string{true: "other", false: "new"}[restores == first || restores == before]; o.record(t).Claim.Adapter != by {
				t.Error(o.record(t).Claim)
			}
			if again.pending == nil {
				return
			}
			_, over := again.old[0].Reserve(r2transport.Room{}, 0)
			if _, final := again.old[0].Spent(); final || over == nil {
				t.Error("the grant goes on after its time")
			}
			again.pending.Release()
			again.renewal.Release()
			if _, final := again.old[0].Spent(); !final {
				t.Error("something of the grant is never given back")
			}
		})
	}
}
