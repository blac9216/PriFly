package publication

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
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
		p.Meter = &r2transport.Meter{}
		p.Meter.Use(CompactionClient, p.grant)
		f, err := OpenFrontier(t.Context(), "coordination.json", 7, p.Prover, on, p.grant)
		if err != nil {
			t.Fatal(err)
		}
		l, err := New(t.Context(), p.db, f, p.snap, map[string]Type{"project.change": {}}, 7, p.dir, openGrants{p})
		if err != nil {
			t.Fatal(err)
		}
		l.Replaced = f.Replaced
		l.Audited = func() *store.Audit {
			at, image, _ := f.Proven()
			return &store.Audit{Position: at, Image: image, At: time.Now()}
		}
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
	for _, every := range []bool{false, true} { // each file with every page: a receipt and an audit were replaced in it
		t.Run(fmt.Sprint(every), func(t *testing.T) {
			t.Parallel()
			p, c := copied(t)
			c.whole = every
			whole(t, p)
		})
	}
}

func TestTheWholeWayWithLitestream(t *testing.T) {
	p, _ := withLitestream(t, "")
	whole(t, p)
}

// goesOn has later rounds of the real steps: the copy, if Litestream makes it, the proof and the update.
func goesOn(t *testing.T, p *proving, c *copier) {
	copies := c == nil
	process, n, stops := processes(t, p), 2, 0
	l, f := process()
	l.Submit(t.Context(), command(2, "project.change", "a"), change(2, 2)) // a new image's restore has no room in a later round
	answers := func(status int, method, of string) func() int {
		p.s3.Lock()
		defer p.s3.Unlock()
		p.s3.Seen, p.s3.Answer = nil, func(r *http.Request) int {
			return map[bool]int{true: status}[r.Method == method && strings.Contains(r.URL.Path, of)]
		}
		return func() int { p.s3.Lock(); defer p.s3.Unlock(); return len(p.s3.Seen) }
	}
	fails := func() (failed error) { // the first round of one more command
		n++
		l.Helpless, l.OnStop = []error{ErrStopped}, func(error) { stops++; p.Silence() }
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go l.Submit(ctx, command(n, "project.change", "a"), change(n, int64(n)))
		for ; failed == nil && f.Now().Sequence < int64(n); time.Sleep(10 * time.Millisecond) { // Litestream may find a stored file by itself
			_, failed, _ = l.Pending()
		}
		return failed
	}
	published := func() {
		t.Helper()
		answers(0, "", "")
		if err := l.Retry(t.Context()); err != nil || f.Now().Sequence != int64(n) || p.Image.At != 0 && f.Now().Receipt.TXID != fmt.Sprintf("%016x", p.Image.At) { // 0: discarded after an unclear update
			t.Fatalf("%v, %+v", err, f.Now())
		}
	}
	for _, c := range []struct {
		status     int // above 1000 the write is stored
		method, of string
	}{{503, "GET", ".ltx"}, {1412, "PUT", "coordination.json"}, {503, "PUT", "/0000/"}, {1503, "PUT", "/0000/"}} {
		if c.of == "/0000/" && !copies {
			continue
		}
		answers(c.status, c.method, c.of)
		if err := fails(); errors.Is(err, ErrStops) {
			t.Fatal(c, err)
		}
		seen := answers(c.status, c.method, c.of)
		if err := l.Retry(t.Context()); errors.Is(err, ErrStops) || seen() > 8 || seen() == 0 && f.Now().Sequence < int64(n) {
			t.Errorf("%v: %d requests in a later round: %v", c, seen(), err)
		}
		published()
	}
	seen := answers(403, map[bool]string{true: "PUT", false: "GET"}[copies], ".ltx")
	if err := fails(); !errors.Is(err, ErrStops) || stops != 1 {
		t.Errorf("refused: %v, told %d times", err, stops)
	}
	before := seen()
	time.Sleep(map[bool]time.Duration{true: 20 * time.Second}[copies]) // Litestream would send more by itself
	if _, err := p.Charge(CoordinationClient, r2transport.Request{}); l.Retry(t.Context()) == nil || seen() != before || before > 8 || !errors.Is(err, r2transport.ErrNoGrant) {
		t.Errorf("sent after a refusal: %d requests before, and %d after: %v", before, seen(), err)
	}
	l, f = process()
	published()
	if c != nil {
		c.whole = true
		rot(t, p)
		if err := fails(); !errors.Is(err, ErrStops) || !errors.Is(err, replica.ErrMismatch) || stops != 2 {
			t.Errorf("a damaged row in a file with every page: %v", err)
		}
	}
}

// Whatever stops the lane, nobody sends any more: not an upload that begins, nor one whose room was reserved before.
func TestNothingIsSentAfterAStop(t *testing.T) {
	t.Parallel()
	for what, happens := range map[string]func(*proving, *copier){
		"a refused key": func(p *proving, _ *copier) { p.s3.Answer = func(*http.Request) int { return 403 } },
		"a damaged file": func(p *proving, c *copier) {
			p.Discard()
			c.stock = func(b []byte) ([]byte, error) { return b[1:], nil }
		},
	} {
		p, c := copied(t)
		l, _ := processes(t, p)()
		p.via.Clients["factory"] = r2transport.Client{Prefix: "db/1/a/"}
		p.Meter.Use("factory", p.grant)
		var paused error
		u := &artifacts.Uploads{Prefix: "db/1/a/", Grants: r2transport.Uploads{Transport: p.via, Meter: p.Meter, Client: "factory"}, OnPause: func(_ string, err error, _ time.Time) { paused = err }}
		put := func(body string) error {
			ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer stop()
			_, err := u.Put(ctx, "x/y", []byte(body), func(context.Context) error { return nil })
			return err
		}
		reserved, err := u.Grants.Reserve(t.Context(), 10, 2, 2)
		if err := errors.Join(err, put("before")); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		l.Helpless, l.OnStop = []error{ErrStopped}, func(error) {
			if _, err, _ := l.Pending(); !errors.Is(err, ErrStops) { // whoever is told may ask at once
				t.Error(what, err)
			}
			p.Silence()
			stop()
		}
		happens(p, c)
		l.Submit(ctx, command(2, "project.change", "a"), change(2, 2))
		p.s3.Answer, p.s3.Seen = nil, nil
		for _, body := range []string{"x", "y"} { // the first refusal doesn't end it, and a renewal neither
			_, err := reserved.Send(t.Context(), storage.Request{Create: true, Key: "db/1/a/" + body, MediaType: "x/y", Body: []byte(body)})
			if put(body); !errors.Is(err, r2transport.ErrNoGrant) || !errors.Is(paused, r2transport.ErrNoGrant) {
				t.Errorf("%s: an upload reserved before: %v, and a new one: %v", what, err, paused)
			}
			for _, client := range []string{"factory", CoordinationClient, PlanClient, CompactionClient, LitestreamClient} {
				p.Meter.Use(client, p.grant)
				if _, err := p.Charge(client, r2transport.Request{Key: "db/1/x"}); !errors.Is(err, r2transport.ErrNoGrant) {
					t.Errorf("%s: %s may send: %v", what, client, err)
				}
			}
		}
		if len(p.s3.Seen) != 0 {
			t.Errorf("%s: sent after the stop: %q", what, p.s3.Seen)
		}
	}
}

func TestTheRealStepsGoOn(t *testing.T) {
	t.Parallel()
	p, c := copied(t)
	goesOn(t, p, c)
}

func TestTheRealStepsGoOnWithLitestream(t *testing.T) {
	settings, _ := replica.Settings()
	p, _ := withLitestream(t, settings+"levels:\n  - interval: 24h\n") // its compaction would be counted among a round's requests
	goesOn(t, p, nil)
}

// A file needs its size of the reserve in each round, and Litestream's message doesn't say when that is not left.
func TestLargeFilesHaveFewerRounds(t *testing.T) {
	approved, _ := replica.Settings()
	for mibs, rounds := range map[int]int{21: 2, 70: 0} {
		p, _ := withLitestream(t, approved+"    checkpoint-interval: 24h\n") // each makes a small file, which a round sends before the large one
		l, _ := processes(t, p)()
		p.s3.Lock() // Litestream asks it already
		p.s3.Answer = func(r *http.Request) int { return map[bool]int{true: 503}[r.Method == "PUT"] }
		p.s3.Unlock()
		body := make([]byte, mibs*mib/2)
		rand.Read(body)
		ctx, stop := context.WithCancel(t.Context())
		w := project(2, 2)
		w.Records = append(w.Records, map[string]any{"kind": "policy", "schema_version": 1, "id": tid("pol", 2), "revision": 1, "project": map[string]any{"kind": "project", "id": tid("prj", 1)}, "statement": hex.EncodeToString(body)})
		go func() {
			l.Submit(ctx, command(2, "project.change", "a"), func(*store.View) (store.Write, error) { return w, nil })
			stop()
		}()
		for failed := error(nil); failed == nil && ctx.Err() == nil; time.Sleep(10 * time.Millisecond) { // the first round may take minutes
			_, failed, _ = l.Pending()
		}
		stop()
		n := 0
		for ; !errors.Is(l.Retry(t.Context()), ErrStops) && n < 24; n++ {
		}
		if n != rounds {
			t.Errorf("a file of %d MiB had %d later rounds, not %d", mibs, n, rounds)
		}
	}
}
