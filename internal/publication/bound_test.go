package publication

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

func TestTheReceiptsForm(t *testing.T) {
	b, err := json.Marshal(Receipt{"FULL", "db/1/", "0f", 3, 4, []Member{{"cmd_1", "aa"}}, "bb", Tools{"cc", "dd", "ee"}})
	want := `{"kind":"FULL","lineage":"db/1/","txid":"0f","first_sequence":3,"last_sequence":4,"members":[{"command_id":"cmd_1","result_sha256":"aa"}],"image_sha256":"bb","tools":{"litestream_sha256":"cc","configuration_sha256":"dd","reader":"ee"}}`
	if string(b) != want || err != nil {
		t.Errorf("%s, %v", b, err)
	}
}

// granted is a part of an open grant, with so much room.
func granted(t *testing.T, room r2transport.Room) *r2transport.Account {
	t.Helper()
	a, err := (&r2transport.Adapter{Name: "x", Generation: 7}).Open(r2transport.Grant{ID: "g", Generation: 7, Adapter: "x", Class: r2transport.Ordinary, Prefixes: []string{"db/1/", "coordination.json"}, Room: room, Until: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	part, err := a.Reserve(room, 0)
	if err != nil {
		t.Fatal(err)
	}
	return part
}

func TestTheBoundCountsWhatIsWritten(t *testing.T) {
	m, at, during := &r2transport.Meter{}, uint64(7), func() {}
	list := func(page string) r2transport.Request {
		return r2transport.Request{Method: "GET", Query: url.Values{"prefix": {"db/1/"}, "continuation-token": {page}}}
	}
	p := &Planner{Meter: m, Position: func() uint64 { return at }, Plan: func(ctx context.Context, client string, of uint64) (int, error) {
		if by, limited := ctx.Deadline(); !limited || time.Until(by) > 5*time.Minute {
			t.Error("a plan may hang")
		}
		for _, page := range []string{"1", "2"} {
			ended, err := m.Charge(client, list(page))
			if err != nil {
				return 0, err
			}
			ended(r2transport.Record{Status: 200})
		}
		during()
		return int(of), nil
	}}
	if _, err := p.Bound(nil, store.Size{}); !errors.Is(err, ErrNoPlan) || !p.Due() {
		t.Error("a bound without a plan:", err)
	}
	if err := p.Measure(t.Context(), granted(t, r2transport.Room{Requests: 1})); !errors.Is(err, r2transport.ErrNoRoom) || !p.Due() {
		t.Error("a plan that had no room:", err)
	}
	var beside sync.WaitGroup // a publication asks while the plan is made
	r := start(t)
	beside.Go(func() {
		for range 1000 {
			p.Due()
		}
	})
	beside.Go(func() {
		_ = r.snap.Read(func(v *store.View) error {
			for range 1000 {
				p.Bound(v)
			}
			return nil
		})
	})
	err := p.Measure(t.Context(), granted(t, r2transport.Room{Requests: 2}))
	if beside.Wait(); err != nil || p.Due() {
		t.Fatal(err)
	}
	if _, err := m.Charge(PlanClient, list("1")); !errors.Is(err, r2transport.ErrNoGrant) {
		t.Errorf("the plan's account stays open: %v", err)
	}
	size, rest := int64(0), r2transport.Room{Writes: 64, Requests: 128 + 2*2}
	bound := func(writes ...store.Size) (k r2transport.Room, err error) {
		err = r.snap.Read(func(v *store.View) (err error) { k, err = p.Bound(v, writes...); return err })
		return k, err
	}
	if err := r.snap.Read(func(v *store.View) (err error) { size, err = v.Size(); return err }); err != nil || size < 100_000 {
		t.Fatal(size, err)
	}
	for _, c := range []struct {
		at       uint64
		writes   []store.Size
		bytes    int64 // beside the database
		requests int
	}{
		{7, []store.Size{{New: 300, Old: 20}}, 300 + 320, 7 + 2*32},
		{7, []store.Size{{New: 300, Old: 20}, {New: 50, Old: 7}}, 350 + 57, 7 + 2*64},
		{7, []store.Size{{New: 300, Old: 1 << 40}}, 300 + 300 + size, 7 + 2*32}, // no more pages than there are
		{17, []store.Size{{New: 300, Old: 20}}, 300 + 320, 7 + 2*(10+32)},
	} {
		at = c.at
		want := rest
		want.Bytes, want.Requests = size+c.bytes, rest.Requests+c.requests
		if got, err := bound(c.writes...); err != nil || got != want {
			t.Errorf("at %d for %v: %+v, not %+v, %v", c.at, c.writes, got, want, err)
		}
	}
	at = 506
	if p.Due() {
		t.Error("due after 499 positions")
	}
	if at++; !p.Due() {
		t.Error("not due after 500")
	}
	during = func() { // groups are published meanwhile, and count as files
		at += 3
		if p.Measure(t.Context(), granted(t, r2transport.Room{Requests: 2})) == nil {
			t.Error("two plans at once")
		}
	}
	err = p.Measure(t.Context(), granted(t, r2transport.Room{Requests: 2}))
	if got, err2 := bound(store.Size{}); err != nil || err2 != nil || got.Requests != rest.Requests+507+2*(3+32) {
		t.Errorf("after a plan while the position moved: %+v, %v, %v", got, err, err2)
	}
}

// A command with as many records as an import may have, in a database of 50 MB. After a restart it needs no more.
func TestWhatFitsBeforeTheCommitFitsAfterARestart(t *testing.T) {
	r, plan := start(t), &Planner{files: 1, Position: func() uint64 { return 0 }}
	l, before, again := r.lane(t), r2transport.Room{}, r2transport.Room{}
	for n := 1; n <= 5; n++ { // it grows by 10 MB each time
		w := many(n, 1)
		w.Records[0]["name"] = strings.Repeat("x", 10<<20)
		if _, err := l.Submit(t.Context(), w.Command, func(*store.View) (store.Write, error) { return w, nil }); err != nil {
			t.Fatal(err)
		}
	}
	w := many(6, 300)
	if _, err := r.db.Write(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if err := r.snap.Read(func(v *store.View) error {
		most, err := w.Most()
		after, err2 := r.db.Wrote(t.Context(), v.Sequence())
		before, _ = plan.Bound(v, most)
		again, _ = plan.Bound(v, after)
		return errors.Join(err, err2)
	}); err != nil || again.Bytes < 50<<20 || again.Bytes > before.Bytes || again.Writes > before.Writes || again.Requests > before.Requests {
		t.Errorf("%+v before the commit, %+v after it, %v", before, again, err)
	}
	if _, err := granted(t, r2transport.Room{Bytes: 256 << 20, Writes: 1024, Requests: 8192}).Ticket(before); err != nil {
		t.Error("it is refused:", err)
	}
}

// many is one command with so many new projects. The first command brings the policy that all name.
func many(n, projects int) store.Write {
	w := store.Write{Command: command(n, "project.change", "a")}
	for i := range projects {
		one := project(n, 1)
		one.Records[0]["id"] = tid("prj", 1000*n+i)
		one.Events[0].ID, one.Events[0].Subject.ID = tid("evt", 1000*n+i), tid("prj", 1000*n+i)
		if one.Records[1]["project"] = map[string]any{"kind": "project", "id": tid("prj", 1000)}; n+i > 1 {
			one.Records = one.Records[:1]
		}
		w.Records, w.Events = append(w.Records, one.Records...), append(w.Events, one.Events...)
	}
	return w
}
