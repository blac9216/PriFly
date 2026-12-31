package publication

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// halted is what a process left that has ended: sequence 1 is published, with an ordinary and a standby grant.
type halted struct {
	*proving
}

func halt(t *testing.T, p *proving, change ...func(w *store.Write)) *halted {
	t.Helper()
	w := issue(1, 1<<30)
	w.Command = command(1, "project.change", "a")
	w.Records = append(w.Records, StandbyGrant(tid("stg", 90), 7, []string{"db/1/", "coordination.json"}))
	w.Events = append(w.Events, store.Event{ID: tid("evt", 990), Type: "storage_grant.issued", TypeVersion: 1, Subject: store.Ref{Kind: "storage_grant", ID: tid("stg", 90), Revision: 1}})
	w.Records[0]["prefixes"] = []any{"db/1/", "coordination.json"}
	for _, f := range change {
		f(&w)
	}
	if _, err := p.db.Write(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	p.n = 1
	g, receipt, err := p.group(t, 0)
	if err := errors.Join(err, p.pub.publish(t.Context(), g, nil)); err != nil {
		t.Fatal(err)
	}
	h, first := &halted{proving: p}, begun()
	first.Factory, first.Sequence, first.Lineage, first.TXID, first.Receipt = p.Factory, 1, "db/1/", receipt.TXID, receipt
	if err := Begin(t.Context(), h.coordinates(p.grant), "coordination.json", first); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *halted) record(t *testing.T) *Coordination {
	t.Helper()
	c, err := decodeCoordination(h.s3.Objects["coordination.json"])
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOneOfTwoClaimants(t *testing.T) {
	t.Parallel()
	p, _ := copied(t)
	h := halt(t, p)
	won, all := make(chan string, 2), make(chan error, 2)
	var claims [2]func()
	for n := range claims { // both read the record before either claims
		a, err := spareGrant(fmt.Sprint(n), standbyRoom)
		f, err2 := OpenFrontier(t.Context(), "coordination.json", 7, h.Prover, h.coordinates, a)
		if err := errors.Join(err, err2); err != nil {
			t.Fatal(err)
		}
		claims[n] = func() {
			err := f.Claim(t.Context(), tid("stg", 90), fmt.Sprint("a", n), a)
			if err == nil {
				won <- fmt.Sprint("a", n)
			}
			all <- err
		}
	}
	go claims[0]()
	go claims[1]()
	if e1, e2 := <-all, <-all; (e1 == nil) == (e2 == nil) || !errors.Is(errors.Join(e1, e2), storage.ErrLost) && !errors.Is(errors.Join(e1, e2), storage.ErrOvertaken) {
		t.Fatal(e1, e2)
	}
	if w := <-won; h.record(t).Claim.Adapter != w {
		t.Error(w, h.record(t).Claim)
	}
}

func TestAClaimIsOneUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		f, before := frontier(t, o), o.record(t)
		o.sent, o.at = nil, nil
		for i, grant := range []string{tid("stg", 1), tid("stg", 1), tid("stg", 2)} {
			if err := f.Claim(t.Context(), grant, fmt.Sprint("a", i), nil); i != 1 && err != nil || i == 1 && (!errors.Is(err, ErrClaimed) || !strings.HasSuffix(err.Error(), "by a0")) {
				t.Errorf("claim %d: %v", i, err)
			}
		}
		now := o.record(t)
		if *now.Claim != (Claim{tid("stg", 2), "a2"}) {
			t.Error(now.Claim)
		}
		if now.Claim = nil; !reflect.DeepEqual(now, before) {
			t.Errorf("a claim changed more: %+v, %+v", now, before)
		}
		err := f.Publish(t.Context(), members(5, 5), o.t)
		if err != nil || fmt.Sprint(o.sent) != "[write write write]" || o.at[1].Sub(o.at[0]) < samePace || o.at[2].Sub(o.at[1]) < samePace {
			t.Error(err, o.sent, o.at)
		}
		late, stop := context.WithCancel(t.Context())
		if stop(); !errors.Is(f.Claim(late, tid("stg", 3), "a3", nil), context.Canceled) || time.Since(o.at[2]) >= samePace {
			t.Error("a caller that is gone waits for its turn")
		}
		for _, part := range []string{`"adapter":"a2",`, `,"grant":"` + tid("stg", 2) + `"`, `stg_`, `"claim":{"adapter":"a2","grant":"` + tid("stg", 2) + `"},`} {
			if b := bytes.Replace(o.body, []byte(part), nil, 1); len(b) == len(o.body) {
				t.Error("no", part)
			} else if _, err := decodeCoordination(b); err == nil {
				t.Error("a claim without", part)
			}
		}
	})
}

// A standby grant is the largest of its class, and lasts 10 minutes.
func TestAStandbyGrantIsTheLargest(t *testing.T) {
	if g := StandbyGrant("s", 7, nil); g["seconds"] != 600 || standbyRoom != (r2transport.Room{Bytes: 768 << 20, Writes: 3072, Requests: 24_576}) {
		t.Error(g)
	}
}

func spareGrant(id string, room r2transport.Room) (*r2transport.Account, error) {
	return (&r2transport.Adapter{Name: "x", Generation: 7}).Open(r2transport.Grant{ID: id, Generation: 7, Adapter: "x", Class: r2transport.Standby, Prefixes: []string{"coordination.json"}, Room: room})
}

// The one that read the record before a claim is over, also if the other has published the very same group.
func TestTheOldAdapterIsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		old, f, g := frontier(t, o), frontier(t, o), members(5, 6)
		if err := errors.Join(f.Claim(t.Context(), tid("stg", 1), "new", nil), f.Publish(t.Context(), g, o.t)); err != nil {
			t.Fatal(err)
		}
		tag := o.tag
		for i, want := range []error{storage.ErrLost, ErrStopped, ErrStopped} {
			if err := old.Publish(t.Context(), g, o.t); !errors.Is(err, want) && (i > 0 || !errors.Is(err, storage.ErrOvertaken)) {
				t.Errorf("try %d: %v", i, err)
			}
		}
		if err := f.Publish(t.Context(), members(7, 7), o.t); err != nil || o.tag != tag+1 || o.record(t).Claim.Adapter != "new" {
			t.Errorf("%v, %+v", err, o.record(t))
		}
	})
}

// A claim whose answer was lost is settled by reading, also in a later round. It isn't sent again, and none with another
// name takes its place meanwhile.
func TestALostClaimIsSentOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		f := frontier(t, o)
		o.sent, o.do = nil, append([]string{"lost"}, strings.Fields(strings.Repeat("503 ", 9))...)
		err := f.Claim(t.Context(), tid("stg", 1), "new", nil)
		o.do = nil
		for _, other := range []Claim{{tid("stg", 1), "b"}, {tid("stg", 2), "new"}} {
			if err := f.Claim(t.Context(), other.Grant, other.Adapter, nil); err == nil || f.Now().Claim != nil {
				t.Errorf("%v beside an open claim: %v, now %v", other, err, f.Now().Claim)
			}
		}
		if again := f.Claim(t.Context(), tid("stg", 1), "new", nil); !errors.Is(err, storage.ErrRanOut) || again != nil || *o.record(t).Claim != (Claim{tid("stg", 1), "new"}) || *f.Now().Claim != *o.record(t).Claim || strings.Count(fmt.Sprint(o.sent), "write") != 1 {
			t.Errorf("%v, then %v; sent %s", err, again, o.sent)
		}
	})
}

// Two writes of the record are never closer than samePace, also if the first is a claim that failed.
func TestAFailedClaimKeepsThePace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for n, next := range []func(*Frontier, *one) error{
			func(f *Frontier, _ *one) error { return f.Claim(t.Context(), tid("stg", 1), "new", nil) },
			func(f *Frontier, o *one) error { return f.Publish(t.Context(), members(5, 5), o.t) },
		} {
			o := &one{}
			f := frontier(t, o)
			o.at, o.do = nil, strings.Fields(strings.Repeat("503 ok ", storage.Sends))
			err, writes := f.Claim(t.Context(), tid("stg", 1), "new", nil), len(o.at)
			o.do = nil
			if again := next(f, o); !errors.Is(err, storage.ErrRanOut) || again != nil || len(o.at) != writes+1 || o.at[writes].Sub(o.at[writes-1]) < samePace {
				t.Errorf("%d: %v, then %v; writes at %v", n, err, again, o.at)
			}
		}
	})
}
