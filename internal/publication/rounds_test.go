package publication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// away is a storage that answers each round's requests, and notes when a round began.
type away struct {
	*line
	began  time.Time
	at     []time.Duration
	charge []int // how many requests of each round were sent
}

// kept runs test with a lane that Keep watches. each does what one round of the port does.
func kept(t *testing.T, each func(a *away, send func(key string, size, status int) error, round int) error, test func(t *testing.T, a *away)) {
	synctest.Test(t, func(t *testing.T) {
		a := &away{line: shared(t), began: time.Now()}
		a.port.answer = func(Group) error {
			round := len(a.at)
			a.at, a.charge = append(a.at, time.Since(a.began)), append(a.charge, 0)
			ticket := a.port.paid[len(a.port.paid)-1]
			from := []*r2transport.Account{ticket.First, ticket.Retry}[min(round, 1)]
			return each(a, func(key string, size, status int) error {
				ended, err := from.Charge(r2transport.Request{Method: "PUT", Key: "a/" + key, Body: make([]byte, size*mib)})
				if err != nil {
					return errors.New(err.Error()) // Litestream passes on no more than a message
				}
				a.charge[round]++
				ended(r2transport.Record{Status: status})
				if status != 200 {
					return fmt.Errorf("the storage answers %d", status)
				}
				return nil
			}, round)
		}
		ctx, stop := context.WithCancel(bg)
		done := make(chan bool, 1)
		go func() { a.lane.Keep(ctx); done <- true }()
		defer func() {
			ends := time.Now()
			if stop(); !<-done || time.Since(ends) != 0 {
				t.Error("Keep goes on after its context")
			}
			synctest.Wait()
			a.snap.Read((*store.View).Discard)
		}()
		test(t, a)
	})
}

// asks submits command n from a caller that waits so long.
func (a *away) asks(t *testing.T, n int, wait time.Duration) Answer {
	t.Helper()
	ctx, stop := context.WithTimeout(bg, wait)
	defer stop()
	return a.submit(t, ctx, command(n, "project.change", "a"), change(n, int64(n)))
}

func TestTheLaneResumesByItself(t *testing.T) {
	for _, outage := range []time.Duration{time.Minute, 10 * time.Minute, time.Hour} {
		kept(t, func(a *away, send func(string, int, int) error, _ int) error {
			if !a.lane.Next().IsZero() || len(a.at) > 1 && !a.port.ends {
				t.Error("a next round is shown while one runs, or this one goes on after the end of Keep")
			}
			if time.Since(a.began) < outage {
				return send("x", 0, 503)
			}
			return send("x", 0, 200)
		}, func(t *testing.T, a *away) {
			want(t, a.asks(t, 1, 2*time.Hour), Released, 1, 2)
			at, pause := time.Duration(0), 30*time.Second
			for i, got := range a.at {
				if got.Round(time.Second) != at {
					t.Fatalf("round %d after %v, not %v", i, got, at)
				}
				at, pause = at+pause, min(2*pause, 5*time.Minute)
			}
			if last := a.at[len(a.at)-1]; last < outage || last > outage+5*time.Minute || a.shows(t) != "sequence 1, project 1, 1 events" {
				t.Errorf("released %v after the start of an outage of %v", last, outage)
			}
			a.back(t, 1)
			// The next group begins with the short pause again.
			a.began, a.at, a.charge, a.port.paid = time.Now(), nil, nil, nil
			want(t, a.submit(t, bg, command(2, "project.change", "a"), change(2, 2)), Released, 2, 2)
			if a.at[1].Round(time.Second) != 30*time.Second {
				t.Errorf("the next group's rounds are at %v", a.at)
			}
		})
	}
}

func TestTheRoundsEnd(t *testing.T) {
	odd := errors.New("only a comparison helps")
	for what, c := range map[string]struct {
		each   func(send func(string, int, int) error, round int) error
		rounds int
		sends  int // in the last one
		says   error
	}{
		"an outage that is too long": {func(send func(string, int, int) error, _ int) error { return send("x", 0, 503) }, 25, 1, r2transport.ErrNoRoom},
		"a round that sends too much": {func(send func(string, int, int) error, _ int) (err error) {
			for n := range 20 {
				err = errors.Join(err, send(fmt.Sprint(n), 0, 503))
			}
			return err
		}, 25, 8, r2transport.ErrNoRoom},
		"a file that is sent again in a round": {func(send func(string, int, int) error, _ int) error {
			return errors.Join(send("x", 0, 503), send("x", 0, 503))
		}, 25, 1, r2transport.ErrNoRoom},
		"a file of 64 MiB": {func(send func(string, int, int) error, _ int) error { return send("x", 64, 503) }, 2, 1, r2transport.ErrNoRoom},
		"a file of 65 MiB": {func(send func(string, int, int) error, _ int) error { return send("x", 65, 503) }, 1, 0, r2transport.ErrNoRoom},
		"it beside another file": {func(send func(string, int, int) error, _ int) error {
			return errors.Join(send("y", 0, 503), send("x", 65, 503))
		}, 1, 1, r2transport.ErrNoRoom},
		"refused": {func(send func(string, int, int) error, _ int) error {
			return errors.Join(send("x", 0, 403), send("list", 0, 200))
		}, 1, 2, ErrStops},
		"refused later": {func(send func(string, int, int) error, round int) error { return send("x", 0, 503-100*min(round, 1)) }, 2, 1, ErrStops},
		"missing or changed, after a large file": {func(send func(string, int, int) error, round int) error {
			if round < 2 { // Litestream stores one between two rounds, and the other is stored in a round
				send(fmt.Sprint(round), 40, 200)
			}
			return send("x", 0, []int{404, 412}[round%2])
		}, 25, 1, r2transport.ErrNoRoom},
		"no room for a restore": {func(send func(string, int, int) error, _ int) error { return ErrNoRestore }, 1, 0, ErrNoRestore},
		"what no round helps":   {func(send func(string, int, int) error, _ int) error { return odd }, 1, 0, odd},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			kept(t, func(_ *away, send func(string, int, int) error, round int) error { return c.each(send, round) }, func(t *testing.T, a *away) {
				var stops []error
				a.lane.Helpless, a.lane.OnStop = []error{ErrStopped, odd}, func(err error) {
					if _, why, _ := a.lane.Pending(); why != err { // it may ask the lane, which knows the reason by then
						t.Errorf("told of %v, and the lane says %v", err, why)
					}
					stops = append(stops, err)
				}
				want(t, a.asks(t, 1, time.Second), Unresolved, 0, 0)
				if next := a.lane.Next(); next.IsZero() != (c.rounds == 1) || c.rounds > 1 && time.Until(next).Round(time.Second) != 29*time.Second {
					t.Errorf("the next round is at %v", next)
				}
				time.Sleep(3 * time.Hour)
				g, failed, holds := a.lane.Pending()
				if len(a.at) != c.rounds || !holds || len(g.Commands) != 1 || !errors.Is(failed, ErrStops) || !errors.Is(failed, c.says) || !a.lane.Next().IsZero() || a.shows(t) != "sequence 0, project 0, 0 events" {
					t.Fatalf("%d rounds, then %v; %+v", len(a.at), failed, g)
				}
				last, back := a.charge[len(a.charge)-1], a.out[a.port.paid[0]]
				if a.lane.Retry(bg); last != c.sends || len(a.at) != c.rounds || back != 0 || len(stops) != 1 || !errors.Is(stops[0], c.says) {
					t.Errorf("the last round sent %d, one more made it %d rounds, the ticket was given back %d times, told of %v", last, len(a.at), back, stops)
				}
				// Once the owner has repaired it, a restart goes on by itself, with room of its own.
				a.port.set(nil)
				l := a.rig.lane(t)
				if err := l.Retry(bg); err != nil || a.shows(t) != "sequence 1, project 1, 1 events" || a.lane.Next() != (time.Time{}) {
					t.Error(err, a.shows(t))
				}
			})
		})
	}
}

// What fails here and not at the storage uses up no round.
func TestALocalFailureUsesNoRound(t *testing.T) {
	kept(t, func(_ *away, send func(string, int, int) error, _ int) error { return send("x", 0, 200) }, func(t *testing.T, a *away) {
		a.lane.dir = filepath.Join(a.dir, "missing")
		want(t, a.asks(t, 1, 4*time.Hour), Unresolved, 0, 0)
		if _, failed, _ := a.lane.Pending(); len(a.at) != 1 || !errors.Is(failed, os.ErrNotExist) || errors.Is(failed, ErrStops) {
			t.Fatal(len(a.at), failed)
		}
		if err := os.Mkdir(a.lane.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Minute)
		want(t, a.asks(t, 1, time.Second), Released, 1, 2)
		a.lane.dir = filepath.Join(a.dir, "gone") // Keep waits for the next round when the test ends
		want(t, a.asks(t, 2, time.Second), Unresolved, 1, 0)
	})
}

// After a restart without room for the pending group, it is tried again by time.
func TestARestartWithoutRoomIsTriedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := start(t)
		r.commit(t, 1)
		l, free := r.lane(t), time.Now().Add(10*time.Minute)
		r.limit = func(store.Size) (<-chan struct{}, error) {
			return map[bool]chan struct{}{true: make(chan struct{})}[time.Now().Before(free)], nil
		}
		ctx, stop := context.WithCancel(bg)
		go l.Keep(ctx)
		if l.Retry(bg) == nil {
			t.Fatal("published without a ticket")
		}
		time.Sleep(12*time.Minute + 31*time.Second)
		if r.shows(t) != "sequence 1, project 1, 1 events" || len(r.port.groups) != 1 {
			t.Error(r.shows(t))
		}
		stop()
		synctest.Wait()
		r.snap.Read((*store.View).Discard)
	})
}

func TestThePlanStaysFresh(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		calls, tries, due, parts := 0, 0, atomic.Bool{}, []*r2transport.Account{}
		p.Measure = func(_ context.Context, part *r2transport.Account) error {
			if calls++; calls == 1 {
				return errors.New("away")
			}
			due.Store(false)
			p.change(t, 1) // the lane goes on meanwhile
			parts = append(parts, part)
			_, err := part.Reserve(planRoom, 0)
			_, more := part.Reserve(r2transport.Room{Requests: 1}, 0)
			return errors.Join(err, map[bool]error{true: errors.New("more room than for a plan")}[more == nil])
		}
		ctx, stop := context.WithCancel(ctx)
		done := make(chan bool)
		go func() { p.Replan(ctx, due.Load); close(done) }()
		time.Sleep(5 * time.Minute)
		if synctest.Wait(); calls != 0 {
			t.Fatal("planned before it was due")
		}
		live := p.live.Swap(nil) // before the first grant is open
		due.Store(true)
		time.Sleep(31 * time.Second)
		p.live.Store(live)
		time.Sleep(90 * time.Second)
		synctest.Wait()
		if _, err := parts[0].Reserve(r2transport.Room{}, 0); err == nil || calls != 2 || due.Load() || fmt.Sprint(p.held()) != "[no storage grant is open, again in 30s away, again in 1m0s]" {
			t.Errorf("%d plans, %v; the room of a plan was kept: %t", calls, p.held(), err == nil)
		}
		began, at := time.Now(), []time.Duration{} // from the end of Replan, which is at once
		stop()
		<-done
		open := func() error {
			at = append(at, time.Since(began))
			tries++
			return map[bool]error{true: errors.New("away")}[tries < 8]
		}
		if err := p.Start(bg, open); err != nil || fmt.Sprint(at) != "[0s 30s 1m30s 3m30s 7m30s 12m30s 17m30s 22m30s]" || !strings.HasSuffix(p.held()[8].Error(), "away, again in 5m0s") {
			t.Error(at, err, p.held())
		}
		tries, began = 0, time.Now()
		if err := p.Start(ctx, open); !errors.Is(err, context.Canceled) || tries != 1 || time.Since(began) != 0 {
			t.Error(tries, err)
		}
	})
}
