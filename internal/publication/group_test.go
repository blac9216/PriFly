package publication

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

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
		case <-time.After(20 * time.Second):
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
		want(t, leaves.a, Unresolved, int64(i), 0)
		want(t, other.a, Released, int64(i+1), 2)
	}
	cs := together(3, "project.change")
	ctx, stop := context.WithCancel(bg)
	cs[1].ctx, cs[1].decide = ctx, func(*store.View) (store.Write, error) { stop(); return store.Write{}, ctx.Err() }
	again := *cs[0] // the same command twice
	r.arrive(t, cs[0], &again, cs[1], cs[2])
	want(t, cs[1].a, Unresolved, 3, 0)
	want(t, cs[2].a, Released, 4, 2)
	want(t, again.a, Released, 3, 2)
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
	want(t, cs[0].a, Released, 2, 2)
}

// The same commands leave the same database, if they wait together or come one by one (V03b).
func TestTheQueueChangesNothingElse(t *testing.T) {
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
					if len(r.sizes(t)) != 24 {
						t.Error("a group has two members")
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
