package publication

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
)

// one is a storage that holds the coordination record, and proves every group. do is what happens to the next requests,
// "" or "ok" after its end: a status, or "lost", which is applied and not answered.
type one struct {
	body   []byte
	tag    int
	do     []string
	sent   []string // with the account that was charged
	at     []time.Time
	proofs int
	paid   *r2transport.Account // for the last proof
	fails  error
	image  string
	t      *r2transport.Ticket
}

func (o *one) on(a *r2transport.Account) storage.Transport { return charged{o, a} }

type charged struct {
	*one
	a *r2transport.Account
}

func (charged) Place(context.Context) (func(), error) { return func() {}, nil }

func (c charged) Send(_ context.Context, r storage.Request) (storage.Answer, error) {
	do, what := "ok", "read"
	if len(c.do) > 0 {
		do, c.one.do = c.do[0], c.do[1:]
	}
	if r.Create || r.On != "" {
		what = "write"
		c.one.at = append(c.at, time.Now())
	}
	if c.t != nil && c.a == c.t.Retry {
		what += "-later"
	}
	c.one.sent = append(c.sent, what)
	a := storage.Answer{Status: 200, Tag: fmt.Sprint(c.tag), Body: c.body}
	switch write := r.Create || r.On != ""; {
	case write && (r.Create && c.tag > 0 || r.On != "" && r.On != fmt.Sprint(c.tag)):
		a = storage.Answer{Status: 412}
	case write && r.MediaType != "application/json":
		a = storage.Answer{Status: 415}
	case write && (do == "ok" || do == "lost" || do == "untagged"):
		c.one.body, c.one.tag = r.Body, c.tag+1
		a = storage.Answer{Status: 200, Tag: fmt.Sprint(c.tag)}
	case !write && c.tag == 0:
		a = storage.Answer{Status: 404}
	}
	switch do {
	case "ok":
		return a, nil
	case "untagged":
		a.Tag = ""
		return a, nil
	case "lost":
		return storage.Answer{Err: errors.New("closed")}, nil
	}
	return storage.Answer{Status: map[string]int{"503": 503, "403": 403}[do]}, nil
}

func (o *one) Prove(_ context.Context, g Group, a *r2transport.Account) (*Receipt, error) {
	if o.proofs, o.paid = o.proofs+1, a; o.fails != nil {
		return &Receipt{}, o.fails
	}
	r := &Receipt{Kind: "INCREMENTAL", Lineage: "l", TXID: fmt.Sprintf("%016x", 100+g.Last), First: g.First, Last: g.Last, Image: digest(o.image + fmt.Sprint(g.Last)), Tools: Tools{digest("a"), digest("b"), "r v1"}}
	for _, c := range g.Commands {
		r.Members = append(r.Members, Member{c, digest(c)})
	}
	return r, nil
}

func (o *one) record(t *testing.T) *Coordination {
	t.Helper()
	c, err := decodeCoordination(o.body)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func frontier(t *testing.T, o *one) *Frontier {
	t.Helper()
	if o.tag == 0 {
		if err := Begin(t.Context(), o.on(nil), "coordination.json", begun()); err != nil {
			t.Fatal(err)
		}
	}
	f, err := OpenFrontier(t.Context(), "coordination.json", 7, o, o.on, nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.t == nil {
		o.t = &r2transport.Ticket{First: &r2transport.Account{}, Retry: &r2transport.Account{}}
	}
	o.sent, o.at = nil, nil
	return f
}

func members(first, last int64) Group {
	g := Group{First: first, Last: last}
	for n := first; n <= last; n++ {
		g.Commands = append(g.Commands, tid("cmd", int(n)))
	}
	return g
}

func TestAGroupIsPublishedByOneUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		f, began := frontier(t, o), time.Now()
		last := o.record(t)
		for i, g := range []Group{members(5, 5), members(6, 8), members(9, 9)} {
			if err := f.Publish(t.Context(), g, o.t); err != nil {
				t.Fatal(err)
			}
			c := o.record(t)
			if c.Sequence != g.Last || c.TXID != c.Receipt.TXID || c.Receipt.First != g.First || len(c.Receipt.Members) != len(g.Commands) || c.Replaces == nil || *c.Replaces != last.Update || c.Update == last.Update || c.Generation != 7 {
				t.Fatalf("%+v", c)
			}
			if now := f.Now(); now.Update != c.Update || o.proofs != i+1 || o.paid != o.t.First {
				t.Errorf("now %+v, %d proofs", now, o.proofs)
			}
			last = c
		}
		// The first update of a process looks before it sends, because an earlier process may have sent one.
		if got := strings.Join(o.sent, " "); got != "read write write write" {
			t.Errorf("sent %s", got)
		}
		if o.at[0].Sub(began) < samePace {
			t.Errorf("the first came %s after the start", o.at[0].Sub(began)) // an earlier process may have just written
		}
		for i := range o.at[1:] {
			if o.at[i+1].Sub(o.at[i]) < samePace {
				t.Errorf("update %d came %s after the one before", i+1, o.at[i+1].Sub(o.at[i]))
			}
		}
		for _, other := range []int64{6, 8} {
			if _, err := OpenFrontier(t.Context(), "", other, o, o.on, nil); !errors.Is(err, ErrStopped) {
				t.Errorf("generation %d: %v", other, err)
			}
		}
	})
}

func TestARoundOfThePublicationGoesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		f := frontier(t, o)
		if err := f.Publish(t.Context(), members(5, 5), o.t); err != nil {
			t.Fatal(err)
		}
		g := members(6, 6)
		o.fails = errors.New("away")
		for _, pays := range []*r2transport.Account{o.t.First, o.t.Retry, o.t.Retry} {
			if err := f.Publish(t.Context(), g, o.t); !errors.Is(err, o.fails) || o.paid != pays {
				t.Fatalf("%v; the retry part paid: %t", err, o.paid == o.t.Retry)
			}
		}
		o.fails, o.proofs, o.paid, o.sent, o.at = nil, 0, nil, nil, nil
		o.do = strings.Fields("503 503 503 503 503 503 503 503 503 503 ok 503 503 ok lost 503")
		var errs []error
		for range 9 { // the first round, one whose reads fail, one whose send fails, one that sends and hears nothing, and one that sees it
			err := f.Publish(t.Context(), g, o.t)
			if errs = append(errs, err); err == nil {
				break
			}
			if !errors.Is(err, storage.ErrRanOut) || f.Now().Sequence != 5 {
				t.Fatalf("%v, at %d", err, f.Now().Sequence)
			}
			sent := len(o.sent)
			for _, other := range []Group{members(6, 7), members(5, 6), {6, 6, []string{tid("cmd", 9)}}, {6, 7, g.Commands}} {
				if err := f.Publish(t.Context(), other, o.t); err == nil || len(o.sent) != sent {
					t.Fatalf("another group meanwhile: %v", err)
				}
			}
		}
		if f.Now().Sequence != 6 || o.record(t).Update != f.Now().Update || o.proofs != 1 || o.paid != o.t.Retry || errs[len(errs)-1] != nil {
			t.Errorf("%d proofs, %v", o.proofs, errs)
		}
		if got := strings.Join(o.sent, " "); got != "write read read read read"+strings.Repeat(" read-later", 6)+" write-later read-later read-later write-later read-later read-later" {
			t.Errorf("sent %s", got)
		} else if gap := o.at[2].Sub(o.at[1]); gap < samePace {
			t.Errorf("a round sent %s after the failed one before it", gap)
		}
		if err := f.Publish(t.Context(), members(9, 9), o.t); err == nil {
			t.Error("a group with a gap before it was published")
		}
		gone, stop := context.WithCancel(t.Context())
		stop()
		o.sent = nil
		if before := time.Now(); !errors.Is(f.Publish(gone, members(7, 7), o.t), context.Canceled) || time.Since(before) != 0 || len(o.sent) != 0 {
			t.Errorf("a caller who gave up waits, or sent %v", o.sent)
		}
		if err := f.Publish(t.Context(), members(7, 7), o.t); err != nil || o.proofs != 2 {
			t.Errorf("the next one after that: %d proofs, %v", o.proofs, err)
		}
	})
}

func TestAnAnswerWithoutATagIsReadAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		f := frontier(t, o)
		o.do = strings.Fields("ok untagged 503")
		if err := f.Publish(t.Context(), members(5, 5), o.t); !errors.Is(err, storage.ErrRanOut) {
			t.Fatal(err)
		}
		for _, g := range []Group{members(5, 5), members(6, 6)} {
			if err := f.Publish(t.Context(), g, o.t); err != nil {
				t.Fatal(err)
			}
		}
	})
}
