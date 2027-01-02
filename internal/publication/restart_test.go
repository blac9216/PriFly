package publication

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/store"
)

// restarted is a new process over it.
type restarted struct {
	*halted
	*Restart
	f     *Frontier
	lane  *Lane
	early func(l *Lane) // runs before finish does anything with the lane
	holds []error
}

func (h *halted) restart(name string) *restarted {
	r := &restarted{halted: h}
	h.grant = nil // the old process's
	plan := &Planner{Position: func() uint64 { at, _, _ := r.f.Proven(); return at }, Meter: h.Meter, Plan: func(_ context.Context, client string, _ uint64) (int, error) {
		ended, err := h.Meter.Charge(client, r2transport.Request{Method: "GET", Query: map[string][]string{"prefix": {"db/1/"}}})
		if err == nil {
			ended(r2transport.Record{Status: 200})
		}
		return 3, err
	}}
	h.Prover.Published, h.Prover.Whole = func() (uint64, string, error) { return r.f.Proven() }, plan.Whole
	h.Prover.synced, h.Prover.at = 0, 0
	r.Restart = &Restart{DB: h.db, Prover: h.Prover, Dir: h.dir, Left: func(err error) { r.holds = append(r.holds, err) },
		Open: func(ctx context.Context, a *r2transport.Account) (f *Frontier, err error) {
			if f, err = OpenFrontier(ctx, "coordination.json", 7, h.Prover, h.coordinates, a); err == nil {
				r.f = f
			}
			return f, err
		},
		Grants: &Grants{Adapter: &r2transport.Adapter{Name: name, Generation: 7}, Meter: h.Meter, Clients: []string{LitestreamClient, CompactionClient}, Actor: tid("act", 1),
			Bound: plan.Bound, Measure: plan.Measure, OnHold: func(err error, _ time.Time) { r.holds = append(r.holds, err) }}}
	return r
}

// updates has answer say what becomes of each write of the record, and counts them.
func (h *halted) updates(answer func(n int) int) *int {
	n := new(int)
	h.s3.Answer = func(q *http.Request) int {
		if q.Method != "PUT" || q.URL.Path != "/b/coordination.json" {
			return 0
		}
		*n++
		return answer(*n)
	}
	return n
}

// finish does all that a restart has to do.
func (r *restarted) finish(ctx context.Context) error {
	f, v, err := r.Claim(ctx)
	if err != nil {
		return err
	}
	snap := query.New(v)
	r.snap = snap
	if r.lane, err = New(ctx, r.db, f, snap, map[string]Type{"project.change": {}, RenewType: {}}, 7, r.dir, r.Grants); err != nil {
		return err
	}
	r.lane.Replaced = f.Replaced
	if r.early != nil {
		r.early(r.lane)
	}
	return r.Finish(ctx, r.lane)
}

func TestARestartWithLitestream(t *testing.T) {
	p, _ := withLitestream(t, "")
	h := halt(t, p)
	for range 2 {
		h.commit(t)
	}
	if r := h.restart("new"); r.finish(t.Context()) != nil || h.record(t).Sequence != 4 || h.record(t).Claim.Adapter != "new" {
		t.Errorf("%+v, %v", h.record(t), r.holds)
	}
}

// A restore doesn't say why it failed, and there is no grant for an audit yet.
func TestARestartFindsOutThatFilesAreDamaged(t *testing.T) {
	for _, damaged := range []bool{true, false} {
		p, _ := withLitestream(t, "")
		h := halt(t, p)
		h.commit(t)
		r := h.restart("new")
		a := &Auditor{Replica: h.Replica.(*replica.Litestream), Transport: h.via, Meter: h.Meter, Lineage: "db/1/", Dir: t.TempDir(), Published: func() (uint64, string, error) { return r.f.Proven() }, news: make(chan struct{})}
		r.Reread, h.Prover.Restored = a.Reread, a.Restored
		h.Prover.Whole = func() r2transport.Room { return r2transport.Room{Requests: 190} } // of the ticket's 197 or so: there is one try
		if damaged {
			h.s3.Answer = func(q *http.Request) int { // nothing new takes a damaged file's place
				return map[bool]int{true: 503}[q.Method == "PUT" && strings.Contains(q.URL.Path, "/db/1/")]
			}
			for k, b := range h.s3.Objects {
				if strings.HasPrefix(k, "db/1/") {
					h.s3.Objects[k] = b[:len(b)-9]
				}
			}
		}
		_, v, err := r.Claim(t.Context())
		if err == nil {
			v.Discard()
			a.result = nil
			if err := a.Reread(t.Context(), r.pending.First); err != nil || a.result != nil {
				t.Errorf("sound files: %v, %+v", err, a.result) // reading them is no audit
			}
		}
		if _, err := h.Meter.Charge(AuditClient, r2transport.Request{Method: "GET", Key: "db/1/x"}); !errors.Is(err, r2transport.ErrNoGrant) {
			t.Error("the reading's room is open after it:", err)
		}
		if errors.Is(err, replica.ErrMismatch) != damaged || errors.Is(a.Hold(), replica.ErrMismatch) != damaged || (err == nil) == damaged {
			t.Errorf("%v, holds %v", err, a.Hold())
		}
	}
}

func TestARestartFinishesThenRenewsThenGoesOn(t *testing.T) {
	for _, n := range []int{0, 1, 2, 11, 16} {
		for _, killed := range []string{"after the commits", "after the copy", "after the update"} {
			if n == 0 && killed != "after the commits" {
				continue
			}
			t.Run(fmt.Sprintf("%d %s", n, killed), func(t *testing.T) {
				t.Parallel()
				p, c := copied(t)
				h := halt(t, p, map[string]func(w *store.Write){ // at the storage limit no ordinary grant is left, or only another generation's
					"after the copy":    func(w *store.Write) { w.Records[0]["class"] = "CONTROL" },
					"after the update":  func(w *store.Write) { w.Records[0]["generation"], w.Records[0]["prefixes"] = 6, []any{"db/0/"} },
					"after the commits": func(*store.Write) {}}[killed])
				for range n {
					h.commit(t)
				}
				last := int64(1 + n)
				g, err := h.pub.committed(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				switch killed {
				case "after the copy":
					if _, err := c.Sync(t.Context()); err != nil {
						t.Fatal(err)
					}
				case "after the update":
					k, _ := h.grant.Ticket(r2transport.Room{Bytes: 100 << 20, Writes: 100, Requests: 200})
					f, err := OpenFrontier(t.Context(), "coordination.json", 7, h.Prover, h.coordinates, h.grant)
					if err := errors.Join(err, f.Publish(t.Context(), g, k)); err != nil {
						t.Fatal(err)
					}
				}
				before, r := h.record(t), h.restart("new")
				writes := h.updates(func(int) int { return 0 })
				said, first := make(chan string, 1), new(r2transport.Ticket)
				r.early = func(l *Lane) { // it came before the renewal, and has to wait for it
					first = r.renewal
					if n == 0 {
						l.turn <- struct{}{} // somebody has it who gets no ticket
					}
					go func() {
						if n == 0 {
							time.Sleep(10 * time.Millisecond)
							l.mu.Lock()
							l.mu.Unlock()
							<-l.turn
						}
						a, err := l.Submit(t.Context(), command(800, "project.change", "a"), change(800, max(1, last)))
						said <- fmt.Sprintf("%s at %d, %v", a.Disposition, a.Sequence, err)
					}()
				}
				if err := r.finish(t.Context()); err != nil {
					t.Fatal(err, r.holds)
				}
				if got := <-said; got != fmt.Sprintf("%s at %d, <nil>", Released, last+2) {
					t.Error(got)
				}
				for of, k := range map[string]*r2transport.Ticket{"the group's": r.pending, "the renewal's": first} {
					restored, wrote, copied := 0, 0, 0
					for asked := range k.First.Ends() {
						restored += strings.Count(asked.Key, "/0009/")
						copied += strings.Count(asked.Method+asked.Key, "PUTdb/1/0000/")
						wrote += strings.Count(asked.Method+asked.Key, "PUTcoordination.json")
					}
					if group := of == "the group's"; restored != map[bool]int{true: 1}[group] || copied != 1 || wrote > 1 || !group && wrote != 1 || group && before.Sequence != last && wrote != 1 {
						t.Errorf("%s ticket: %d restores, %d copies, %d updates", of, restored, copied, wrote)
					}
				}
				if c := h.record(t); c.Sequence != last+2 || *c.Claim != (Claim{tid("stg", 90), "new"}) {
					t.Errorf("%+v", c)
				}
				if want := map[bool]int{true: 3, false: 4}[before.Sequence == last]; *writes != want { // the claim, the group, the renewal and the new command
					t.Errorf("%d writes of the record, not %d", *writes, want)
				}
				r.snap.Read(func(v *store.View) error {
					grants, err := v.OpenGrants(t.Context())
					stands, err3 := newest(grants, r2transport.Standby)
					live, err4 := newest(grants, r2transport.Ordinary)
					_, open, err2 := v.Storage(t.Context())
					if stands.ID == tid("stg", 90) || stands.Adapter != "" || stands.at != last+1 || live.Adapter != "new" || live.ID != r.live.Load().ID || live.at != last+1 || live.Generation != 7 || !slices.Equal(live.Prefixes, []string{"db/1/", "coordination.json"}) || !slices.Equal(stands.Prefixes, live.Prefixes) || open != 2<<30+2*768*mib || errors.Join(err, err2, err3, err4) != nil {
						t.Errorf("%+v, %+v, %d MiB open, %v, %v", stands.Grant, live.Grant, open/mib, err, err2)
					}
					return nil
				})
				if len(c.seeds) != 1 || len(r.holds) != 0 {
					t.Error("seeds", c.seeds, r.holds)
				}
				if n == 1 { // and once more
					if err := h.restart("newer").finish(t.Context()); err != nil || h.record(t).Claim.Adapter != "newer" || h.record(t).Sequence != last+3 {
						t.Errorf("%v, %+v", err, h.record(t))
					}
				}
			})
		}
	}
}

// A start that ends before its renewal says that no later one goes on, or that one may, if the renewal may be stored.
func TestAStartThatEndsIsTheLast(t *testing.T) {
	t.Parallel()
	for _, c := range []struct { // the update that is refused, or during which the start is ended: the group's, the renewal's, a new command's
		update, status, reads, last int // reads: what each read after it is answered; last: what is published in the end
		is                          error
	}{{2, 403, 0, 1, ErrRecover}, {2, 503, 503, 1, ErrRecover}, {2, 1503, 403, 2, ErrRecover}, {3, 403, 0, 2, ErrRecover}, {3, 503, 403, 2, ErrUnsure}, {3, 1503, 403, 3, ErrUnsure}, {3, 1503, 503, 3, ErrUnsure}, {4, 403, 0, 3, ErrStops}} {
		p, _ := copied(t)
		h := halt(t, p)
		h.commit(t)
		r, told, byItself, n := h.restart("new"), error(nil), c.reads != 503, 0
		ctx, stop := context.WithCancel(t.Context())
		h.s3.Answer = func(q *http.Request) int {
			put := q.Method == "PUT" && q.URL.Path == "/b/coordination.json"
			if n += map[bool]int{true: 1}[put]; n != c.update || !put && q.Method != "GET" {
				return 0
			} else if put {
				return c.status
			} else if !byItself {
				stop()
			}
			return c.reads
		}
		r.early = func(l *Lane) { l.OnStop = func(err error) { told = err } } // the start ends by itself
		err, renewed := r.finish(ctx), c.update == 4
		if renewed && err == nil {
			r.lane.OnStop = func(err error) { told = err; stop() }
			_, err = r.lane.Submit(ctx, command(800, "project.change", "a"), change(800, 2))
		}
		h.s3.Answer = nil
		at := h.record(t).Sequence
		for _, e := range []error{ErrRecover, ErrUnsure, ErrStops} {
			if at != int64(c.last) || errors.Is(err, e) != (e == c.is && !renewed) || errors.Is(told, e) != (e == c.is && byItself) || !renewed && strings.Contains(err.Error(), "403") != (c.status == 403 || c.reads == 403) {
				t.Errorf("%+v: %v; told %v, and %d is published", c, err, told, at)
			}
		}
		if err, goesOn := h.restart("newer").finish(t.Context()), c.last == 3; errors.Is(err, ErrRecover) == goesOn || (h.record(t).Claim.Adapter == "newer") != goesOn {
			t.Errorf("%+v, and then: %v, %+v", c, err, h.record(t))
		}
	}
}

// The claim changes nothing else, and is made once, also if its answer is lost.
func TestAClaimMovesNothing(t *testing.T) {
	t.Parallel()
	p, _ := copied(t)
	h := halt(t, p, func(w *store.Write) { w.Records, w.Events = w.Records[1:], w.Events[1:] }) // at the storage limit there may be no ordinary grant
	h.commit(t)
	before, r := h.record(t), h.restart("new")
	stored := h.updates(func(n int) int { return map[bool]int{true: 1503}[n == 1] })
	var asked []store.Size
	r.Bound = func(_ *store.View, w ...store.Size) (r2transport.Room, error) {
		asked = append(asked, w...)
		return r2transport.Room{Bytes: int64(len(w)) * mib, Requests: 300}, nil
	}
	if _, _, err := r.Claim(t.Context()); err != nil {
		t.Fatal(err)
	}
	before.Claim = &Claim{tid("stg", 90), "new"}
	if b, _ := before.encode(); string(b) != string(h.s3.Objects["coordination.json"]) || *stored != 1 {
		t.Errorf("%s\n%+v after %d writes", b, h.record(t), *stored)
	}
	if w, err := h.db.Wrote(t.Context(), 1); err != nil || !slices.Equal(asked, []store.Size{w, w, renewalWrites}) || r.pending.First.Holds(r2transport.Room{Bytes: 2 * mib}) || !r.renewal.First.Holds(r2transport.Room{Bytes: 2 * mib}) {
		t.Error("the tickets are for", asked, w, err)
	}
	// It stopped then. Nobody may use the grant again.
	if _, _, err := h.restart("newer").Claim(t.Context()); !errors.Is(err, ErrRecover) || !errors.Is(err, ErrClaimed) || h.record(t).Claim.Adapter != "new" || h.record(t).Sequence != 1 {
		t.Errorf("%v, %+v", err, h.record(t))
	}
}

// Only a start that may have stored its claim says that it may have been the last.
func TestAStartThatEndsWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		claim, reads int // what is answered to the claim, and to each read after it
		requests     int // beside the tickets and the plans
		is           error
		unsure, open bool // open: that is what reading the record ends with
	}{
		"stored, and stopped":       {1503, 503, 9, context.Canceled, true, false},
		"stored, and no room":       {1503, 503, 2, r2transport.ErrNoRoom, true, false},
		"overtaken, and stopped":    {1503, 404, 9, context.Canceled, true, false},
		"no room to send it":        {1503, 503, 1, r2transport.ErrNoRoom, false, false},
		"another was first":         {412, 503, 9, context.Canceled, false, false},
		"stopped before it is sent": {0, 503, 9, context.Canceled, false, false},
		"damage was found earlier":  {0, 0, 9, replica.ErrMismatch, false, true},
		"a newer generation":        {0, 0, 9, ErrStopped, false, true},
		"no room to ask again":      {0, 0, 9, r2transport.ErrNoRoom, false, true},
	} {
		p, _ := copied(t)
		h := halt(t, p, func(w *store.Write) { w.Records[1]["requests"] = 2*8192 + 6400 + c.requests })
		r, sent := h.restart("new"), c.claim == 0
		ctx, stop := context.WithCancel(t.Context())
		r.OnHold = func(error, time.Time) { stop() }
		if c.open {
			r.Open = func(context.Context, *r2transport.Account) (*Frontier, error) { return nil, c.is }
		}
		h.s3.Answer = func(q *http.Request) int {
			if sent = sent || q.Method == "PUT"; q.Method == "PUT" {
				return c.claim
			}
			return map[bool]int{true: c.reads}[sent]
		}
		if _, _, err := r.Claim(ctx); !errors.Is(err, c.is) || errors.Is(err, ErrUnsure) != c.unsure || errors.Is(err, ErrRecover) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOnlyRecoveryGoesOn(t *testing.T) {
	for name, c := range map[string]struct {
		set   func(t *testing.T, h *halted, r *restarted)
		says  string
		grant []func(w *store.Write) // refused before the claim
	}{
		"room for one ticket": {func(t *testing.T, h *halted, r *restarted) {
			r.Bound = func(_ *store.View, w ...store.Size) (r2transport.Room, error) {
				return r2transport.Room{Bytes: map[bool]int64{true: 193 * mib}[len(w) == 2]}, nil
			}
		}, "beyond what any storage grant has", nil},
		"the pending group's own size is too much": {func(t *testing.T, h *halted, r *restarted) {
			r.Bound = func(_ *store.View, w ...store.Size) (r2transport.Room, error) {
				return r2transport.Room{Bytes: map[bool]int64{true: 193 * mib}[len(w) == 1 && w[0].New > 0]}, nil
			}
		}, "beyond what any storage grant has", nil},
		"the next grant isn't published": {func(t *testing.T, h *halted, r *restarted) {
			w := issue(2, 1<<30)
			w.Records[0] = StandbyGrant(tid("stg", 2), 7, []string{"db/1/", "coordination.json"})
			if _, err := h.db.Write(t.Context(), w); err != nil {
				t.Fatal(err)
			}
		}, "is of sequence 3, and 1 is published", nil},
		"another generation": {func(t *testing.T, h *halted, r *restarted) { r.Adapter.Generation = 8 }, "of generation 7", nil},
		"too few bytes":      {nil, "beyond what the storage grant allows", []func(w *store.Write){func(w *store.Write) { w.Records[1]["bytes"] = 300 * mib }}},
		"no room for plans":  {nil, "beyond what the storage grant allows", []func(w *store.Write){func(w *store.Write) { w.Records[1]["requests"] = 2 * 8192 }}},
		"no standby grant":   {nil, "no standby grant", []func(w *store.Write){func(w *store.Write) { w.Records, w.Events = w.Records[:1], w.Events[:1] }}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _ := copied(t)
			h := halt(t, p, c.grant...)
			h.commit(t)
			r := h.restart("new")
			if c.set != nil {
				c.set(t, h, r)
			}
			if _, _, err := r.Claim(t.Context()); !errors.Is(err, ErrRecover) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%v", err)
			}
			if now := h.record(t); now.Sequence != 1 || c.grant != nil && now.Claim != nil {
				t.Error("something was published")
			}
		})
	}
}

// Neither an outage before the claim nor one after it takes the grant's time away. A restore that fails is tried again
// while the ticket has room for a whole one, but not one that gives back something else. If another process claims the grant
// after this one read the record, the record is read again, and says so.
func TestAnOutageOnlyDelaysARestart(t *testing.T) {
	const first, before, damaged, late, noPlan, unread, missing = 0, -1, -2, -3, -4, -5, -6 // another process claims first, and also while this one can't write; the restored bytes are wrong, and only when the room is over; no plan, or no reading, ever succeeds; files are missing
	for restores, want := range map[int]struct {
		asked string // plans, restores and readings
		errs  []error
	}{
		2:       {"150 2 0", nil},
		9:       {"150 3 3", []error{ErrNoRestore, replica.ErrMismatch}},
		first:   {"0 0 0", []error{ErrClaimed}},
		before:  {"0 0 0", []error{ErrClaimed}},
		damaged: {"150 1 0", []error{replica.ErrMismatch}},
		late:    {"150 3 0", []error{ErrNoRestore, replica.ErrMismatch}},
		noPlan:  {"6400 0 0", []error{r2transport.ErrNoRoom}},
		unread:  {"150 3 5951", []error{ErrNoRestore, r2transport.ErrNoRoom}},
		missing: {"1 0 0", []error{replica.ErrMismatch}},
	} {
		synctest.Test(t, func(t *testing.T) {
			r, o := start(t), &one{}
			defer func() { r.snap.Read((*store.View).Discard) }()
			w := issue(1, 1<<30)
			w.Records, w.Events = append(w.Records, StandbyGrant(tid("stg", 90), 7, []string{"a/"})), append(w.Events, store.Event{ID: tid("evt", 990), Type: "storage_grant.issued", TypeVersion: 1, Subject: store.Ref{Kind: "storage_grant", ID: tid("stg", 90), Revision: 1}})
			if _, err := r.db.Write(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			g, err := r.pub.committed(t.Context())
			if err := errors.Join(err, r.pub.publish(t.Context(), g, nil)); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", filepath.Join(r.dir, "factory.db"))
			if err == nil {
				_, err = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
			}
			image, err2 := os.ReadFile(filepath.Join(r.dir, "factory.db"))
			if err := errors.Join(err, err2, db.Close()); err != nil {
				t.Fatal(err)
			}
			begins := begun()
			begins.Sequence, begins.Receipt.First, begins.Receipt.Last, begins.Receipt.Image = 1, 1, 1, digest(string(image))
			if err := Begin(t.Context(), o.on(nil), "coordination.json", begins); err != nil {
				t.Fatal(err)
			}
			var f *Frontier
			m, began, plans, failed := &r2transport.Meter{}, time.Now(), 0, 0
			o.do = slices.Repeat([]string{"503"}, 60)
			blocked := filepath.Join(r.dir, "published-1.db") // no copy is made while a folder has its name
			if restores == 2 {
				if err := errors.Join(os.Remove(blocked), os.MkdirAll(filepath.Join(blocked, "x"), 0o700)); err != nil {
					t.Fatal(err)
				}
			}
			asks := func(charge func(r2transport.Request) (func(r2transport.Record), error)) error {
				ended, err := charge(r2transport.Request{Method: "GET", Key: "a/x"})
				if err == nil {
					ended(r2transport.Record{Status: 200})
				}
				return err
			}
			told := false
			p := &Prover{Restored: func(at uint64, of string, err error) {
				told = told || at == 104 && of == digest(string(image)) && (restores == noPlan || errors.Is(err, replica.ErrMismatch))
			}, Local: r.db, Meter: m, Image: &replica.Image{Path: filepath.Join(r.dir, "image.db")}, Published: func() (uint64, string, error) { return f.Proven() },
				Whole: func() r2transport.Room { return r2transport.Room{Requests: 300} }}
			p.Replica = restoring(func(path string) error {
				if err := asks(func(q r2transport.Request) (func(r2transport.Record), error) { return m.Charge(SeedClient, q) }); err != nil {
					return err
				}
				if failed++; failed < restores || restores == unread || restores == late && failed < 3 {
					return errors.New("away")
				}
				return os.WriteFile(path, map[bool][]byte{true: []byte("damaged"), false: image}[restores == damaged || restores == late], 0o600)
			})
			read := 0
			again := &Restart{DB: r.db, Prover: p, Dir: r.dir, Reread: func(_ context.Context, a *r2transport.Account) error {
				if read++; restores == unread {
					return errors.Join(asks(a.Charge), errors.New("away"))
				} else if read < 3 || !a.Holds(p.Whole()) {
					return errors.New("away")
				}
				return replica.ErrMismatch
			}, Left: map[bool]func(error){true: func(error) {}, false: func(err error) { t.Error(err) }}[restores == 2],
				Open: func(ctx context.Context, a *r2transport.Account) (_ *Frontier, err error) {
					if f, err = OpenFrontier(ctx, "coordination.json", 7, o, o.on, a); err == nil && (restores == first || restores == before) && o.record(t).Claim == nil {
						other, err2 := OpenFrontier(ctx, "coordination.json", 7, o, o.on, a)
						if err = errors.Join(err2, other.Claim(ctx, tid("stg", 90), "other", a)); restores == before {
							o.do = []string{"503"}
						}
					}
					return f, err
				},
				Grants: &Grants{Adapter: &r2transport.Adapter{Name: "new", Generation: 7}, Meter: m, OnHold: func(error, time.Time) {
					if failed == restores {
						os.RemoveAll(blocked)
					}
				},
					Bound: func(*store.View, ...store.Size) (r2transport.Room, error) {
						return r2transport.Room{Bytes: mib, Writes: 1, Requests: 302}, nil
					},
					Measure: func(_ context.Context, a *r2transport.Account) error {
						if restores == noPlan {
							part, err := a.Reserve(planRoom, 0)
							for ; err == nil && asks(part.Charge) == nil; plans++ {
							}
							return errors.Join(err, errors.New("away"))
						}
						if plans++; restores == missing {
							return replica.ErrMismatch
						} // each try has requests of its own
						return errors.Join(asks(a.Charge), map[bool]error{true: errors.New("away")}[plans < 150])
					}}}
			_, v, err := again.Claim(t.Context())
			if err == nil {
				v.Discard()
			}
			for _, e := range []error{ErrClaimed, ErrNoRestore, replica.ErrMismatch, r2transport.ErrNoRoom} {
				if errors.Is(err, e) != slices.Contains(want.errs, e) || errors.Is(err, ErrRecover) != (want.errs != nil) {
					t.Errorf("%d: %v, %v", restores, err, e)
				}
			}
			if asked := fmt.Sprint(plans, failed, read); asked != want.asked || told != slices.Contains(want.errs, replica.ErrMismatch) || time.Since(began) < time.Hour && plans > 1 {
				t.Errorf("%d: asked %s times, not %s, in %s", restores, asked, want.asked, time.Since(began))
			}
			if by := map[bool]string{true: "other", false: "new"}[restores == first || restores == before]; o.record(t).Claim.Adapter != by {
				t.Error(o.record(t).Claim)
			}
			if again.pending == nil {
				return
			}
			_, over := again.old[0].Reserve(r2transport.Room{}, 0)
			if _, final := again.old[0].Spent(); final || over == nil {
				t.Error("the grant goes on after its time")
			}
			again.pending.Release()
			again.renewal.Release()
			if _, final := again.old[0].Spent(); !final {
				t.Error("something of the grant is never given back")
			}
		})
	}
}

// restoring is a Replica whose restores do what it says.
type restoring func(path string) error

func (restoring) Sync(context.Context) (uint64, error)                               { return 0, errors.New("not here") }
func (restoring) Digests() (string, string)                                          { return "", "" }
func (f restoring) Restore(_ context.Context, _ string, _ uint64, path string) error { return f(path) }

// A pending group has the later round that every group has, and a new image if a file is missing. A copy of 64 MiB fits
// one later round only.
func TestAPendingGroupHasALaterRound(t *testing.T) {
	for name, c := range map[string]struct {
		size, fails, syncs, seeds int // MiB; how many copies fail; how many copies and restores there are then
		gone                      bool
		stops                     error
	}{
		"64 MiB once":        {64, 1, 2, 1, false, nil},
		"64 MiB twice":       {64, 9, 2, 1, false, r2transport.ErrNoRoom}, // there is no third
		"a file isn't there": {0, 0, 2, 2, true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			p, cp := copied(t)
			h := halt(t, p)
			h.commit(t)
			r := h.restart("new")
			bound := r.Bound
			r.Bound = func(v *store.View, w ...store.Size) (r2transport.Room, error) {
				b, err := bound(v, w...)
				b.Bytes += int64(c.size) * mib
				return b, err
			}
			before, asked := cp.syncs, 0
			cp.before = func() error {
				if asked++; asked > c.fails {
					return nil
				}
				ended, err := h.Meter.Charge(LitestreamClient, r2transport.Request{Method: "PUT", Key: "db/1/x", Body: make([]byte, c.size*mib)})
				if err == nil {
					ended(r2transport.Record{Status: 503})
					err = errors.New("away")
				}
				return err
			}
			h.s3.Answer = func(q *http.Request) int {
				if c.gone && q.Method == "GET" && strings.Contains(q.URL.Path, "/0000/") {
					c.gone = false
					return 404
				}
				return 0
			}
			f, v, err := r.Claim(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if r.lane, err = New(t.Context(), r.db, f, query.New(v), map[string]Type{"project.change": {}, RenewType: {}}, 7, r.dir, r.Grants); err != nil {
				t.Fatal(err)
			}
			var stopped error
			r.lane.Replaced, r.lane.OnStop = f.Replaced, func(err error) { stopped = err }
			r.lane.resume(r.pending, nil, nil)
			for r.lane.Retry(t.Context()) != nil && stopped == nil {
			}
			if !errors.Is(stopped, c.stops) || (stopped == nil) != (h.record(t).Sequence == 2) || len(cp.seeds) != c.seeds || cp.syncs-before != c.syncs {
				t.Errorf("stopped by %v at %d, after %d copies and %d restores", stopped, h.record(t).Sequence, cp.syncs-before, len(cp.seeds))
			}
		})
	}
}

// PriFly and Litestream both stop, and Litestream's first file then holds the whole local database (V10d).
func TestARestartComparesTheWholeDatabase(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		for _, pending := range []int{0, 2} {
			t.Run(fmt.Sprint(damaged, pending), func(t *testing.T) {
				p, l := withLitestream(t, "")
				h := halt(t, p)
				for range pending {
					h.commit(t)
				}
				path := filepath.Join(h.dir, "factory.db")
				if err := errors.Join(l.Stop(), h.db.Close()); err != nil {
					t.Fatal(err)
				}
				if damaged {
					rot(t, p)
				}
				db, err := store.Open(t.Context(), path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				h.db, h.Prover.Local = db, db
				l = litestream(t, p, "")
				h.Prover.Replica = l
				r := h.restart("new")
				a := &Auditor{Replica: l, Transport: h.via, Meter: h.Meter, Lineage: "db/1/", Dir: t.TempDir(), Published: func() (uint64, string, error) { return r.f.Proven() }, news: make(chan struct{})}
				r.Reread, h.Prover.Restored = a.Reread, a.Restored
				before := h.record(t).Sequence
				err = r.finish(t.Context())
				at := h.record(t).Sequence
				if !damaged && (err != nil || at != before+int64(pending)+1 || a.Hold() != nil) || damaged && (!errors.Is(err, replica.ErrMismatch) || at != before || !errors.Is(a.Hold(), replica.ErrMismatch)) {
					t.Errorf("%v, from %d to %d, held by %v", err, before, at, a.Hold())
				}
				if after, err := db.After(t.Context(), before); damaged && (err != nil || len(after) != pending) {
					t.Errorf("%d commands are saved, %v", len(after), err) // the renewal is not among them
				}
				if damaged { // what was published before can still be built again from every file (#463)
					published, recorded, err := r.f.Proven()
					reader := r2transport.New(r2transport.Transport{Storage: h.via.Storage, Bucket: "b", Region: "auto", Clients: map[string]r2transport.Client{AuditClient: {Prefix: "db/1/"}},
						Charge: func(string, r2transport.Request) (func(r2transport.Record), error) {
							return func(r2transport.Record) {}, nil
						}, Done: func(r2transport.Record) {}}, &http.Transport{})
					im := replica.Image{Path: filepath.Join(t.TempDir(), "rebuilt.db")}
					if err := errors.Join(err, im.Follow(t.Context(), reader.For(AuditClient), "db/1/", published)); err != nil || im.SHA256 != recorded {
						t.Errorf("rebuilt: %v, %s is not %s", err, im.SHA256, recorded)
					}
				}
			})
		}
	}
}
