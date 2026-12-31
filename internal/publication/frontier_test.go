package publication

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
)

// one is a storage that holds the coordination record, and proves every group. do is what happens to the next requests,
// "" or "ok" after its end: a status, or "lost", which is applied and not answered.
type one struct {
	body     []byte
	tag      int
	do       []string
	sent     []string // with the account that was charged
	at       []time.Time
	proofs   int
	discards int
	paid     *r2transport.Account // for the last proof
	restores *r2transport.Account // for a restore in it
	fails    error
	image    string
	t        *r2transport.Ticket
}

func (o *one) on(a *r2transport.Account) storage.Transport { return charged{o, a} }

type charged struct {
	*one
	a *r2transport.Account
}

func (charged) Place(context.Context) (func(), error) { return func() {}, nil }

func (c charged) Send(_ context.Context, r storage.Request) (storage.Answer, error) {
	do, what := "ok", "read"
	if len(c.do) > 0 {
		do, c.one.do = c.do[0], c.do[1:]
	}
	if r.Create || r.On != "" {
		what = "write"
		c.one.at = append(c.at, time.Now())
	}
	if c.t != nil && c.a == c.t.Retry {
		what += "-later"
	}
	c.one.sent = append(c.sent, what)
	a := storage.Answer{Status: 200, Tag: fmt.Sprint(c.tag), Body: c.body}
	switch write := r.Create || r.On != ""; {
	case write && (r.Create && c.tag > 0 || r.On != "" && r.On != fmt.Sprint(c.tag)):
		a = storage.Answer{Status: 412}
	case write && r.MediaType != "application/json":
		a = storage.Answer{Status: 415}
	case write && (do == "ok" || do == "lost" || do == "untagged"):
		c.one.body, c.one.tag = r.Body, c.tag+1
		a = storage.Answer{Status: 200, Tag: fmt.Sprint(c.tag)}
	case !write && c.tag == 0:
		a = storage.Answer{Status: 404}
	}
	switch do {
	case "ok":
		return a, nil
	case "untagged":
		a.Tag = ""
		return a, nil
	case "lost":
		return storage.Answer{Err: errors.New("closed")}, nil
	}
	return storage.Answer{Status: map[string]int{"503": 503, "403": 403}[do]}, nil
}

func (o *one) Prove(_ context.Context, g Group, a, restores *r2transport.Account) (*Receipt, error) {
	if o.proofs, o.paid, o.restores = o.proofs+1, a, restores; o.fails != nil {
		return &Receipt{}, o.fails
	}
	r := &Receipt{Kind: "INCREMENTAL", Lineage: "l", TXID: fmt.Sprintf("%016x", 100+g.Last), First: g.First, Last: g.Last, Image: digest(o.image + fmt.Sprint(g.Last)), Tools: Tools{digest("a"), digest("b"), "r v1"}}
	for _, c := range g.Commands {
		r.Members = append(r.Members, Member{c, digest(c)})
	}
	return r, nil
}

func (o *one) Discard() { o.discards++ }

func (o *one) record(t *testing.T) *Coordination {
	t.Helper()
	c, err := decodeCoordination(o.body)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func frontier(t *testing.T, o *one) *Frontier {
	t.Helper()
	if o.tag == 0 {
		if err := Begin(t.Context(), o.on(nil), "coordination.json", begun()); err != nil {
			t.Fatal(err)
		}
	}
	f, err := OpenFrontier(t.Context(), "coordination.json", 7, o, o.on, nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.t == nil {
		o.t = &r2transport.Ticket{First: &r2transport.Account{}, Retry: &r2transport.Account{}}
	}
	o.sent, o.at = nil, nil
	return f
}

func members(first, last int64) Group {
	g := Group{First: first, Last: last}
	for n := first; n <= last; n++ {
		g.Commands = append(g.Commands, tid("cmd", int(n)))
	}
	return g
}

func TestAGroupIsPublishedByOneUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		f, began := frontier(t, o), time.Now()
		last := o.record(t)
		for i, g := range []Group{members(5, 5), members(6, 8), members(9, 9)} {
			if err := f.Publish(t.Context(), g, o.t); err != nil {
				t.Fatal(err)
			}
			c := o.record(t)
			if c.Sequence != g.Last || c.TXID != c.Receipt.TXID || c.Receipt.First != g.First || len(c.Receipt.Members) != len(g.Commands) || c.Replaces == nil || *c.Replaces != last.Update || c.Update == last.Update || c.Generation != 7 {
				t.Fatalf("%+v", c)
			}
			if now := f.Now(); now.Update != c.Update || o.proofs != i+1 || o.paid != o.t.First {
				t.Errorf("now %+v, %d proofs", now, o.proofs)
			}
			last = c
		}
		// The first update of a process looks before it sends, because an earlier process may have sent one.
		if got := strings.Join(o.sent, " "); got != "read write write write" {
			t.Errorf("sent %s", got)
		}
		if o.at[0].Sub(began) < samePace {
			t.Errorf("the first came %s after the start", o.at[0].Sub(began)) // an earlier process may have just written
		}
		for i := range o.at[1:] {
			if o.at[i+1].Sub(o.at[i]) < samePace {
				t.Errorf("update %d came %s after the one before", i+1, o.at[i+1].Sub(o.at[i]))
			}
		}
		for _, other := range []int64{6, 8} {
			if _, err := OpenFrontier(t.Context(), "", other, o, o.on, nil); !errors.Is(err, ErrStopped) {
				t.Errorf("generation %d: %v", other, err)
			}
		}
	})
}

// Each commit stores the receipt that its publication replaces, a refused command's too, and its ticket counts it.
func TestTheNextCommitStoresTheReceipt(t *testing.T) {
	r, o, g := start(t), &one{}, begun().Receipt
	f := frontier(t, o)
	f.now.Sequence = 0 // the database is empty
	l, err := New(t.Context(), r.db, f, r.snap, map[string]Type{"project.change": {}}, 7, r.dir, r.purse)
	if err != nil {
		t.Fatal(err)
	}
	var updates []string
	for i, decide := range []Decide{change(1, 1), reject(2, "STALE_REVISION"), change(3, 2)} {
		c := command(i+1, "project.change", "a")
		w, _ := decide(nil)
		if w.Command = c; l.Replaced != nil {
			w.Receipt, _ = l.Replaced()
		}
		most, err := w.Most()
		if err != nil {
			t.Fatal(err)
		}
		if a, err := l.Submit(t.Context(), c, decide); err != nil || a.Disposition != []Disposition{Released, Rejected, Released}[i] || r.size != most {
			t.Fatalf("%+v, %v, with a ticket for %+v, not %+v", a, err, r.size, most)
		}
		updates, l.Replaced = append(updates, f.Now().Update), f.Replaced
	}
	db, err := sql.Open("sqlite", filepath.Join(r.dir, "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var stored string
	err = db.QueryRow("SELECT group_concat(update_id || ' ' || generation || ' ' || published_sequence || ' ' || application_sequence || ' ' || (body ->> 'image_sha256')) FROM (SELECT * FROM publication_receipt ORDER BY application_sequence)").Scan(&stored)
	if want := updates[0] + " 7 1 2 " + digest("1") + "," + updates[1] + " 7 2 3 " + digest("2"); err != nil || stored != want {
		t.Errorf("stored %s, not %s, %v", stored, want, err)
	}
	f.now = &Coordination{Predecessor: &Predecessor{Update: "u", Generation: 3, Sequence: 9, Receipt: g}}
	if p, err := f.Replaced(); err != nil || p.Update != "u" || p.Generation != 3 || p.Sequence != 9 || !strings.Contains(string(p.Body), g.Image) {
		t.Errorf("after a takeover: %+v, %v", p, err)
	}
}

func TestARoundOfThePublicationGoesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		f := frontier(t, o)
		if err := f.Publish(t.Context(), members(5, 5), o.t); err != nil {
			t.Fatal(err)
		}
		g := members(6, 6)
		o.fails = errors.New("away")
		for _, pays := range []*r2transport.Account{o.t.First, o.t.Retry, o.t.Retry} {
			if err := f.Publish(t.Context(), g, o.t); !errors.Is(err, o.fails) || o.paid != pays || o.restores != o.t.First { // a restore has the first room in every round
				t.Fatalf("%v; the retry part paid: %t", err, o.paid == o.t.Retry)
			}
		}
		o.fails, o.proofs, o.paid, o.sent, o.at = nil, 0, nil, nil, nil
		o.do = strings.Fields("503 503 503 503 503 503 503 503 503 503 ok 503 503 ok lost 503")
		var errs []error
		for range 9 { // the first round, one whose reads fail, one whose send fails, one that sends and hears nothing, and one that sees it
			err := f.Publish(t.Context(), g, o.t)
			if errs = append(errs, err); err == nil {
				break
			}
			if !errors.Is(err, storage.ErrRanOut) || f.Now().Sequence != 5 {
				t.Fatalf("%v, at %d", err, f.Now().Sequence)
			}
			sent := len(o.sent)
			for _, other := range []Group{members(6, 7), members(5, 6), {6, 6, []string{tid("cmd", 9)}}, {6, 7, g.Commands}} {
				if err := f.Publish(t.Context(), other, o.t); err == nil || len(o.sent) != sent {
					t.Fatalf("another group meanwhile: %v", err)
				}
			}
		}
		if f.Now().Sequence != 6 || o.record(t).Update != f.Now().Update || o.proofs != 1 || o.paid != o.t.Retry || errs[len(errs)-1] != nil {
			t.Errorf("%d proofs, %v", o.proofs, errs)
		}
		if got := strings.Join(o.sent, " "); got != "write read read read read"+strings.Repeat(" read-later", 6)+" write-later read-later read-later write-later read-later read-later" {
			t.Errorf("sent %s", got)
		} else if gap := o.at[2].Sub(o.at[1]); gap < samePace {
			t.Errorf("a round sent %s after the failed one before it", gap)
		}
		if err := f.Publish(t.Context(), members(9, 9), o.t); err == nil {
			t.Error("a group with a gap before it was published")
		}
		gone, stop := context.WithCancel(t.Context())
		stop()
		o.sent = nil
		if before := time.Now(); !errors.Is(f.Publish(gone, members(7, 7), o.t), context.Canceled) || time.Since(before) != 0 || len(o.sent) != 0 {
			t.Errorf("a caller who gave up waits, or sent %v", o.sent)
		}
		o.do = []string{"403"} // a key that is refused is no stop
		if err := f.Publish(t.Context(), members(7, 7), o.t); !errors.Is(err, storage.ErrFinal) {
			t.Error(err)
		}
		if err := f.Publish(t.Context(), members(7, 7), o.t); err != nil || o.proofs != 2 {
			t.Errorf("the next one after that: %d proofs, %v", o.proofs, err)
		}
	})
}

func TestAnAnswerWithoutATagIsReadAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := &one{}
		f := frontier(t, o)
		o.do = strings.Fields("ok untagged 503")
		if err := f.Publish(t.Context(), members(5, 5), o.t); !errors.Is(err, storage.ErrRanOut) {
			t.Fatal(err)
		}
		for _, g := range []Group{members(5, 5), members(6, 6)} {
			if err := f.Publish(t.Context(), g, o.t); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// V03l: another record is in place, and this generation's update may be part of its history.
func TestAnotherRecordStopsThisGeneration(t *testing.T) {
	for way, answers := range map[string]string{"applied": "lost 503 503 503 503", "not applied": "503 503 503 503 503", "a lost race": ""} { // to the update, and to each look at it
		t.Run(way, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o := &one{}
				f := frontier(t, o)
				if err := f.Publish(t.Context(), members(5, 5), o.t); err != nil {
					t.Fatal(err)
				}
				g, before := members(6, 6), f.Now()
				take := func() { // a successor puts its own record in place
					c := *o.record(t)
					c.Predecessor = &Predecessor{c.Update, c.Generation, c.Sequence, c.TXID, c.Lineage, c.Prefix, c.Receipt}
					c.Generation, c.Lifecycle, c.Receipt, c.Replaces, c.Update = 8, "INITIALIZING", nil, &c.Update, tid("upd", 9)
					b, err := c.encode()
					if err != nil {
						t.Fatal(err)
					}
					o.body, o.tag = b, o.tag+1
				}
				if answers == "" {
					take()
				}
				o.do = strings.Fields(answers)
				err := f.Publish(t.Context(), g, o.t)
				if answers != "" {
					if !errors.Is(err, storage.ErrRanOut) {
						t.Fatal(err)
					}
					take()
					err = f.Publish(t.Context(), g, o.t)
				}
				o.do = []string{"403"} // a key that is refused settles nothing
				if refused := f.Publish(t.Context(), g, o.t); !errors.Is(refused, storage.ErrFinal) || errors.Is(refused, ErrStopped) {
					t.Fatal(refused)
				}
				o.do = strings.Fields("503 503 503 503") // no read of the other record works in the next round
				if unread := f.Publish(t.Context(), g, o.t); errors.Is(err, ErrStopped) || !errors.Is(unread, storage.ErrRanOut) || !strings.HasSuffix(strings.Join(o.sent, " "), " read-later") {
					t.Fatalf("%v, and then %v", err, unread)
				}
				if err := f.Publish(t.Context(), g, o.t); !errors.Is(err, ErrStopped) {
					t.Fatal(err)
				}
				o.sent = nil
				for range 3 { // nothing goes out any more
					if err := f.Publish(t.Context(), g, o.t); !errors.Is(err, ErrStopped) {
						t.Fatal(err)
					}
				}
				if len(o.sent) != 0 || f.Now().Update != before.Update {
					t.Errorf("sent %v", o.sent)
				}
			})
		})
	}
}

func TestAnUpdateOfAnEarlierProcess(t *testing.T) {
	for _, when := range []string{"before the start", "after the start", "at the send", "never"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o := &one{}
				early := frontier(t, o)
				g := members(5, 6)
				arrive := func() {
					o.image = "" // so that its receipt differs
					if err := early.Publish(t.Context(), g, o.t); err != nil {
						t.Fatal(err)
					}
				}
				if when == "before the start" {
					arrive()
				}
				f := frontier(t, o)
				if when == "after the start" {
					arrive()
				}
				o.image = "another position"
				if when == "at the send" {
					o.do = []string{"ok", "503", "503", "503", "503", "503"} // it looked, and its own send came too late
					if err := f.Publish(t.Context(), g, o.t); err == nil {
						t.Fatal("published")
					}
					arrive()
				}
				o.image = "another position"
				err := f.Publish(t.Context(), g, o.t)
				if when == "after the start" || when == "at the send" { // the round after it reads the record
					if !errors.Is(err, storage.ErrOvertaken) {
						t.Fatal(err)
					}
					err = f.Publish(t.Context(), g, o.t)
				}
				if err != nil {
					t.Fatal(err)
				}
				if c := o.record(t); c.Sequence != 6 || c.Update != f.Now().Update || (c.Receipt.Image == digest("6")) != (when != "never") || (o.discards == 1) != (when != "never") {
					t.Errorf("%+v, discarded %d times", c, o.discards)
				}
				if err := f.Publish(t.Context(), members(7, 7), o.t); err != nil {
					t.Error(err)
				}
			})
		})
	}
	for what, there := range map[string]Group{"with other members": members(5, 5), "with another command": {5, 6, []string{tid("cmd", 5), tid("cmd", 9)}}, "of another generation": members(5, 6), "in another form": members(5, 6)} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o := &one{}
				early, f := frontier(t, o), frontier(t, o)
				if what == "of another generation" {
					early.now.Generation = 8
				}
				if err := early.Publish(t.Context(), there, o.t); err != nil {
					t.Fatal(err)
				}
				if what == "in another form" {
					o.body = []byte(`{"schema_version":3}`)
				} else if what == "with another command" { // a process that starts now stops too
					if err := frontier(t, o).Publish(t.Context(), members(5, 6), o.t); !errors.Is(err, ErrStopped) {
						t.Error(err)
					}
				}
				f.Publish(t.Context(), members(5, 6), o.t)
				if err := f.Publish(t.Context(), members(5, 6), o.t); !errors.Is(err, ErrStopped) {
					t.Error(err)
				}
			})
		})
	}
}
