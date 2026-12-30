package publication

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// shared is a line whose types may share a group, except "alone", and "gated" after "project.change".
func shared(t *testing.T) *line {
	r := begin(t, start(t))
	r.lane.types = map[string]Type{"project.change": {Needs: []string{}}, "result.accept": {Needs: []string{}, ForgetsRejections: true},
		"alone": {}, "gated": {Needs: []string{"project.change"}}}
	return r
}

// ready is one command that waits, and what its caller hears.
type ready struct {
	command store.Command
	decide  Decide
	ctx     context.Context
	a       Answer
	err     error
}

func (r *line) queued() int {
	r.lane.mu.Lock()
	defer r.lane.mu.Unlock()
	return len(r.lane.queue)
}

// arrive has the commands arrive in this order while the lane is held, opens it, and waits for every answer.
func (r *line) arrive(t *testing.T, cs ...*ready) {
	t.Helper()
	done := r.waits(cs...)
	<-r.lane.turn
	r.lane.next()
	ends(t, done, len(cs))
}

// waits holds the lane, and has the commands arrive.
func (r *line) waits(cs ...*ready) (done chan bool) {
	r.lane.turn <- struct{}{}
	done = make(chan bool)
	for i, c := range cs {
		c.ctx = cmp.Or(c.ctx, bg)
		go func() { c.a, c.err = r.lane.Submit(c.ctx, c.command, c.decide); done <- true }()
		for r.queued() != i+1 {
			time.Sleep(time.Millisecond)
		}
	}
	return done
}

func ends(t *testing.T, done chan bool, n int) {
	t.Helper()
	for range n {
		select {
		case <-done:
		case <-time.After(5 * time.Minute): // a busy machine takes more than 20 s
			t.Fatal("a command has no answer")
		}
	}
}

// after changes the project to the revision after the one that it sees.
func after(n int) Decide {
	return func(v *store.View) (store.Write, error) {
		b, _, err := v.Record(bg, tid("prj", 1))
		var rec struct{ Revision int64 }
		_ = json.Unmarshal(b, &rec)
		return project(n, rec.Revision+1), err
	}
}

func together(n int, kind string) (cs []*ready) {
	for i := range n {
		cs = append(cs, &ready{command: command(1+i, kind, "a"), decide: after(1 + i)})
	}
	return cs
}

// sizes are the port's groups, each by how many commands it has. Their commands must follow each other.
func (r *line) sizes(t *testing.T) (out []int) {
	t.Helper()
	last := int64(0)
	for _, g := range r.port.groups {
		if g.Last == last { // it is sent again
			continue
		}
		if g.First != last+1 || g.Last != last+int64(len(g.Commands)) {
			t.Fatalf("%+v after sequence %d", g, last)
		}
		last, out = g.Last, append(out, len(g.Commands))
	}
	return out
}

// twice has each group published only by a second try. Until then nobody sees it.
func (r *line) twice(t *testing.T) {
	tries := 0
	r.port.set(func(g Group) error {
		if tries++; tries%2 == 0 {
			return nil
		}
		go func() {
			for _, failed, _ := r.lane.Pending(); failed == nil; _, failed, _ = r.lane.Pending() {
				time.Sleep(time.Millisecond)
			}
			r.sees(t, fmt.Sprintf("sequence %d, project %d, %d events", g.First-1, g.First-1, g.First-1))
			r.lane.Retry(bg)
		}()
		return errors.New("no reply")
	})
}

func TestReadyCommandsArePublishedTogether(t *testing.T) {
	r := shared(t)
	r.twice(t)
	cs := together(20, "project.change")
	cs[1].decide = func(v *store.View) (store.Write, error) { // a retry doesn't publish a group that still grows
		if r.lane.Retry(bg); len(r.port.groups) != 0 {
			t.Error("published while it still grows")
		}
		return after(2)(v)
	}
	r.arrive(t, cs...)
	for i, c := range cs {
		if want(t, c.a, Released, max(min(c.a.Sequence, 20), int64(16+i/16*4)), 2); c.err != nil || c.a.Changed[0].Revision != int64(i+1) {
			t.Fatalf("command %d: %+v, %v", i+1, c.a, c.err)
		}
	}
	if got := r.sizes(t); !slices.Equal(got, []int{16, 4}) {
		t.Fatal(got)
	}
	r.back(t, 2)
}

// A group is only as large as its ticket allows, and the order stays.
func TestAGroupShrinksToItsTicket(t *testing.T) {
	r := shared(t)
	asked, none := []store.Size{}, make(chan struct{})
	close(none)
	r.limit = func(writes store.Size) (<-chan struct{}, error) {
		asked = append(asked, writes)
		switch len(asked) {
		case 4: // for a fourth member
			return none, r2transport.ErrNoRoom
		case 7:
			return none, nil
		}
		return nil, nil
	}
	cs := together(7, "project.change")
	r.arrive(t, cs...)
	if got := r.sizes(t); !slices.Equal(got, []int{3, 2, 2}) {
		t.Fatal(got)
	}
	var all store.Size
	for i, got := range asked[:3] { // what each member adds and replaces
		w := project(i+1, int64(i+1))
		most, err := w.Most()
		if all = (store.Size{New: all.New + most.New, Old: all.Old + most.Old}); err != nil || got != all {
			t.Errorf("%d members ask for %+v, not %+v, %v", i+1, got, all, err)
		}
	}
	for i, c := range cs {
		if c.err != nil || c.a.Changed[0].Revision != int64(i+1) {
			t.Fatalf("command %d: %+v, %v", i+1, c.a, c.err)
		}
	}
	r.back(t, 3)
}

func TestWhoSharesAGroup(t *testing.T) {
	r := shared(t)
	cs := together(9, "project.change")
	for i, kind := range []string{"alone", "", "alone", "gated", "gated", "", "result.accept", "gated"} {
		cs[i+1].command.Type = cmp.Or(kind, "project.change")
	}
	r.arrive(t, cs...) // p A p A g g p r | g, for a gated one waits for what it needs
	if got := r.sizes(t); !slices.Equal(got, []int{1, 1, 1, 1, 4, 1}) {
		t.Fatal(got)
	}
}

// What a member can't do beside others, it does or is refused alone.
func TestAMemberThatDoesNotStayIsTriedAlone(t *testing.T) {
	odd, big := errors.New("odd"), func(w store.Write, _ error) (store.Write, error) {
		w.Records[0]["name"] = strings.Repeat("x", 1<<20)
		return w, nil
	}
	was := 0
	for what, c := range map[string]struct {
		kind   string
		decide Decide
		check  func(*ready) bool
		asks   int // how many tickets are taken
	}{
		"fails to decide": {"project.change", func(*store.View) (store.Write, error) { return store.Write{}, odd }, func(c *ready) bool { return errors.Is(c.err, odd) && c.a.Command == "" }, 2},
		"fails to save":   {"project.change", change(3, 9), func(c *ready) bool { return errors.Is(c.err, store.ErrRevision) }, 3},
		"fits no ticket":  {"project.change", func(v *store.View) (store.Write, error) { return big(after(3)(v)) }, func(c *ready) bool { return errors.Is(c.err, r2transport.ErrTooLarge) }, 2},
		"is declined":     {"result.accept", reject(3, "ABSENT_CAPACITY"), func(c *ready) bool { return c.err == nil && c.a.Disposition == Declined && c.a.Sequence == 2 }, 2},
		"is declined because of another": {"result.accept", func(v *store.View) (store.Write, error) {
			if was++; was == 1 {
				return reject(3, "ABSENT_CAPACITY")(v)
			}
			return after(3)(v)
		}, func(c *ready) bool { return c.err == nil && c.a.Disposition == Released }, 2},
	} {
		t.Run(what, func(t *testing.T) {
			r := shared(t)
			r.limit = func(writes store.Size) (wait <-chan struct{}, err error) {
				if writes.New > 2<<20 {
					err = r2transport.ErrTooLarge
				}
				return nil, err
			}
			cs, tries := together(5, "project.change"), 0
			cs[2].command.Type, cs[2].decide = c.kind, func(v *store.View) (store.Write, error) { tries++; return c.decide(v) }
			r.arrive(t, cs...)
			if got := r.sizes(t); got[0] != 2 || len(got) != 2 || tries != 2 || !c.check(cs[2]) {
				t.Fatalf("groups of %v, %d tries, %+v, %v", got, tries, cs[2].a, cs[2].err)
			}
			if r.back(t, c.asks); cs[4].a.Disposition != Released {
				t.Errorf("the last one: %+v, %v", cs[4].a, cs[4].err)
			}
		})
	}
}

// nth is a database whose nth write reports an error, after it took effect or instead of it.
type nth struct {
	*store.DB
	n    *int
	took bool
	err  error
}

func (d nth) Write(ctx context.Context, w store.Write) (store.Stored, error) {
	if *d.n--; *d.n != 0 {
		return d.DB.Write(ctx, w)
	} else if d.took {
		_, _ = d.DB.Write(ctx, w)
	}
	return store.Stored{}, d.err
}

// Whatever fails, and wherever: who is committed is released, all at once, and the others are tried again (V03a).
func TestAGroupThatStopsPartWay(t *testing.T) {
	for _, n := range []int{1, 2, 11, 16} {
		for _, at := range slices.Compact([]int{1, (n + 1) / 2, n}) {
			for how, fails := range map[string]nth{"fails": {err: os.ErrClosed}, "is unclear": {err: store.ErrUnclear}, "is unclear, and took effect": {err: store.ErrUnclear, took: true}} {
				t.Run(fmt.Sprintf("commit %d of %d %s", at, n, how), func(t *testing.T) {
					t.Parallel()
					r, left, first := shared(t), at, at-1
					if fails.DB, fails.n = r.db, &left; fails.took {
						first = at
					}
					r.lane.db = fails
					r.twice(t)
					cs := together(n, "project.change")
					r.arrive(t, cs...)
					if got := r.sizes(t); n > 1 && got[0] != cmp.Or(first, n-1) {
						t.Fatal(got)
					}
					if first == 0 { // nobody was before it, so its caller hears of it
						if c := cs[0]; !errors.Is(c.err, os.ErrClosed) && (c.err != nil || c.a.Disposition != Unresolved) {
							t.Error(c.a, c.err)
						}
						cs = cs[1:]
					}
					for i, c := range cs {
						if c.err != nil || c.a.Disposition != Released || i < first && c.a.Sequence < int64(first) { // later, if the next group is published by then
							t.Errorf("command %d: %+v, %v", i+1, c.a, c.err)
						}
					}
				})
			}
		}
	}
}

func TestACallerLeavesTheQueue(t *testing.T) {
	r := shared(t)
	for i, late := range []bool{false, true} { // late: its turn comes just then, and it must pass it on
		ctx, stop := context.WithCancel(bg)
		leaves := &ready{command: command(8, "project.change", "a"), ctx: ctx, decide: func(*store.View) (store.Write, error) { return store.Write{}, ctx.Err() }}
		other := &ready{command: command(20+i, "project.change", "a"), decide: after(20 + i)}
		done := r.waits([][]*ready{{other, leaves}, {leaves, other}}[i]...)
		e := r.lane.queue[0]
		r.lane.queue = r.lane.queue[i:]
		if stop(); late {
			time.Sleep(10 * time.Millisecond)
			e.turn <- struct{}{}
		} else {
			ends(t, done, 1)
			<-r.lane.turn
			r.lane.next()
		}
		ends(t, done, 1+i)
		want(t, leaves.a, Unresolved, max(min(leaves.a.Sequence, int64(i+1)), int64(i)), 0)
		want(t, other.a, Released, int64(i+1), 2)
	}
	cs := together(3, "project.change")
	ctx, stop := context.WithCancel(bg)
	cs[1].ctx, cs[1].decide = ctx, func(*store.View) (store.Write, error) { stop(); return store.Write{}, ctx.Err() }
	again := *cs[0] // the same command twice in one group
	r.arrive(t, cs[0], &again, cs[1], cs[2])
	want(t, cs[1].a, Unresolved, max(min(cs[1].a.Sequence, 4), 2), 0) // a slow caller may see later groups
	want(t, cs[2].a, Released, 4, 2)
	want(t, again.a, Released, max(min(again.a.Sequence, 4), 3), 2)
}

// Who waits for room lets others pass, and then has its place by arrival again.
func TestAPlaceInTheQueueIsKept(t *testing.T) {
	r, room, cs := shared(t), make(chan struct{}), together(3, "project.change")
	r.limit = func(store.Size) (<-chan struct{}, error) { r.limit = nil; return room, nil } // for the first
	cs[1].decide = func(v *store.View) (store.Write, error) {
		for close(room); r.queued() != 2; time.Sleep(time.Millisecond) {
		}
		return after(2)(v)
	}
	r.arrive(t, cs...)
	if cs[0].a.Changed[0].Revision != 2 {
		t.Error(cs[0].a)
	}
}

// The same commands leave the same database, in groups or one by one (V03b).
func TestGroupsChangeNothingElse(t *testing.T) {
	for seed := range uint64(3) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			var rows [2]string // and answers
			for grouped := range 2 {
				r, rnd, cs := shared(t), rand.New(rand.NewPCG(seed, 1)), together(24, "project.change")
				for i, c := range cs {
					c.command.Type = []string{"project.change", "project.change", "gated", "alone"}[rnd.IntN(4)]
					if rnd.IntN(4) == 0 { // a rejection that depends on what the ones before did
						c.decide = func(v *store.View) (store.Write, error) {
							if b, _, _ := v.Record(bg, tid("prj", 1)); len(b) == 0 || strings.Contains(string(b), `"revision":3`) {
								return after(i + 1)(v)
							}
							return reject(i+1, "STALE_REVISION")(v)
						}
					}
				}
				if grouped == 1 {
					r.arrive(t, cs...)
					if len(r.sizes(t)) == 24 {
						t.Error("no group has two members")
					}
				}
				for _, c := range cs {
					if grouped == 0 {
						c.a, c.err = r.lane.Submit(bg, c.command, c.decide)
					}
					rows[grouped] += fmt.Sprintln(c.a.Command, c.a.Disposition, c.a.Changed, c.a.Rejection != nil, c.err)
				}
				r.snap.Read(func(v *store.View) error {
					for i := range 24 {
						rows[grouped] += fmt.Sprintln(v.Result(bg, tid("cmd", i+1)))
					}
					rows[grouped] += fmt.Sprintln(v.Events(bg, 0, 100)) + fmt.Sprintln(v.Record(bg, tid("prj", 1)))
					return nil
				})
			}
			if rows[0] != rows[1] {
				t.Fatalf("\n%s\n%s", rows[0], rows[1])
			}
		})
	}
}

// A command that arrives while another one of the group is decided waits for its turn.
func TestOneMemberIsDecidedAtATime(t *testing.T) {
	r, cs, late, busy := shared(t), together(3, "project.change"), make(chan Answer), new(atomic.Bool)
	for i, c := range cs {
		c.decide = func(v *store.View) (store.Write, error) {
			if !busy.CompareAndSwap(false, true) {
				t.Error("two members are decided at once")
			}
			defer busy.Store(false)
			if i == 1 {
				go func() { late <- r.submit(t, bg, cs[2].command, cs[2].decide) }()
			}
			time.Sleep(100 * time.Millisecond)
			return after(i + 1)(v)
		}
	}
	r.arrive(t, cs[:2]...)
	want(t, <-late, Released, 3, 2)
}

// Sixteen commands with 12 MB each fit a ticket only in smaller groups, and each group fits its own. To be quick, they have
// 1/16 of that, and count for 16 times as much.
func TestLargeCommandsShareSmallerGroups(t *testing.T) {
	funded(t, func(t *testing.T, ctx context.Context, p *funds) {
		plan := &Planner{files: 1, Position: func() uint64 { return 0 }}
		p.Bound = func(v *store.View, writes ...store.Size) (r2transport.Room, error) {
			for i, w := range writes {
				writes[i] = store.Size{New: 16 * w.New, Old: 16 * w.Old}
			}
			return plan.Bound(v, writes...)
		}
		p.lane.types["project.change"] = Type{Needs: []string{}}
		p.sends = func(k *r2transport.Ticket) error {
			return p.snap.Read(func(v *store.View) error {
				wrote, err := p.db.Wrote(ctx, v.Sequence())
				room, err2 := p.Bound(v, wrote)
				part, err3 := k.First.Reserve(room, 0) // all that the first round needs
				if err := errors.Join(err, err2, err3); err != nil {
					t.Errorf("a group writes %+v, and its ticket isn't made for it: %v", wrote, err)
				} else {
					part.Release()
				}
				return nil
			})
		}
		go p.Run(ctx, p.lane)
		cs := together(16, "project.change")
		for _, c := range cs {
			small := c.decide
			c.decide = func(v *store.View) (store.Write, error) {
				w, err := small(v)
				w.Records[0]["name"] = strings.Repeat("x", 12_000_000/16)
				return w, err
			}
		}
		p.arrive(t, cs...)
		if n, c := len(p.port.groups)-1, cs[15]; n < 2 || n > 8 || c.err != nil || c.a.Changed[0].Revision != 16 {
			t.Errorf("%+v, and the last one: %+v, %v", p.port.groups, c.a, c.err)
		}
	})
}
