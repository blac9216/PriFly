package publication

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// before runs f before each request that is sent, and charges a for it.
type before struct {
	storage.Transport
	a *r2transport.Account
	f func(write bool)
}

func (b before) Send(ctx context.Context, r storage.Request) (storage.Answer, error) {
	method := "GET"
	if r.On != "" {
		method = "PUT"
	}
	if _, err := b.a.Charge(r2transport.Request{Method: method, Key: r.Key, Body: r.Body}); err != nil {
		return storage.Answer{}, err
	}
	b.f(r.On != "")
	return b.Transport.Send(ctx, r)
}

func claims(o *one, generation int64, f func(write bool)) *Takeover {
	shown := begun()
	shown.Generation = generation
	return &Takeover{Grants: &Grants{Adapter: &r2transport.Adapter{Name: "new", Generation: generation + 1}}, Key: "coordination.json", Shown: shown, Lineages: "db/", Prefixes: []string{"coordination.json"},
		Proof: o, On: func(a *r2transport.Account) storage.Transport { return before{o.on(a), a, f} }}
}

// V03 (D3): a takeover and a publication race for the same record, and whatever was published is taken over.
func TestATakeoverRacesWithAPublication(t *testing.T) {
	for what, c := range map[string]struct {
		answers  string // to the takeover's requests
		race     func(t *testing.T, o *one, old *Frontier)
		sequence int64
		want     error
	}{
		"nobody else":               {sequence: 5},
		"the publication was first": {race: func(t *testing.T, o *one, old *Frontier) { must(t, old.Publish(t.Context(), members(6, 7), o.t)) }, sequence: 7},
		"its answer is lost":        {answers: "ok lost", sequence: 5},
		"its answer has no tag":     {answers: "ok untagged", sequence: 5},
		"it is away":                {answers: "ok 503 503 503 503 503 503 503 503", want: storage.ErrRanOut},
		"it may not":                {answers: "ok 403", want: storage.ErrFinal},
		"another takeover was first": {race: func(t *testing.T, o *one, _ *Frontier) {
			_, err := claims(o, 7, func(bool) {}).Claim(t.Context())
			must(t, err)
		}, want: ErrNotShown},
		"another adapter took the grant": {race: func(t *testing.T, o *one, old *Frontier) { must(t, old.Claim(t.Context(), tid("stg", 1), "y", nil)) }, sequence: 5},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o := &one{}
				old := frontier(t, o)
				must(t, old.Publish(t.Context(), members(5, 5), o.t))
				raced, wrote := false, time.Now()
				n := claims(o, 7, func(write bool) {
					if write {
						if time.Since(wrote) < samePace {
							t.Error("two writes in", time.Since(wrote))
						}
						wrote = time.Now()
					}
					if write && !raced && c.race != nil {
						raced = true
						c.race(t, o, old)
					}
				})
				o.do = strings.Fields(c.answers)
				f, err := n.Claim(t.Context())
				if !errors.Is(err, c.want) || (f == nil) != (c.want != nil) {
					t.Fatal(err)
				}
				if err != nil {
					return
				}
				last, now := old.Now(), o.record(t)
				if now.Generation != 8 || now.Lifecycle != "INITIALIZING" || now.Receipt != nil || now.Sequence != c.sequence || now.Lineage != "db/8/" || now.Prefix != "db/8/" || *now.Replaces != last.Update || !reflect.DeepEqual(now.Claim, last.Claim) || !slices.Equal(now.Takeovers, []Taken{{8, n.control.ID, "new"}}) {
					t.Errorf("%+v", now)
				}
				if p := now.Predecessor; p.Update != last.Update || p.Generation != 7 || p.Sequence != c.sequence || p.TXID != last.TXID || now.TXID != last.TXID || p.Lineage != last.Lineage || p.Prefix != last.Prefix || p.Receipt.Image != last.Receipt.Image {
					t.Errorf("%+v", p)
				}
				for key, may := range map[string]bool{"db/1/x": true, "db/8/x": true, "coordination.json": true, "db/7/x": false, "l": false} {
					if _, err := n.Room.Charge(r2transport.Request{Method: "GET", Key: key}); (err == nil) != may {
						t.Error(key, err)
					}
				}
				if f.tag != fmt.Sprint(o.tag) || !f.sure || f.wrote.Before(wrote) {
					t.Error("its next update doesn't go on from this one:", f.tag, f.sure, f.wrote)
				}
				if _, _, err := f.Proven(); err == nil {
					t.Error("a position is proved in a lineage that isn't open")
				}
				// The old generation publishes nothing any more, however often it tries.
				o.do = nil
				for range 3 {
					if err := old.Publish(t.Context(), members(c.sequence+1, c.sequence+1), o.t); err == nil {
						t.Fatal("published")
					}
				}
				if err := old.Publish(t.Context(), members(c.sequence+1, c.sequence+1), o.t); !errors.Is(err, ErrStopped) || o.record(t).Generation != 8 {
					t.Error(err)
				}
				// A takeover that ended here is followed by another, from the same position.
				again, err := claims(o, 8, func(bool) {}).Claim(t.Context())
				must(t, err)
				if p, q := now.Predecessor, again.Now(); len(q.Takeovers) != 2 || q.Takeovers[0] != now.Takeovers[0] || q.Generation != 9 || q.Lineage != "db/9/" || q.Sequence != c.sequence || *q.Replaces != now.Update || q.Predecessor.Update != p.Update || q.Predecessor.Receipt.Image != p.Receipt.Image {
					t.Errorf("%+v", q)
				}
			})
		})
	}
	o := &one{}
	frontier(t, o)
	n := claims(o, 7, func(bool) {})
	n.Shown.Factory = tid("fac", 2)
	if _, err := n.Claim(t.Context()); !errors.Is(err, ErrNotShown) || o.record(t).Generation != 7 {
		t.Error("another Factory:", err)
	}
}

// V03j (D3): an update was applied and nobody was told, and then another generation built on it. The old one can't know that it won,
// and never says that it lost.
func TestATakeoverOfAnUnansweredPublication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		old := frontier(t, o)
		must(t, old.Publish(t.Context(), members(5, 5), o.t))
		o.do = strings.Fields("lost" + strings.Repeat(" 503", 40))
		if err := old.Publish(t.Context(), members(6, 7), o.t); !errors.Is(err, storage.ErrRanOut) {
			t.Fatal(err)
		}
		o.do = nil
		f, err := claims(o, 7, func(bool) {}).Claim(t.Context())
		must(t, err)
		if p := f.Now().Predecessor; p.Sequence != 7 || p.Receipt.First != 6 {
			t.Errorf("%+v", p)
		}
		for _, want := range []error{storage.ErrOvertaken, ErrStopped, ErrStopped} {
			if err := old.Publish(t.Context(), members(6, 7), o.t); !errors.Is(err, want) || errors.Is(err, storage.ErrLost) || o.record(t).Generation != 8 {
				t.Error(err)
			}
		}
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// taken is a new generation over what a halted one published, on another machine.
type taken struct {
	*proving
	*Takeover
	c              *copier
	f              *Frontier
	lane           *Lane
	writer, source string
}

// take prepares a takeover from the published position at, whose bytes are given.
func (h *halted) take(t *testing.T, shown int64, published []byte) *taken {
	t.Helper()
	r, lineage := start(t), fmt.Sprintf("db/%d/", shown+1)
	n := &taken{writer: filepath.Join(r.dir, "factory.db"), source: filepath.Join(r.dir, "source.db")}
	var err error
	must(t, r.db.Close())
	must(t, errors.Join(os.WriteFile(n.writer, published, 0o600), os.WriteFile(n.source, published, 0o600)))
	r.db, err = store.Open(t.Context(), n.writer)
	must(t, err)
	t.Cleanup(func() { r.db.Close() })
	n.c = &copier{was: map[uint64][]byte{}}
	n.proving = proveIn(t, r, h.s3, lineage, func(p *proving) Replica { n.c.proving = p; return n.c })
	db, err := sql.Open("sqlite", n.writer)
	must(t, err)
	t.Cleanup(func() { db.Close() })
	n.c.db, n.grant = db, nil
	position := func() uint64 { at, _, _ := n.f.Proven(); return at }
	plan := &Planner{Position: position, Meter: n.proving.Meter, Plan: func(_ context.Context, client string, _ uint64) (int, error) {
		ended, err := n.proving.Meter.Charge(client, r2transport.Request{Method: "GET", Query: map[string][]string{"prefix": {lineage}}})
		if err == nil {
			ended(r2transport.Record{Status: 200})
		}
		return 3, err
	}}
	n.Prover.Published = func() (uint64, string, error) { return n.f.Proven() }
	n.Takeover = &Takeover{Key: "coordination.json", Shown: h.record(t), Lineages: "db/", On: n.coordinates, Proof: n.Prover, Prefixes: []string{"coordination.json", "roots/"}, Left: func(err error) { t.Error(err) },
		Grants: &Grants{Adapter: &r2transport.Adapter{Name: "new", Generation: shown + 1}, Meter: n.proving.Meter, Clients: []string{LitestreamClient, CompactionClient}, Actor: tid("act", 1),
			Bound: plan.Bound, Measure: plan.Measure, OnHold: func(err error, _ time.Time) { t.Log(err) }}}
	return n
}

// opens makes the lane, once the new lineage is proved.
func (n *taken) opens(t *testing.T) {
	t.Helper()
	v, err := n.Takeover.Prove(t.Context(), n.Prover, n.writer, n.source, n.dir)
	must(t, err)
	if at, image, err := n.f.Proven(); err != nil || at != n.Image.At || image != n.Image.SHA256 { // where the audits and the plans begin
		t.Error(at, image, err)
	}
	n.snap = query.New(v)
	n.lane, err = New(t.Context(), n.db, n.f, n.snap, map[string]Type{"project.change": {Needs: []string{}}, RenewType: {}}, n.Generation(), n.dir, n.Grants)
	must(t, err)
	n.lane.Replaced = n.f.Replaced
}

func (n *taken) grants(t *testing.T) (out []string) {
	t.Helper()
	must(t, n.snap.Read(func(v *store.View) error {
		open, err := v.OpenGrants(t.Context())
		for _, b := range open {
			var g struct {
				Class, Adapter string
				Generation     int
				Prefixes       []string
			}
			err = errors.Join(err, json.Unmarshal(b, &g))
			out = append(out, strings.TrimSpace(fmt.Sprint(g.Generation, " ", g.Class, " ", strings.Join(g.Prefixes, " "), " ", g.Adapter)))
		}
		return err
	}))
	slices.Sort(out)
	return out
}

func TestATakeoverIsActiveOnceItPublished(t *testing.T) {
	t.Parallel()
	p, c := copied(t)
	h := halt(t, p)
	published, before := slices.Clone(c.was[p.pubAt]), h.record(t)
	h.commit(t) // which nobody publishes
	died := h.take(t, 7, published)
	died.Adapter.Name = "died"
	var err error
	died.f, err = died.Claim(t.Context())
	must(t, err)
	died.opens(t) // and ends there

	n := h.take(t, 8, published)
	n.f, err = n.Claim(t.Context())
	must(t, err)
	n.opens(t)
	if r := h.record(t); r.Lifecycle != "INITIALIZING" || r.Generation != 9 || r.Predecessor.Update != before.Update || r.Predecessor.Receipt == nil {
		t.Fatalf("%+v", r)
	}
	ready := make(chan Answer, 2)
	for i := range 2 { // commands that are ready before the first publication
		go func() {
			a, err := n.lane.Submit(t.Context(), command(2+i, "project.change", "a"), func(v *store.View) (store.Write, error) {
				b, _, err := v.Record(t.Context(), tid("prj", 1))
				var now struct{ Revision int64 }
				_ = json.Unmarshal(b, &now) // of none, it stays 0
				w := project(2+i, now.Revision+1)
				w.Command = store.Command{}
				return w, err
			})
			if err != nil {
				t.Error(err)
			}
			ready <- a
		}()
	}
	time.Sleep(50 * time.Millisecond)
	must(t, n.Finish(t.Context(), n.lane))
	for range 2 {
		if a := <-ready; a.Disposition != Released || a.Generation != 9 || a.Sequence < 3 {
			t.Errorf("%+v", a)
		}
	}
	// The old generation published this one, whether or not it learned that. It isn't carried out twice.
	if a, err := n.lane.Submit(t.Context(), command(1, "project.change", "a"), func(*store.View) (store.Write, error) { return store.Write{}, errors.New("again") }); err != nil || a.Disposition != Released || len(a.Changed) == 0 || a.Changed[0].ID != tid("stg", 1) {
		t.Errorf("%+v, %v", a, err)
	}
	r := h.record(t)
	if r.Lifecycle != "ACTIVE" || r.Generation != 9 || r.Predecessor.Receipt != nil || r.Predecessor.Generation != 7 {
		t.Errorf("%+v", r)
	}
	var alone int // the first publication, whose receipt the next commit saved
	must(t, n.c.db.QueryRowContext(t.Context(), "SELECT count(*) FROM publication_receipt WHERE generation = 9 AND published_sequence = 2").Scan(&alone))
	if alone != 1 || r.Sequence != 4 || r.Receipt.Lineage != "db/9/" {
		t.Errorf("%d, %+v", alone, r.Receipt)
	}
	want := []string{"7 ORDINARY db/1/ coordination.json x", "7 STANDBY db/1/ coordination.json", "8 CONTROL db/1/ db/8/ coordination.json roots/ died", "9 CONTROL db/1/ db/9/ coordination.json roots/ new",
		"9 ORDINARY db/9/ coordination.json roots/ db/1/ db/8/ new", "9 STANDBY db/9/ coordination.json roots/ db/1/ db/8/"}
	if got := n.grants(t); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if _, err := n.Room.Reserve(r2transport.Room{Requests: 1}, 0); err == nil || !strings.Contains(err.Error(), "it is over") {
		t.Error("what the takeover had can still be used:", err)
	}
	// The room of the one that failed is free again, once its process is proved to have ended.
	var listed []string
	kept, err := n.Inventory(t.Context(), n.lane, Gone{SignedFor: 1, Ahead: 1, Ended: func(_, adapter string) (time.Time, error) {
		if adapter != "died" {
			return time.Time{}, errors.New("no proof")
		}
		return time.Now().Add(-time.Hour), nil
	}, Stored: func(_ context.Context, prefix string) (int64, error) { listed = append(listed, prefix); return 1, nil }})
	if err != nil || len(kept) != 2 || !slices.Equal(listed, []string{"coordination.json", "db/1/", "db/8/", "db/9/", "roots/"}) {
		t.Errorf("%v, %v, %q", err, kept, listed)
	}
	// A renewal retires this takeover's own grant, once its time is over. What the other machines could still use counts on.
	over := n.control.Grant
	over.Until = time.Now().Add(time.Millisecond)
	n.control.Account, err = (&r2transport.Adapter{Name: over.Adapter, Generation: over.Generation}).Open(over)
	must(t, err)
	time.Sleep(time.Until(over.Until))
	if err := n.Grants.renew(t.Context(), n.lane, name("stg"), name("cmd")); err != nil {
		t.Fatal(err)
	}
	want = []string{want[0], want[1], want[4], want[4], want[5]} // the last ordinary one counts until its time is over too
	if got := n.grants(t); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	must(t, n.snap.Read(func(v *store.View) error {
		open, err := v.OpenGrants(t.Context())
		if stands, err2 := newest(open, r2transport.Standby); err2 != nil || stands.Generation != 9 {
			t.Errorf("the next start would find %+v, %v", stands, err2)
		}
		return err
	}))
}

// What was restored has to be the state that is published, however well it was copied.
func TestATakeoverOfAnotherState(t *testing.T) {
	t.Parallel()
	p, c := copied(t)
	h := halt(t, p)
	h.commit(t)
	at, err := c.Sync(t.Context())
	must(t, err)
	n := h.take(t, 7, c.was[at])
	n.f, err = n.Claim(t.Context())
	must(t, err)
	if _, err := n.Takeover.Prove(t.Context(), n.Prover, n.writer, n.source, n.dir); err == nil || !strings.Contains(err.Error(), "begins at sequence") {
		t.Error(err)
	}
}

// The takeover's own grant counts against the storage like any other, so one that doesn't fit publishes nothing.
func TestATakeoverHasToFit(t *testing.T) {
	t.Parallel()
	const most = storageMost - 1<<30 - 768<<20 // what may count beside the old generation's two grants
	for what, c := range map[string]struct {
		counts int64
		failed int
		want   string // the class of the first grant, if there is room for one
		spare  bool   // so there is for the next start's
	}{
		"below the limit, to the byte":      {most - keptBack - 2560<<20, 0, "ORDINARY", true},
		"one byte more":                     {most - keptBack - 2560<<20 + 1, 0, "CONTROL", true},
		"both fit, after three that failed": {most - 4608<<20, 3, "CONTROL", true},
		"one byte too much for both":        {most - 4608<<20 + 1, 3, "CONTROL", false},
		"one fits, to the byte":             {most - 1536<<20, 0, "CONTROL", false},
		"none fits":                         {most - 1536<<20 + 1, 0, "", false},
		"none fits beside one that failed":  {most - 1536<<20, 1, "", false},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p, copied := copied(t)
			h := halt(t, p, func(w *store.Write) {
				for n := 2; c.counts > 0; n++ {
					more := issue(n, min(c.counts, 1<<30))
					w.Records, w.Events, c.counts = append(w.Records, more.Records...), append(w.Events, more.Events...), c.counts-min(c.counts, 1<<30)
				}
			})
			published, generation := copied.was[p.pubAt], int64(7)
			for ; generation < 7+int64(c.failed); generation++ {
				_, err := h.take(t, generation, published).Claim(t.Context())
				must(t, err)
			}
			n := h.take(t, generation, published)
			var err error
			n.f, err = n.Claim(t.Context())
			must(t, err)
			n.opens(t)
			err = n.Finish(t.Context(), n.lane)
			if c.want == "" {
				if !errors.Is(err, ErrStorageFull) || h.record(t).Lifecycle != "INITIALIZING" {
					t.Error(err)
				}
				return
			}
			must(t, err)
			if got := string(n.live.Load().Grant.Class); got != c.want || h.record(t).Lifecycle != "ACTIVE" || len(n.grants(t)) < c.failed+2 {
				t.Error(got, n.grants(t))
			}
			must(t, n.snap.Read(func(v *store.View) error {
				open, err := v.OpenGrants(t.Context())
				must(t, err)
				if stands, err := newest(open, r2transport.Standby); err != nil || (stands != nil && stands.Generation > generation) != c.spare {
					t.Error(stands, err)
				}
				return nil
			}))
		})
	}
}

// An audit of the old lineage says nothing about the new one, though its position is higher.
func TestAnAuditIsOfOneLineage(t *testing.T) {
	for what, c := range map[string]struct {
		last *store.Audit
		open int
	}{
		"none":                             {nil, 1},
		"this position":                    {&store.Audit{Position: 5, Image: "a"}, 0},
		"an earlier one":                   {&store.Audit{Position: 4, Image: "b"}, 1},
		"a higher one, in the old lineage": {&store.Audit{Position: 9, Image: "a"}, 1},
		"the same number, in the old one":  {&store.Audit{Position: 5, Image: "b"}, 1},
	} {
		a := &Auditor{Dir: t.TempDir(), Published: func() (uint64, string, error) { return 5, "a", nil }}
		if must(t, a.Begin(c.last)); len(a.open) != c.open {
			t.Errorf("%s: %+v", what, a.open)
		}
	}
}
