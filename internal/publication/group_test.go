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
	r.lane.turn <- struct{}{}
	done := make(chan bool)
	for i, c := range cs {
		c.ctx = cmp.Or(c.ctx, bg)
		go func() { c.a, c.err = r.lane.Submit(c.ctx, c.command, c.decide); done <- true }()
		for r.queued() != i+1 {
			time.Sleep(time.Millisecond)
		}
	}
	<-r.lane.turn
	r.lane.next()
	for range cs {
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
	r, left := shared(t), make(chan Answer)
	ctx, stop := context.WithCancel(bg)
	for _, late := range []bool{false, true} { // late: its turn comes just then, and it must give it back
		r.lane.turn <- struct{}{}
		ctx, stop = context.WithCancel(bg)
		go func() {
			left <- r.submit(t, ctx, command(8, "project.change", "a"), func(*store.View) (store.Write, error) { return store.Write{}, ctx.Err() })
		}()
		for r.queued() == 0 {
			time.Sleep(time.Millisecond)
		}
		e := r.lane.queue[0]
		if late {
			r.lane.queue = nil
		}
		if stop(); late {
			time.Sleep(10 * time.Millisecond)
			e.turn <- struct{}{}
		}
		if want(t, <-left, Unresolved, 0, 0); !late {
			<-r.lane.turn
		}
		if r.queued() != 0 || len(r.lane.turn) != 0 {
			t.Fatal("it still waits, or has the lane")
		}
	}
	cs := together(3, "project.change")
	cs[1].ctx, stop = context.WithCancel(bg)
	cs[1].decide = func(*store.View) (store.Write, error) { stop(); return store.Write{}, cs[1].ctx.Err() }
	again := *cs[0] // the same command twice
	r.arrive(t, cs[0], &again, cs[1], cs[2])
	want(t, cs[1].a, Unresolved, 1, 0)
	want(t, cs[2].a, Released, 2, 2)
	want(t, again.a, Released, 1, 2)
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
