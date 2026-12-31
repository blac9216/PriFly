package publication

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/store"
)

// keeper is a replica that gives back what was recorded, unless fails says why not.
type keeper struct {
	mu    sync.Mutex
	began []time.Duration // since the start
	start time.Time
	at    []uint64
	takes time.Duration
	fails func() error
	other bool
	runs  int
}

func (k *keeper) Restore(ctx context.Context, client string, at uint64, path string) error {
	k.mu.Lock()
	if k.runs++; k.runs > 1 || client != AuditClient {
		panic("two audits at once, or another client")
	}
	k.began, k.at = append(k.began, time.Since(k.start)), append(k.at, at)
	takes, fails := k.takes, k.fails
	k.mu.Unlock()
	defer func() { k.mu.Lock(); k.runs--; k.mu.Unlock() }()
	if err := os.WriteFile(path+".tmp", []byte("half"), 0o600); err != nil { // Litestream's, until it ends
		return err
	}
	select {
	case <-time.After(takes):
	case <-ctx.Done():
		return ctx.Err()
	}
	if fails != nil {
		if err := fails(); err != nil {
			return err
		}
	}
	if k.other {
		at++
	}
	return errors.Join(os.WriteFile(path+".tmp", fmt.Append(nil, at), 0o600), os.Rename(path+".tmp", path))
}

// does changes what the next audits meet.
func (k *keeper) does(change func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	change()
}

// seen is when each audit began, and of what.
func (k *keeper) seen() ([]time.Duration, []uint64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.began), slices.Clone(k.at)
}

// A restore that isn't what was recorded, or that ends too late, is no audit. Its room is given back.
func TestOneAudit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k, away, ctx := &keeper{start: time.Now()}, errors.New("away"), t.Context()
		grant, err := (&r2transport.Adapter{Name: "x", Generation: 1, Short: func(*r2transport.Account, r2transport.Room) bool { return true }}).Open(r2transport.Grant{ID: "g", Generation: 1, Adapter: "x", Class: r2transport.Ordinary, Prefixes: []string{"db/1/"}, Room: r2transport.Room{Requests: 100}, Until: time.Now().Add(auditWait)})
		if err != nil {
			t.Fatal(err)
		}
		at := func() (uint64, string, error) { return 5, digest("5"), nil }
		sixty := func() int { return 60 }
		if got := (&Planner{at: 7, files: 7, lists: 2, Position: func() uint64 { return 9 }}).Audit(); got != 2*(7+2+2*2) {
			t.Errorf("room for %d requests", got)
		}
		a := &Auditor{Replica: k, Meter: &r2transport.Meter{}, Dir: t.TempDir(), Published: at, Reads: sixty} // so each needs what the one before gave back
		if err := a.Begin(nil); err != nil {
			t.Fatal(err)
		}
		a.Meter.Use(CompactionClient, grant)
		for _, c := range []struct {
			what string
			set  func()
			err  error
		}{
			{"it matches", func() {}, nil},
			{"another image", func() { k.other = true }, replica.ErrMismatch},
			{"no storage", func() { k.fails = func() error { return away } }, away},
			{"none published", func() { a.Published = func() (uint64, string, error) { return 0, "", away } }, away},
			{"no room", func() { a.Reads = func() int { return 101 } }, context.DeadlineExceeded},
			{"no grant can have the room", func() { a.Reads = func() int { return 1 << 20 } }, r2transport.ErrTooLarge},
			{"it hangs", func() { k.takes = time.Hour }, context.DeadlineExceeded},
		} {
			k.takes, k.other, k.fails, a.Published, a.result, a.Reads = time.Second, false, nil, at, nil, sixty
			c.set()
			start, more := time.Now(), make(chan error, 1)
			go func() { // somebody else waits for the room meanwhile
				time.Sleep(time.Millisecond)
				ctx, stop := context.WithTimeout(ctx, auditWait)
				defer stop()
				part, err := a.Meter.Reserve(ctx, CompactionClient, r2transport.Room{Requests: 60})
				if err == nil {
					part.Release()
				}
				more <- err
			}()
			ctx, stop := context.WithTimeout(ctx, map[bool]time.Duration{true: time.Second, false: time.Hour}[c.what == "no room"])
			err := a.Audit(ctx)
			if stop(); !errors.Is(err, c.err) || time.Since(start) > auditWait || c.err == r2transport.ErrTooLarge && time.Since(start) > 0 {
				t.Errorf("%s: %v after %s", c.what, err, time.Since(start))
			}
			if err := <-more; err != nil && c.what != "it hangs" { // the grant is over by then
				t.Errorf("%s: its room isn't given back: %v", c.what, err)
			}
			if left, _ := filepath.Glob(filepath.Join(a.Dir, "audit*")); len(left) != 0 {
				t.Errorf("%s: %v stays", c.what, left)
			}
			if _, err := a.Meter.Charge(AuditClient, r2transport.Request{Method: "GET"}); !errors.Is(err, r2transport.ErrNoGrant) {
				t.Errorf("%s: the audit's account stays open: %v", c.what, err)
			}
			if got := a.Result(); (got != nil) != (c.err == nil) || got != nil && (got.Position != 5 || got.Image != digest("5") || !got.At.Equal(start.Add(time.Second)) || !got.Held.IsZero()) {
				t.Errorf("%s: %+v", c.what, got)
			}
		}
	})
}

// audited runs test with an auditor before a funded lane, from its start on.
func audited(t *testing.T, test func(t *testing.T, ctx context.Context, p *funds, a *Auditor, k *keeper)) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		k := &keeper{start: time.Now()}
		a := &Auditor{Tickets: p.Grants, Replica: k, Meter: p.Meter, Dir: p.dir, Reads: func() int { return 100 },
			Published: func() (uint64, string, error) {
				at := p.lane.published()
				return uint64(at), digest(fmt.Sprint(at)), nil
			}}
		a.Stored = func() (*store.Audit, error) { return p.last(t), nil }
		p.Meter.Use(CompactionClient, p.live.Load().Account)
		p.Clients = append(p.Clients, CompactionClient)
		l, err := New(ctx, p.db, p.port, p.snap, p.lane.types, 7, p.dir, a)
		if err != nil {
			t.Fatal(err)
		}
		l.Audited, p.lane, p.Allow = a.Result, l, a.Allow
		if err := a.Begin(&store.Audit{Position: 1, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(ctx)
		done := make(chan bool)
		go p.Grants.Run(ctx, p.lane)
		go func() { a.Run(ctx); close(done) }()
		defer func() { stop(); <-done }()
		test(t, ctx, p, a, k)
	})
}

// last is the last audit that readers see.
func (p *funds) last(t *testing.T) (a *store.Audit) {
	t.Helper()
	if err := p.snap.Read(func(v *store.View) (err error) { a, err = v.LastAudit(bg); return err }); err != nil {
		t.Fatal(err)
	}
	return a
}

// stored is what has changed if anything was published.
func (p *funds) stored(t *testing.T) (all string) {
	t.Helper()
	if err := p.snap.Read(func(v *store.View) error {
		stored, open, err := v.Storage(bg)
		all = fmt.Sprintf("sequence %d, %d bytes, %d open", v.Sequence(), stored, open)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return all
}

// The clock while idle, while saving slowly and while saving fast.
func TestAuditsAreDue(t *testing.T) {
	audited(t, func(t *testing.T, _ context.Context, p *funds, a *Auditor, k *keeper) {
		k.does(func() { k.takes = time.Minute })
		time.Sleep(2*time.Hour + 10*time.Minute) // audits at 60 and 121 minutes, each at the position of its own renewal
		p.change(t, 1)
		time.Sleep(3 * time.Minute)
		p.change(t, 2)              // 133
		time.Sleep(3 * time.Minute) // the audit of 3 began at 135
		p.change(t, 3)              // 136
		time.Sleep(10 * time.Minute)
		began, at := k.seen()
		if want := []time.Duration{60, 121, 135, 141}; !slices.EqualFunc(began, want, func(a, b time.Duration) bool { return a == b*time.Minute }) || !slices.Equal(at, []uint64{2, 3, 6, 7}) {
			t.Fatalf("%v of %v", began, at)
		}
		before, groups := len(at), len(p.port.groups)
		n := 4
		for ; len(began) == before; n++ { // renewals are publications too
			if got := len(p.port.groups) - groups; got >= 20 {
				t.Fatalf("no audit after %d publications", got)
			}
			p.change(t, n)
			time.Sleep(time.Second)
			began, _ = k.seen()
		}
		if got := len(p.port.groups) - groups; got != 20 || time.Since(k.start.Add(began[before])) > 2*time.Second {
			t.Fatalf("an audit after %d publications: %v", got, began)
		}
		time.Sleep(2 * time.Minute)
		if err := a.Hold(); err != nil || a.uncovered() > 1 {
			t.Errorf("%v, open %d", err, a.uncovered())
		}
		// An audit that ends while a group is published waits for the next group, and covers nothing later than itself.
		p.change(t, n)
		now := time.Now()
		covered, _, _ := a.Published()
		p.port.set(func(Group) error { time.Sleep(time.Second); now = time.Now(); a.passes(covered); return nil })
		p.change(t, n+1)
		later := func() int { now, _, _ := a.Published(); return int(now - covered) } // renewals are among them
		if r := a.Result(); r == nil || !r.At.Equal(now) || a.uncovered() != later() {
			t.Errorf("%+v, open %d", r, a.uncovered())
		}
		p.port.set(nil)
		// Who takes the result and then doesn't commit it hasn't stored it.
		a.passes(covered)
		time.Sleep(time.Second)
		if a.passes(covered); !a.Result().At.Equal(time.Now()) {
			t.Error("an older result stays")
		}
		p.lane.Audited = func() *store.Audit { a.Result(); return nil }
		if p.change(t, n+2); a.Result() == nil {
			t.Error("a result that nobody stored is gone")
		}
		p.lane.Audited = a.Result
		if p.change(t, n+3); a.Result() != nil || a.uncovered() != later() {
			t.Errorf("%+v, open %d", a.Result(), a.uncovered())
		}
	})
}

// An audit that fails is tried again after 30 seconds, and then less and less often. The next one that fails starts anew.
func TestAFailedAuditIsTriedAgain(t *testing.T) {
	audited(t, func(t *testing.T, _ context.Context, p *funds, a *Auditor, k *keeper) {
		half := []time.Duration{120, 121, 123, 127, 135, 145, 155, 275, 276} // half minutes; the seventh passes
		k.does(func() {
			k.fails = func() error {
				if n, _ := k.seen(); len(n) == 7 {
					return nil
				}
				return errors.New("away")
			}
		})
		time.Sleep(138*time.Minute + time.Second)
		began, _ := k.seen()
		if !slices.EqualFunc(began, half, func(a, b time.Duration) bool { return a == b*time.Minute/2 }) || a.Result() != nil {
			t.Errorf("%v, %+v", began, a.Result())
		}
		// The pause holds as well while more is open than is allowed.
		k.does(func() { k.takes = time.Second })
		n, tried := 1, len(began)
		for ; a.uncovered() < 2*auditCount; n++ {
			p.change(t, n)
		}
		time.Sleep(6 * time.Minute)
		began, _ = k.seen()
		for i := tried; i < len(began); i++ {
			if pause := began[i] - began[i-1]; pause < time.Minute {
				t.Errorf("%d open, and tried again after %s", a.uncovered(), pause)
			}
		}
		if len(began) < tried+2 {
			t.Errorf("tried %d times more", len(began)-tried)
		}
	})
}

// The storage limit holds for a lane whose tickets come through the auditor.
func TestAnAuditorPassesTheLimitOn(t *testing.T) {
	audited(t, func(t *testing.T, ctx context.Context, p *funds, a *Auditor, _ *keeper) {
		p.change(t, 1)
		p.port.set(nil)
		p.saves(t, issue(2, 32<<30))
		p.change(t, 2, ErrStorageFull)
		if want(t, p.submit(t, ctx, command(3, "test.cancel", "a"), change(3, 2)), Released, 4, 2); a.uncovered() == 0 {
			t.Error("the auditor heard of nothing")
		}
		if err := p.snap.Read(func(v *store.View) error { return (&Auditor{Tickets: &purse{}}).Admit(ctx, v) }); err != nil {
			t.Error(err) // these know no limit
		}
	})
}

// V10b: 20 minutes without storage, on a grant that is over by then. Renewal, audit and saving go on without help.
func TestALateAuditHoldsSaving(t *testing.T) {
	for _, idle := range []bool{false, true} {
		audited(t, func(t *testing.T, ctx context.Context, p *funds, a *Auditor, k *keeper) {
			away := errors.New("away")
			k.does(func() { k.fails = func() error { return away } })
			from, n, limit := time.Now(), 1, 75*time.Minute
			if !idle {
				p.change(t, 1)
				time.Sleep(time.Minute)
				p.change(t, 2)
				n, limit = 3, 15*time.Minute
			}
			time.Sleep(time.Until(from.Add(limit - time.Second)))
			if err := a.Hold(); err != nil {
				t.Fatal("too early:", err)
			}
			time.Sleep(time.Second)
			if err := a.Hold(); !errors.Is(err, ErrOverdue) || !errors.Is(err, away) {
				t.Fatal("not held:", err)
			}
			before, groups := p.stored(t), len(p.port.all())
			p.ask(p.live.Load()) // somebody else's need brings no renewal now
			answered := make(chan Answer)
			go func() {
				ans, err := p.lane.Submit(ctx, command(n, "project.change", "a"), change(n, int64(n)))
				if err != nil {
					t.Error(err)
				}
				answered <- ans
			}()
			time.Sleep(20 * time.Second)
			if got := p.stored(t); got != before || len(p.port.all()) != groups {
				t.Fatalf("saved during the hold: %s, not %s", got, before)
			}
			time.Sleep(12 * time.Minute) // the grant ends, and an audit needs the next one
			began, _ := k.seen()
			for i, at := range began[1:] {
				if at-began[i] > 5*time.Minute+time.Second {
					t.Errorf("audits at %v", began)
				}
			}
			k.does(func() { k.fails = nil })
			if ans := <-answered; ans.Disposition != Released {
				t.Fatalf("%+v", ans)
			}
			if err := a.Hold(); err != nil {
				t.Error(err)
			}
			if s := p.last(t); s == nil || !s.Held.Equal(from.Add(limit)) || s.At.Before(s.Held) || s.Image != digest(fmt.Sprint(s.Position)) {
				t.Errorf("%+v", s)
			}
			for _, g := range p.port.all()[groups:] {
				if len(g.Commands) != 1 {
					t.Error("a renewal shares its publication")
				}
			}
			time.Sleep(6 * time.Minute)
			p.change(t, n+1)
			if s := p.last(t); s == nil || !s.Held.IsZero() {
				t.Errorf("the hold again: %+v", s)
			}
		})
	}
}

// A command that asks to join an open group during a hold waits. The group is published without it, on the ticket that it has.
func TestNoGroupGrowsDuringAHold(t *testing.T) {
	audited(t, func(t *testing.T, ctx context.Context, p *funds, a *Auditor, k *keeper) {
		k.does(func() { k.fails = func() error { return errors.New("away") } })
		time.Sleep(lateIdle - 2*time.Second)
		answers := make([]chan Answer, 2)
		for n := range answers {
			answers[n] = make(chan Answer, 1)
			go func() {
				ans, err := p.lane.Submit(ctx, command(n+1, "test.shared", "a"), func(*store.View) (store.Write, error) {
					time.Sleep(time.Second + time.Duration(n)*2*time.Second) // so the hold begins while the group is open for the second
					return project(n+1, int64(n+1)), nil
				})
				if err != nil {
					t.Error(err)
				}
				answers[n] <- ans
			}()
			time.Sleep(time.Millisecond)
		}
		groups := len(p.port.all())
		if ans := <-answers[0]; ans.Disposition != Released || a.Hold() == nil {
			t.Fatalf("the group wasn't open when the hold began: %+v, %v", ans, a.Hold())
		}
		time.Sleep(10 * time.Second)
		if got := p.port.all()[groups:]; len(got) != 1 || len(got[0].Commands) != 1 {
			t.Fatalf("published: %+v", got)
		}
		k.does(func() { k.fails = nil })
		if ans := <-answers[1]; ans.Disposition != Released || a.Hold() != nil {
			t.Errorf("%+v, %v", ans, a.Hold())
		}
	})
}

// unheard is a database whose first answer about a command can't be read, so that its caller doesn't hear of its publication.
type unheard struct {
	Local
	heard *bool
}

func (u unheard) Result(ctx context.Context, command string) (store.Stored, bool, error) {
	if !*u.heard {
		*u.heard = true
		return store.Stored{}, true, nil
	}
	return u.Local.Result(ctx, command)
}

// A renewal is saved, and a hold begins before that is known. There is one grant in all.
func TestAHoldKeepsTheRenewalsNames(t *testing.T) {
	audited(t, func(t *testing.T, _ context.Context, p *funds, a *Auditor, k *keeper) {
		k.does(func() { k.fails = func() error { return errors.New("away") } })
		time.Sleep(lateIdle - time.Second)
		live, groups := p.live.Load(), len(p.port.all())
		p.lane.db = unheard{p.lane.db, new(bool)}
		p.ask(live)
		time.Sleep(time.Minute) // it would be tried again after 30 seconds
		if a.Hold() == nil || len(p.held()) != 1 || len(p.port.all()) != groups+1 || p.live.Load() != live {
			t.Fatalf("%v, holds %v, %d groups", a.Hold(), p.held(), len(p.port.all())-groups)
		}
		k.does(func() { k.fails = nil })
		for a.Hold() != nil {
			time.Sleep(time.Minute)
		}
		if p.renews(t); len(p.port.all()) != groups+1 {
			t.Errorf("%d grants", len(p.port.all())-groups)
		}
	})
}

func (a *Auditor) passes(at uint64) { a.passed(at, digest("x")) }

func (a *Auditor) uncovered() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.open)
}

// A member of a group takes the result, and then does not stay. The group is published without it, and the next one has it.
func TestAMemberThatLeavesStoresNoAudit(t *testing.T) {
	r := shared(t)
	r.submit(t, bg, command(1, "project.change", "a"), after(1))
	older := &store.Audit{Position: 1, Image: digest("1"), At: time.Now().Add(-6 * time.Minute)}
	r.lane.Audited = func() *store.Audit { return older }
	r.submit(t, bg, command(2, "project.change", "a"), after(2))
	stored := func() (last *store.Audit, err error) {
		return last, r.snap.Read(func(v *store.View) (err error) { last, err = v.LastAudit(bg); return err })
	}
	published := func() (uint64, string, error) { return uint64(r.lane.published()), "", nil }
	a := &Auditor{Tickets: r.lane.tickets, Published: published, Stored: stored}
	if err := a.Begin(older); err != nil {
		t.Fatal(err)
	}
	r.lane.tickets, r.lane.Audited = a, a.Result
	cs, tries := []*ready{{command: command(3, "project.change", "a"), decide: after(3)}, {command: command(4, "project.change", "a")}}, 0
	cs[1].decide = func(v *store.View) (store.Write, error) {
		if tries++; tries == 1 {
			a.passes(2)
			return project(4, 1), nil // it can't be saved
		}
		last, err := stored()
		again := &Auditor{Published: published} // PriFly starts again here
		if err := errors.Join(err, again.Begin(last)); err != nil || r.lane.published() != 3 || a.Result() == nil || !last.At.Equal(older.At) || time.Until(again.due()) > 0 {
			t.Errorf("after the first group: %v, at %d, result %v, stored %+v, due %s", err, r.lane.published(), a.Result(), last, again.due())
		}
		return after(4)(v)
	}
	r.arrive(t, cs...)
	if last, err := stored(); err != nil || last.Position != 2 || a.Result() != nil || tries != 2 || cs[1].err != nil {
		t.Errorf("%+v, %v, still %v, after %d tries, %v", last, err, a.Result(), tries, cs[1].err)
	}
	r.back(t, 4) // the member asked with its group's own
	// A group is one publication, and a ticket that comes back unused is none.
	open := a.uncovered()
	r.arrive(t, &ready{command: command(5, "project.change", "a"), decide: after(5)}, &ready{command: command(6, "project.change", "a"), decide: after(6)})
	a.Give(nil)
	if n := a.uncovered() - open; n != 1 || r.lane.published() != 6 {
		t.Errorf("%d publications at %d", n, r.lane.published())
	}
}

// What was stored before a restart says whether an audit is late after it.
func TestARestartKeepsTheClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		for what, c := range map[string]struct {
			last  *store.Audit
			due   time.Duration
			until time.Duration // no hold
		}{
			"all covered":            {&store.Audit{Position: 5, At: now.Add(-30 * time.Minute)}, 30 * time.Minute, 45 * time.Minute},
			"a later one uncovered":  {&store.Audit{Position: 4, At: now.Add(-10 * time.Minute)}, -5 * time.Minute, 5 * time.Minute},
			"late already":           {&store.Audit{Position: 4, At: now.Add(-16 * time.Minute)}, -11 * time.Minute, -time.Minute},
			"never audited":          {nil, 5 * time.Minute, 15 * time.Minute},
			"a clock that went back": {&store.Audit{Position: 5, At: now.Add(time.Hour)}, time.Hour, 75 * time.Minute},
		} {
			a := &Auditor{Dir: t.TempDir(), Published: func() (uint64, string, error) { return 5, "", nil }}
			if err := a.Begin(c.last); err != nil {
				t.Fatal(err)
			}
			if due, late := a.due().Sub(now), a.late().Sub(now); due != c.due || late != c.until || (a.Hold() != nil) != (late <= 0) {
				t.Errorf("%s: due in %s, held in %s, %v", what, due, late, a.Hold())
			}
			if c.until <= 0 {
				_, news, _ := a.Take(bg, nil, store.Size{}, nil)
				a.passes(5)
				select {
				case <-news:
				default:
					t.Errorf("%s: an audit passed, and who waits for it isn't told", what)
				}
			}
		}
		away := errors.New("away")
		a := &Auditor{Dir: t.TempDir(), Published: func() (uint64, string, error) { return 0, "", away }}
		if err := a.Begin(nil); !errors.Is(err, away) {
			t.Error(err)
		}
	})
}

// D4-A1, with the real program: a short failure of the storage fails no audit, and a long one passes nothing.
func TestAuditsWithLitestream(t *testing.T) {
	r, l := withLitestream(t, "")
	if _, _, err := r.group(t, 1); err != nil {
		t.Fatal(err)
	}
	r.Meter.Use(CompactionClient, r.grant)
	image := r.Image.SHA256
	for what, c := range map[string]struct {
		status, times int
		passes        bool
	}{"sound": {0, 0, true}, "one 503": {503, 1, true}, "three 503": {503, 3, true}, "only 503": {503, 1_000_000, false}, "only 403": {403, 1_000_000, false}, "another image": {}} {
		times, recorded := c.times, image
		if what == "another image" {
			recorded = digest("other")
		}
		r.s3.Lock()
		r.s3.Answer = func(*http.Request) int {
			if times--; times < 0 {
				return 0
			}
			return c.status
		}
		r.s3.Unlock()
		a := &Auditor{Replica: l, Meter: r.Meter, Dir: t.TempDir(), Reads: func() int { return 200 }, Published: func() (uint64, string, error) { return r.Image.At, recorded, nil }}
		if err := a.Begin(nil); err != nil {
			t.Fatal(err)
		}
		if err := a.Audit(t.Context()); (err == nil) != c.passes || (a.Result() != nil) != c.passes {
			t.Errorf("%s: %v, %v", what, err, a.Result())
		}
		if left, _ := os.ReadDir(a.Dir); len(left) != 0 {
			t.Error(left)
		}
	}
}
