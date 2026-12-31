package publication

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
