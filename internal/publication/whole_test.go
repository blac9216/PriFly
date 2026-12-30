package publication

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// openGrants takes each ticket from the one grant.
type openGrants struct{ *proving }

func (g openGrants) Take(_ context.Context, _ *store.View, _ store.Size, had *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error) {
	if had != nil {
		return had, nil, nil
	}
	k, err := g.grant.Ticket(r2transport.Room{Bytes: 100 << 20, Writes: 100, Requests: 200})
	return k, nil, err
}

func (g openGrants) Give(k *r2transport.Ticket) { k.Release() }

// coordinates sends the coordination record's requests, and charges a.
func (p *proving) coordinates(a *r2transport.Account) storage.Transport {
	p.Meter.Use(CoordinationClient, a)
	return p.via.For(CoordinationClient)
}

// processes begins a Factory with one published command, and returns what starts a process of its generation.
func processes(t *testing.T, p *proving) func() (*Lane, *Frontier) {
	on := p.coordinates
	g, receipt, err := p.group(t, 1)
	if err := errors.Join(err, p.pub.publish(t.Context(), g, nil)); err != nil { // a Factory begins with one published command
		t.Fatal(err)
	}
	first := begun()
	first.Factory, first.Sequence, first.Lineage, first.TXID, first.Receipt = p.Factory, 1, "db/1/", receipt.TXID, receipt
	if err := Begin(t.Context(), on(p.grant), "coordination.json", first); err != nil {
		t.Fatal(err)
	}
	return func() (*Lane, *Frontier) {
		p.synced, p.at = 0, 0 // it doesn't know what was copied
		f, err := OpenFrontier(t.Context(), "coordination.json", 7, p.Prover, on, p.grant)
		if err != nil {
			t.Fatal(err)
		}
		l, err := New(t.Context(), p.db, f, p.snap, map[string]Type{"project.change": {}}, 7, p.dir, openGrants{p})
		if err != nil {
			t.Fatal(err)
		}
		l.Replaced = f.Replaced
		p.Published = f.Proven
		p.Discard() // as a restart does
		return l, f
	}
}

// whole takes commands the whole way: ticket, commit, copy, proof, update, release. Then a second process of the same generation.
func whole(t *testing.T, p *proving) {
	process := processes(t, p)
	l, f := process()
	send := func(n int) Answer {
		t.Helper()
		a, err := l.Submit(t.Context(), command(n, "project.change", "a"), change(n, int64(n)))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	for n := 2; n <= 4; n++ {
		if n == 4 { // the reply of the update is lost
			lost := false
			p.s3.Answer = func(r *http.Request) int {
				if r.Method == "PUT" && r.URL.Path == "/b/coordination.json" && !lost {
					lost = true
					return 1503
				}
				return 0
			}
		}
		if a := send(n); a.Disposition != Released || a.Sequence != int64(n) {
			t.Fatalf("%+v", a)
		}
		if c := f.Now(); c.Sequence != int64(n) || c.Receipt.TXID != fmt.Sprintf("%016x", p.Image.At) || c.Receipt.Image != p.Image.SHA256 {
			t.Fatalf("%+v", c)
		}
	}
	b := p.s3.Objects["coordination.json"]
	if c, err := decodeCoordination(b); err != nil || c.Sequence != 4 || c.Update != f.Now().Update {
		t.Fatalf("%+v, %v", c, err)
	}
	// The update itself is stored and its answer lost for good. The next process finds the group published, and goes on.
	p.s3.Answer = func(r *http.Request) int {
		if r.URL.Path != "/b/coordination.json" {
			return 0
		} else if r.Method == "PUT" {
			return 1503
		}
		return 503
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan Answer)
	go func() {
		a, _ := l.Submit(ctx, command(5, "project.change", "a"), change(5, 5))
		done <- a
	}()
	for failed := error(nil); failed == nil; {
		_, failed, _ = l.Pending()
	}
	cancel()
	if a := <-done; a.Disposition != Unresolved {
		t.Fatalf("%+v", a)
	}
	p.s3.Answer = nil
	l, f = process()
	if err := l.Retry(t.Context()); err != nil || f.Now().Sequence != 5 {
		t.Fatalf("%v, %+v", err, f.Now())
	}
	if a := send(6); a.Disposition != Released || a.Sequence != 6 {
		t.Fatalf("%+v", a)
	}
}

func TestACommandGoesTheWholeWay(t *testing.T) {
	t.Parallel()
	p, _ := copied(t)
	whole(t, p)
}

func TestTheWholeWayWithLitestream(t *testing.T) {
	p, _ := withLitestream(t, "")
	whole(t, p)
}

// A file needs its size of the reserve in each round, and Litestream's message doesn't say when that is not left.
func TestLargeFilesHaveFewerRounds(t *testing.T) {
	for mibs, rounds := range map[int]int{21: 3, 70: 0} {
		p, _ := withLitestream(t, "")
		l, _ := processes(t, p)()
		p.s3.Answer = func(r *http.Request) int { return map[bool]int{true: 503}[r.Method == "PUT"] }
		body := make([]byte, mibs*mib/2)
		rand.Read(body)
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		w := project(2, 2)
		w.Records = append(w.Records, map[string]any{"kind": "policy", "schema_version": 1, "id": tid("pol", 2), "revision": 1, "project": map[string]any{"kind": "project", "id": tid("prj", 1)}, "statement": hex.EncodeToString(body)})
		l.Submit(ctx, command(2, "project.change", "a"), func(*store.View) (store.Write, error) { return w, nil })
		stop()
		n := 0
		for ; !errors.Is(l.Retry(t.Context()), ErrStops) && n < 24; n++ {
		}
		if n != rounds {
			t.Errorf("a file of %d MiB had %d later rounds, not %d", mibs, n, rounds)
		}
	}
}
