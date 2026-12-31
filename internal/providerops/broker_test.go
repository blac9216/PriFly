package providerops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/store"
)

// provider is a stand-in that makes a thing for each request, and can lose its reply, hide it or refuse to be read.
type provider struct {
	t      *testing.T
	b      *Broker
	mu     sync.Mutex
	things []string // the markers of what it made
	asked  []string // about these
	sent   int
	lose   bool
	says   *Outcome // instead of what is true
	hidden string   // why a look finds nothing
	stale  error    // why it may not be sent any more
	during func()
	looks  func() // during a look
}

func (p *provider) Allowed(ctx context.Context, v *store.View, o Obligation) error {
	var now Obligation
	if raw, _, err := v.Record(ctx, o.ID); errors.Join(err, json.Unmarshal(raw, &now)) != nil || now != o {
		p.t.Errorf("asked about %+v, and %+v is published", o, now)
	}
	return p.stale
}

func (p *provider) Send(ctx context.Context, o Obligation) Outcome {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := saved(p.t, p.b.Book, o.ID); now != o || o.Step != Armed || o.Payload != "make it" || o.PayloadDigest != digest("make it") || o.ArmedBy != p.b.Generation {
		p.t.Errorf("sent while %+v is published: %+v", now, o)
	}
	p.sent++
	if p.during != nil {
		p.during()
	}
	if p.says != nil {
		return *p.says
	}
	p.things = append(p.things, o.ID)
	if p.lose {
		return Outcome{Done: true, Why: "no reply\xff"} // done, it says, and doesn't prove it
	}
	return Outcome{Done: true, Evidence: "made as \xff" + o.ID}
}

func (p *provider) Look(_ context.Context, o Obligation) Outcome {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.asked = append(p.asked, o.ID); p.looks != nil {
		p.looks()
	}
	if now := saved(p.t, p.b.Book, o.ID); now != o || o.Step == Prepared {
		p.t.Errorf("asked about %+v, and %+v is published", o, now)
	}
	if p.says != nil {
		return *p.says
	}
	for _, id := range p.things {
		if id == o.ID && p.hidden == "" {
			return Outcome{Done: true, Evidence: "found " + id}
		}
	}
	return Outcome{Why: p.hidden}
}

func (p *provider) at(id string) string { return at(p.t, p.b.Book, id) }

// down makes the storage fail.
func down(d *attempttest.DB) { d.Port.Fail.Store(new(context.CancelFunc(func() {}))) }

func on(t *testing.T, d *attempttest.DB) *provider {
	p := &provider{t: t}
	p.b = &Broker{Book: book(d), Profiles: map[ProfileID]Profile{one: p}}
	return p
}

func (p *provider) prepared(n int, conflict string) string {
	p.t.Helper()
	id, err := p.b.Prepare(ctx, command(n), operation(conflict))
	if err != nil {
		p.t.Fatal(err)
	}
	return id
}

func (p *provider) want(id, step string, sent int) {
	p.t.Helper()
	if now := p.at(id); now != step || p.sent != sent {
		p.t.Errorf("%s and sent %d times, not %s and %d", now, p.sent, step, sent)
	}
}

func TestSentOnceAndOnlyWhenArmed(t *testing.T) {
	d := attempttest.Begin(t, Types())
	p := on(t, d)
	id := p.prepared(10, "a")
	if again := p.prepared(10, "a"); again != id {
		t.Error("the same command made two:", id, again)
	}
	p.want(id, Prepared, 0)
	if _, err := p.b.Prepare(ctx, command(11), operation("a")); !errors.Is(err, ErrConflict) {
		t.Error("prepared holds nothing:", err)
	}
	p.stale = errors.New("its source has changed")
	if err := p.b.Send(ctx, id); !errors.Is(err, p.stale) || p.at(id) != Prepared {
		t.Error("armed although it may not be sent:", err)
	}
	p.stale = nil
	p.during = func() {
		if err := errors.Join(p.b.Send(ctx, id), p.b.Reconcile(ctx)); !errors.Is(err, ErrSending) || p.at(id) != Armed {
			t.Error("while it is sent:", err, p.at(id))
		}
	}
	var wait sync.WaitGroup
	var done atomic.Int32
	for range 8 {
		wait.Go(func() {
			if err := p.b.Send(ctx, id); err == nil {
				done.Add(1)
			} else if !errors.Is(err, ErrSending) && !errors.Is(err, store.ErrStep) {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if p.want(id, Succeeded, 1); done.Load() != 1 {
		t.Error("sent for", done.Load())
	}
	if err := p.b.settle(ctx, id, Outcome{Evidence: "an old answer"}); err != nil || p.at(id) != Succeeded {
		t.Error("an older answer counted:", err)
	}
	p.prepared(11, "a") // the scope is free again
}

// Whatever is not known to be published is not sent, not even once it is published after all.
func TestNothingIsSentOnALateArm(t *testing.T) {
	d := attempttest.Begin(t, Types())
	p := on(t, d)
	id, other := p.prepared(10, "a"), p.prepared(11, "b")
	p.b.Profiles = nil
	if err := p.b.Send(ctx, other); !errors.Is(err, ErrProfile) {
		t.Error("its profile is not admitted:", err)
	}
	p.want(other, Prepared, 0)
	p.b.Profiles = map[ProfileID]Profile{one: p}
	down(d)
	wait, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if err := p.b.Send(wait, id); err == nil {
		t.Error("sent before it was published")
	}
	p.want(id, Prepared, 0)
	d.Port.Fail.Store(nil)
	if err := d.Lane.Retry(ctx); err != nil {
		t.Fatal(err)
	}
	p.want(id, Armed, 0) // from now on nobody knows that it was not sent
	if err := p.b.Send(ctx, id); !errors.Is(err, store.ErrStep) {
		t.Error("sent on an old arm:", err)
	}
	p.want(id, Armed, 0)
}

// It is armed and withdrawn at the same moment: one of them wins.
func TestSentOrWithdrawn(t *testing.T) {
	p := on(t, attempttest.Begin(t, Types()))
	for i := range 6 {
		id, sent, both := p.prepared(10+i, "a"), p.sent, make(chan error)
		go func() { both <- p.b.Withdraw(ctx, id, "x") }()
		in := p.b.Send(ctx, id)
		if out, now := <-both, p.at(id); (in == nil) == (out == nil) || (in == nil) != (now == Succeeded) || (in == nil) != (p.sent == sent+1) {
			t.Fatal(in, out, now, p.sent-sent)
		}
	}
}

// What a profile proves is saved as it said it, and a proved outcome is final. A text that nobody can read proves nothing.
func TestWhatIsProved(t *testing.T) {
	p := on(t, attempttest.Begin(t, Types()))
	for i, c := range []struct {
		says                    Outcome
		step, evidence, unknown string
	}{
		{Outcome{Evidence: "refused\xff"}, Failed, "refused\ufffd", ""}, {Outcome{Done: true, Evidence: " made\xff"}, Succeeded, " made\ufffd", ""},
		{Outcome{Done: true, Evidence: " \n\u00a0", Why: "blank\xff"}, Unknown, "", "nothing proves its outcome: blank\ufffd"},
		{Outcome{Evidence: "\x00\u200b"}, Unknown, "", "nothing proves its outcome: "}, {Outcome{Done: true, Evidence: "\xff"}, Unknown, "", "nothing proves its outcome: "},
	} {
		id := p.prepared(10+i, fmt.Sprint(i))
		p.says = &c.says
		if err := p.b.Send(ctx, id); err != nil {
			t.Error(err)
		}
		o := saved(t, p.b.Book, id)
		if o.Step != c.step || o.Evidence != c.evidence || o.Unknown != c.unknown {
			t.Errorf("%+v is saved as %+v", c.says, o)
		}
		if _, err := p.b.Prepare(ctx, command(20+i), operation(fmt.Sprint(i))); errors.Is(err, ErrConflict) != (c.step == Unknown) {
			t.Errorf("%+v: its scope: %v", c.says, err)
		}
		if err := p.b.settle(ctx, id, Outcome{Done: !c.says.Done, Evidence: "later"}); err != nil || (saved(t, p.b.Book, id) != o) != (c.step == Unknown) {
			t.Errorf("%+v, and a later answer: %+v, %v", c.says, saved(t, p.b.Book, id), err)
		}
	}
	id := p.prepared(30, "x")
	p.during = func() { p.b.Generation-- } // so that nothing more can be saved
	if err := p.b.Send(ctx, id); !errors.Is(err, ErrGeneration) || p.at(id) != Armed {
		t.Error("nobody hears that the outcome isn't saved:", err)
	}
}

func TestTheClientSendsOnce(t *testing.T) {
	var got, from []string // each request's path, and its connection
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got, from = append(got, r.URL.Path+" "+r.Proto), append(from, r.RemoteAddr); r.URL.Path == "/moved" {
			http.Redirect(w, r, "/ok", http.StatusTemporaryRedirect)
		} else if r.URL.Path == "/drop" {
			panic(http.ErrAbortHandler)
		} else if r.URL.Path == "/slow" {
			<-r.Context().Done()
			panic(http.ErrAbortHandler) // an answer could still reach a client that is only just giving up
		}
	}))
	s.EnableHTTP2 = true // as GitHub does
	s.StartTLS()
	c := Client(time.Second)
	c.Transport.(*http.Transport).TLSClientConfig = s.Client().Transport.(*http.Transport).TLSClientConfig
	for _, path := range []string{"/ok", "/moved", "/ok", "/drop", "/slow"} {
		r, err := c.Get(s.URL + path) // a GET is what Go repeats most readily
		if (err == nil) != (path != "/drop" && path != "/slow") {
			t.Error(path, err)
		} else if err == nil {
			r.Body.Close()
		}
	}
	s.Close() // waits for the handlers
	if slices.Sort(from); fmt.Sprint(got) != "[/ok HTTP/1.1 /moved HTTP/1.1 /ok HTTP/1.1 /drop HTTP/1.1 /slow HTTP/1.1]" || len(slices.Compact(from)) != 5 {
		t.Error(got, from)
	}
}

func TestALostReply(t *testing.T) {
	d := attempttest.Begin(t, Types())
	p := on(t, d)
	p.lose, p.hidden = true, "not found"
	gone, cancel := context.WithCancel(ctx)
	p.during = cancel // the caller goes while it is sent
	id := p.prepared(10, "a")
	if err := p.b.Send(gone, id); err != nil {
		t.Fatal(err)
	}
	p.want(id, Unknown, 1)
	for _, why := range []string{"not found", "permission denied"} {
		p.hidden = why
		if err := p.b.Reconcile(ctx); err != nil {
			t.Error(err)
		}
		if err := p.b.Send(ctx, id); !errors.Is(err, store.ErrStep) {
			t.Error("sent again:", err)
		}
		if err := p.b.Withdraw(ctx, id, "why"); !errors.Is(err, store.ErrStep) {
			t.Error("withdrawn:", err)
		}
		if _, err := p.b.Prepare(ctx, command(11), operation("a")); !errors.Is(err, ErrConflict) {
			t.Error("another one for the same scope:", err)
		}
		p.want(id, Unknown, 1)
	}
	if p.hidden = ""; p.b.Reconcile(ctx) != nil {
		t.Error("not reconciled")
	}
	p.want(id, Succeeded, 1)
	refused := p.prepared(12, "b")
	if err := p.b.Send(ctx, refused); err != nil {
		t.Fatal(err)
	}
	if err := p.b.Reconcile(gone); !errors.Is(err, context.Canceled) {
		t.Error("nobody could be asked, and nobody hears of it:", err)
	}
	p.says = &Outcome{Evidence: "it was refused"} // a look can prove that too
	if err, o := p.b.Reconcile(ctx), saved(t, p.b.Book, refused); err != nil || o.Step != Failed || o.Evidence != "it was refused" {
		t.Error(err, o)
	}
}

// One that can't be saved keeps none of the others from being asked about, the ones before it and the ones after it.
func TestOneThatFails(t *testing.T) {
	p := on(t, attempttest.Begin(t, Types()))
	for bad := range 4 { // the last time, all fail
		ids := []string{p.prepared(10+3*bad, "a"), p.prepared(11+3*bad, "b"), p.prepared(12+3*bad, "c")}
		slices.Sort(ids) // they are asked about in this order
		for i, id := range ids {
			if err := p.b.step(ctx, id, func(_ *store.View, o *Obligation) error {
				if o.Step, o.ArmedBy = Armed, 7; i == bad || bad == 3 {
					o.ArmedBy = 8 // so this generation may save nothing about it
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		p.things, p.asked = ids, nil
		if err := p.b.Reconcile(ctx); !errors.Is(err, ErrGeneration) || !strings.Contains(err.Error(), ids[bad%3]) || strings.Count(err.Error(), "pob_") != 1+bad/3*2 || !slices.Equal(p.asked, ids) {
			t.Errorf("number %d fails: %v; asked about %q, not %q", bad, err, p.asked, ids)
		}
		for i, id := range ids {
			if now := p.at(id); (now == Succeeded) == (i == bad || bad == 3) {
				t.Errorf("number %d fails, and %d is %s", bad, i, now)
			}
		}
		p.b.Generation = 8
		if err := p.b.Reconcile(ctx); err != nil {
			t.Error(err)
		}
		p.b.Generation = 7
	}
}

func TestOneThatIsProvedMeanwhile(t *testing.T) {
	p := on(t, attempttest.Begin(t, Types()))
	p.lose, p.hidden = true, "not found"
	scopes := map[string]string{p.prepared(10, "a"): "a", p.prepared(11, "b"): "b"}
	ids := slices.Sorted(maps.Keys(scopes)) // they are asked about in this order
	unsent := errors.Join(p.b.Send(ctx, ids[0]), p.b.Send(ctx, ids[1]))
	var saved error
	var next string
	p.looks = func() { // while the first is asked about, the second is proved, and the next one gets its scope
		saved = p.b.settle(ctx, ids[1], Outcome{Done: true, Evidence: "made"})
		next = p.prepared(14, scopes[ids[1]])
	}
	if err := errors.Join(unsent, p.b.Reconcile(ctx), saved); err != nil || !slices.Equal(p.asked, ids[:1]) {
		t.Errorf("asked about %q, not %q alone: %v", p.asked, ids[0], err)
	}
	p.want(ids[0], Unknown, 2)
	p.want(ids[1], Succeeded, 2)
	p.want(next, Prepared, 2)
	if err := p.b.Send(ctx, next); err != nil {
		t.Error(err)
	}
	p.want(next, Unknown, 3)

	ids = []string{p.prepared(12, "c"), p.prepared(13, "d")}
	unsent = errors.Join(p.b.Send(ctx, ids[0]), p.b.Send(ctx, ids[1]))
	gone, cancel := context.WithCancel(ctx)
	p.looks = cancel
	if err := p.b.Reconcile(gone); unsent != nil || err == nil || !strings.Contains(err.Error(), ids[0]) || !strings.Contains(err.Error(), ids[1]) {
		t.Errorf("nobody hears that these can't be read any more, %q: %v", ids, err)
	}
}

// A later generation takes over what may have been sent, and never sends it.
func TestARestart(t *testing.T) {
	d := attempttest.Begin(t, Types())
	p := on(t, d)
	id, waits := p.prepared(10, "a"), p.prepared(11, "b")
	arm := func(_ *store.View, o *Obligation) error { o.Step, o.ArmedBy = Armed, 7; return nil }
	if err := errors.Join(p.b.step(ctx, id, arm), d.Store.Copy(ctx, filepath.Join(d.Dir, "later")), d.Store.Close()); err != nil {
		t.Fatal(err)
	}
	q := on(t, attempttest.Open(t, d.Dir, "later", Types()))
	q.b.Generation, q.hidden, q.b.Profiles = 8, "not found", nil
	if err := q.b.Reconcile(ctx); err != nil || !strings.HasSuffix(saved(t, q.b.Book, id).Unknown, ErrProfile.Error()) {
		t.Error("without its profile:", err, saved(t, q.b.Book, id))
	}
	q.want(id, Unknown, 0)
	q.b.Profiles, q.lose = map[ProfileID]Profile{one: q}, true
	if err := errors.Join(q.b.Reconcile(ctx), q.b.Send(ctx, waits)); err != nil {
		t.Error("what was only prepared can still be sent:", err)
	}
	q.want(waits, Unknown, 1)
	if err := q.b.Send(ctx, id); !errors.Is(err, store.ErrStep) {
		t.Error("a restart sent it:", err)
	}
	if _, err := q.b.Prepare(ctx, command(12), operation("a")); !errors.Is(err, ErrConflict) {
		t.Error("a restart freed it:", err)
	}
	q.b.Generation = 7
	if err := q.b.Reconcile(ctx); !errors.Is(err, ErrGeneration) {
		t.Error("the generation before the one that armed it:", err)
	}
	q.want(id, Unknown, 1)
	q.want(waits, Unknown, 1)
	q.b.Generation, q.hidden, q.things = 8, "", []string{id, waits}
	if err := q.b.Reconcile(ctx); err != nil {
		t.Error(err)
	}
	q.want(id, Succeeded, 1)
	q.want(waits, Succeeded, 1)
}

func TestLater(t *testing.T) {
	gone, stop := context.WithCancel(ctx)
	if start := time.Now(); Later(ctx, 20*time.Millisecond) != nil || time.Since(start) < 20*time.Millisecond {
		t.Error("it doesn't wait")
	}
	stop()
	if err := Later(gone, time.Hour); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
