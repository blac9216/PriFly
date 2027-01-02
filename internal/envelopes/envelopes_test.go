//go:build linux

package envelopes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/correction"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx, tid = context.Background(), attempttest.ID

func ref(kind, id string) map[string]any { return map[string]any{"kind": kind, "id": id} }

func at(kind, id string) map[string]any {
	return map[string]any{"kind": kind, "id": id, "revision": json.Number("1")}
}

// rig is a real database. Work Items 1 and 2 have the attempts 1, 13 and 2, 14. The plan's records are stand-ins, by ID.
type rig struct {
	*testing.T
	*attempttest.DB
	Book
	plan map[string]string
	n    int
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func (r *rig) put(recs ...map[string]any) {
	r.Helper()
	r.n++
	_, err := r.DB.Lane.Submit(ctx, store.Command{ID: tid("cmd", r.n), Type: "test.save", TypeVersion: 1, Actor: tid("act", 1), Correlation: "x", RequestDigest: strings.Repeat("a", 64)}, func(*store.View) (w store.Write, _ error) {
		for _, rec := range recs {
			candidate.Save(&w, rec)
		}
		w.Proofs = w.Needs()
		return w, nil
	})
	r.ok(err)
}

func (r *rig) set(id string, set map[string]any) { r.copy(id, id, set) }

// over ends attempt n with a result. It ran from 10:00:00 to then, if that isn't "".
func (r *rig) over(n int, result, ran string) {
	r.Helper()
	if ran != "" {
		all := attempttest.Fixture(r.T, "attempt_launch", 0, tid("lch", n), map[string]any{"attempt": ref("worker_attempt", tid("att", n)), "user": json.Number(fmt.Sprint(20000 + n)), "container": strings.Repeat(string(rune('a'+n%5)), 64), "started": "2026-12-28T10:00:00Z",
			"exit": map[string]any{"finished": "2026-12-28T" + ran + "Z", "code": json.Number("0")}})
		if ran == "gone" {
			all["exit"] = "GONE"
		}
		has := []string{"kind", "schema_version", "id", "attempt", "generation", "user"}
		for i, step := range []struct{ name, more string }{{"CLAIMED", ""}, {"CREATE_ARMED", "create"}, {"CREATE_OBSERVED", "container"}, {"START_ARMED", ""}, {"SEEN_RUNNING", "started"}, {"ENDED", "exit"}} {
			launch := map[string]any{"revision": json.Number(fmt.Sprint(i)), "step": step.name}
			if step.more != "" {
				has = append(has, step.more)
			}
			for _, k := range has {
				launch[k] = all[k]
			}
			r.put(launch)
		}
	}
	r.set(tid("att", n), map[string]any{"state": "TERMINATED", "terminal_result": result})
}

// copy saves a record like another one, because a record can only name saved ones. The same one it changes.
func (r *rig) copy(from, id string, set map[string]any) {
	r.Helper()
	var rec map[string]any
	r.ok(r.Published.Read(func(v *store.View) (err error) { rec, err = candidate.Record(ctx, v, from); return err }))
	if id != from {
		rec["id"], rec["revision"] = id, json.Number("0")
	}
	maps.Copy(rec, set)
	r.put(rec)
}

func begin(t *testing.T) *rig {
	r := &rig{T: t, DB: attempttest.Begin(t, map[string]publication.Type{"test.save": {}}), n: 100}
	r.Exact = func(_ context.Context, _ *store.View, at store.Ref) ([]byte, bool, error) {
		s, ok := r.plan[at.ID]
		return []byte(s), ok && at.Revision == 1, nil // the one that the Work Item names
	}
	r.plan = map[string]string{}
	r.copy(tid("xen", 1), tid("xen", 2), nil)
	for n := range 2 {
		r.set(tid("wi", n+1), map[string]any{"execution_envelope": at("execution_envelope", tid("xen", n+1))})
		r.plan[tid("xen", n+1)] = `{"bounds": {"attempts": 4, "worker_minutes": 300, "attempt_minutes": 90}}`
		r.copy(tid("att", n+1), tid("att", n+13), map[string]any{"work_item": ref("work_item", tid("wi", n+1))})
	}
	return r
}

func (r *rig) afford(job string) (err error) {
	_ = r.Published.Read(func(v *store.View) error {
		err = r.Afford(ctx, v, nil, "", correction.Step{Item: tid("wi", 1), Job: job, Pattern: tid("att", 13)})
		return nil
	})
	return err
}

func (r *rig) want(what string, err error, of, limit string, spent Spent) {
	r.Helper()
	var x *Exhausted
	if of == "" {
		if err != nil {
			r.Errorf("%s: %v", what, err)
		}
	} else if !errors.As(err, &x) || !errors.Is(err, candidate.ErrNotYet) || errors.Is(err, candidate.ErrBusy) || x.Of != of || x.What != limit || x.Spent != spent {
		r.Errorf("%s: %v", what, err)
	}
}

func TestAWorkItemsLimits(t *testing.T) {
	r := begin(t)
	xen := func(attempts, minutes int) {
		r.plan[tid("xen", 1)] = fmt.Sprintf(`{"bounds": {"attempts": %d, "worker_minutes": %d, "attempt_minutes": 90}}`, attempts, minutes)
	}
	xen(3, 270)
	r.want("two that may still take all their time", r.afford(correction.Again), "", "", Spent{})
	xen(3, 269)
	r.want("a minute too few", r.afford(correction.Again), tid("wi", 1), "minutes", Spent{2, 180})
	xen(2, 900)
	r.want("an attempt too few", r.afford(correction.Review), tid("wi", 1), "attempts", Spent{2, 180})

	r.over(1, "COMPLETED", "10:10:01")
	xen(3, 11+90+90)
	r.want("eleven minutes, begun ones in full", r.afford(correction.Again), "", "", Spent{})
	xen(3, 11+90+89)
	r.want("one less", r.afford(correction.Again), tid("wi", 1), "minutes", Spent{2, 101})
	if err := r.afford(correction.Again); !strings.Contains(err.Error(), "Spent: 2 of 3 attempts, and 101 of 190 minutes. The next") {
		t.Error(err)
	}

	r.over(13, "INTERRUPTED", "gone")
	xen(3, 11+90+89)
	r.want("nobody saw when it ended", r.afford(correction.Again), tid("wi", 1), "minutes", Spent{2, 101})
	r = begin(t)
	r.over(1, "COMPLETED", "09:00:00")
	xen(3, 269)
	r.want("it ended before it began: the clock was set back", r.afford(correction.Again), tid("wi", 1), "minutes", Spent{2, 180})
	r = begin(t)
	r.over(1, "COMPLETED", "15:00:00")
	xen(3, 300+90+89)
	r.want("it ran longer than it may", r.afford(correction.Again), tid("wi", 1), "minutes", Spent{2, 390})
	r.plan[tid("xen", 1)] = `{"bounds": "PLANTED"}`
	if err := r.afford(correction.Again); err == nil || errors.Is(err, candidate.ErrNotYet) {
		t.Error("limits that can't be read allow nothing, and more of them wouldn't help:", err)
	}
	delete(r.plan, tid("xen", 1))
	if err := r.afford(correction.Again); err == nil || errors.Is(err, candidate.ErrNotYet) || !strings.Contains(err.Error(), "nobody knows its limits") {
		t.Error("limits that nobody knows allow nothing:", err)
	}
}

func TestAnAttemptThatNeverRanTookNothing(t *testing.T) {
	r := begin(t)
	r.over(1, "CANCELLED", "")
	r.plan[tid("xen", 1)] = `{"bounds": {"attempts": 1, "worker_minutes": 90, "attempt_minutes": 90}}`
	r.want("the other one still runs", r.afford(correction.Again), tid("wi", 1), "attempts", Spent{1, 90})
	r.over(13, "CANCELLED", "")
	r.want("both were ended unclaimed", r.afford(correction.Again), "", "", Spent{})
	r.copy(tid("att", 2), tid("att", 40), map[string]any{"state": "ADMITTED", "work_item": ref("work_item", tid("wi", 1))})
	r.want("a new one counts before anybody claims it", r.afford(correction.Again), tid("wi", 1), "attempts", Spent{1, 90})
}

// A read that fails must not look like less that was spent, or like a limit.
func TestAReadThatFailsAllowsNothing(t *testing.T) {
	r := begin(t)
	r.over(13, "COMPLETED", "10:20:00")
	exact, away, whole := r.Exact, errors.New("away"), ctx
	defer func() { ctx = whole }()
	for n := range 4 {
		asked, stop := 0, func() {}
		ctx, stop = context.WithCancel(whole)
		r.Exact = func(c context.Context, v *store.View, at store.Ref) ([]byte, bool, error) {
			if asked++; asked == n/2+1 && n%2 == 0 { // the item's limits, and then what attempt 1 may take
				return nil, false, away
			} else if asked == n/2+1 {
				stop() // so the next read from the database fails: the item's attempts, and then the launch of attempt 13
			}
			return exact(c, v, at)
		}
		if err := r.afford(correction.Again); !errors.Is(err, away) && !errors.Is(err, context.Canceled) {
			t.Error(n, err)
		}
		stop()
	}
}
