package attention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx = context.Background()

// port has a ticket for everyone, and publishes unless it is down.
type port struct{ down atomic.Bool }

func (*port) Take(ctx context.Context, v *store.View, writes store.Size, had *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error) {
	return (*attempttest.Port)(nil).Take(ctx, v, writes, had)
}
func (*port) Give(*r2transport.Ticket) {}
func (p *port) Publish(context.Context, publication.Group, *r2transport.Ticket) error {
	if p.down.Load() {
		return errors.New("the storage fails")
	}
	return nil
}

type rig struct {
	*Desk
	db        *store.DB
	port      *port
	published *query.Snapshot
	dir       string
	now       time.Time
	commands  int
	event     string // the types of the last released command and of its event
}

var start = time.Date(2026, 12, 29, 1, 0, 0, 1, time.UTC)

func begin(t *testing.T) *rig {
	t.Helper()
	r := &rig{dir: t.TempDir(), port: &port{}, now: start}
	path := filepath.Join(r.dir, "factory.db")
	if err := store.Create(ctx, path, tid("fac", 1), "v-test", time.Now); err != nil {
		t.Fatal(err)
	}
	r.open(t)
	return r
}

// open opens the desk on what the database holds, of which nothing newer than its first copy is published.
func (r *rig) open(t *testing.T) {
	t.Helper()
	db, err := store.Open(ctx, filepath.Join(r.dir, "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if r.db = db; r.published == nil {
		seed := filepath.Join(r.dir, "seed")
		err = db.Copy(ctx, seed)
		v, e := store.OpenView(ctx, seed)
		if err = errors.Join(err, e); err != nil {
			t.Fatal(err)
		}
		r.published = query.New(v)
	}
	lane, err := publication.New(ctx, db, r.port, r.published, Types(), 7, r.dir, r.port)
	if err != nil {
		t.Fatal(err)
	}
	r.Desk = &Desk{Lane: lane, Now: func() time.Time { return r.now.In(time.FixedZone("", 3600)) }}
}

// next is a new command.
func (r *rig) next() store.Command {
	r.commands++
	return store.Command{ID: tid("cmd", r.commands), Actor: tid("act", 1), Correlation: "test"}
}

// item is what readers see of the item that a command released.
func (r *rig) item(t *testing.T, a publication.Answer, err error) (i Item) {
	t.Helper()
	if err != nil || a.Disposition != publication.Released || len(a.Changed) != 2 {
		t.Fatalf("%+v %v", a, err)
	}
	if err := r.published.Read(func(v *store.View) error {
		var event struct {
			Type    string `json:"event_type"`
			Command string `json:"command_type"`
			Version int    `json:"command_type_version"`
		}
		b, _, err := v.Record(ctx, a.Changed[0].ID)
		e, _, wrong := v.Record(ctx, a.Changed[1].ID)
		s, _, gone := v.Result(ctx, a.Command)
		err = errors.Join(err, wrong, gone, json.Unmarshal(b, &i), json.Unmarshal(e, &event), json.Unmarshal(s.Result, &event))
		r.event = fmt.Sprint(event.Command, event.Version, " ", event.Type)
		return err
	}); err != nil || i.Revision != a.Changed[0].Revision {
		t.Fatalf("%+v %v", i, err)
	}
	return i
}

// refused checks that a command got the error, and that nothing of it was saved.
func (r *rig) refused(t *testing.T, want string) func(publication.Answer, error) {
	t.Helper()
	before, _ := r.db.After(ctx, 0)
	return func(a publication.Answer, err error) {
		t.Helper()
		if after, _ := r.db.After(ctx, 0); err == nil || !strings.Contains(err.Error(), want) || len(after) != len(before) || a.Disposition != "" {
			t.Errorf("%+v %v, want %s", a, err, want)
		}
	}
}

func problem(condition string) Problem {
	return Problem{Condition: condition, Scope: []Ref{{Kind: "actor", ID: tid("act", 9)}}, Urgency: "REVIEW_WHEN_CONVENIENT", NextAction: "Decide.", Answer: "NEEDED"}
}

func TestEachSourceRaisesOneItem(t *testing.T) {
	r := begin(t)
	for name, fact := range map[string]string{"factory_check": "found", "worker_result": "words", "owner_gate": "decision"} {
		p, facts := problem(name), map[string]string{fact: "a \"b\""}
		f, by, parts, _ := write(name, facts, seen)
		a, err := r.Raise(ctx, r.next(), name, facts, seen, p)
		i := r.item(t, a, err)
		equal(t, r.event, "attention.raise1 attention_item.raised")
		equal(t, i, Item{Kind: "attention_item", SchemaVersion: 1, ID: i.ID, Revision: 1, Source: f.source, Author: by, Scope: p.Scope, Urgency: p.Urgency, Condition: name,
			FirstRaisedAt: start, NextAction: p.NextAction, State: "OPEN", Answer: "NEEDED", Parts: parts})
	}
}

func TestAConditionHasOneOpenItem(t *testing.T) {
	r := begin(t)
	raise := func(n int) Item {
		p := problem("c")
		p.Urgency, p.NextAction, p.Scope[0].ID = "BLOCKING", fmt.Sprint(n), tid("act", n)
		a, err := r.Raise(ctx, r.next(), "factory_check", map[string]string{"found": fmt.Sprint(n)}, seen, p)
		return r.item(t, a, err)
	}
	first := raise(1)
	for n := 2; n <= 5; n++ {
		r.now = r.now.Add(time.Hour)
		i, want := raise(n), first
		want.Revision, want.NextAction, want.Scope = int64(n), fmt.Sprint(n), []Ref{{Kind: "actor", ID: tid("act", n)}}
		want.Parts = Parts{"what_happened": {Author: first.Author, Facts: fmt.Sprint("PriFly's own checks found this: ", n), Evidence: seen}}
		equal(t, i, want)
		equal(t, r.event, "attention.raise1 attention_item.updated")
	}
	r.refused(t, ErrSource.Error())(r.Raise(ctx, r.next(), "worker_result", map[string]string{"words": "w"}, nil, problem("c")))
	r.refused(t, ErrNoItem.Error())(r.Close(ctx, r.next(), "another", "it ended"))
	r.refused(t, ErrBlank.Error())(r.Close(ctx, r.next(), "c", " "))
	last, end := raise(6), r.next()
	r.now = r.now.Add(time.Hour)
	a, err := r.Close(ctx, end, "c", "it ended")
	last.Revision, last.State, last.Closed = 7, "CLOSED", &Closed{r.now, "it ended"}
	equal(t, r.item(t, a, err), last)
	equal(t, r.event, "attention.close1 attention_item.closed")
	r.refused(t, ErrNoItem.Error())(r.Close(ctx, r.next(), "c", "it ended"))
	for _, c := range [][2]string{{"another", "it ended"}, {"c", "another"}} {
		r.refused(t, publication.ErrConflict.Error())(r.Close(ctx, end, c[0], c[1]))
	}
	again := raise(7)
	if again.ID == first.ID || again.Revision != 1 || !again.FirstRaisedAt.Equal(r.now) || again.Closed != nil {
		t.Errorf("raised after it closed: %+v", again)
	}
	equal(t, raise(8).ID, again.ID)
}

func TestConditionsThatLookAlikeAreDifferent(t *testing.T) {
	r, ids := begin(t), map[string]string{}
	for n, condition := range []string{"check a", "Check a", "check b", "check a ", "check", "%", "check _", "c%"} {
		a, err := r.Raise(ctx, r.next(), "factory_check", map[string]string{"found": "f"}, nil, problem(condition))
		i := r.item(t, a, err)
		if ids[i.ID] = condition; i.Revision != 1 || i.Condition != condition || len(ids) != n+1 {
			t.Errorf("%q got the item of another: %+v", condition, i)
		}
	}
	for id, condition := range ids {
		a, err := r.Close(ctx, r.next(), condition, "it ended")
		equal(t, r.item(t, a, err).ID, id)
	}
}

// A command that is sent again after an update of PriFly gets its answer, in whatever words its template is by then.
func TestTheSameCommandGetsItsAnswerAfterItsTemplateChanged(t *testing.T) {
	r, c, was := begin(t), store.Command{ID: tid("cmd", 99), Actor: tid("act", 1), Correlation: "test"}, templates["factory_check"]
	defer func() { templates["factory_check"] = was }()
	send := func() (publication.Answer, error) {
		return r.Raise(ctx, c, "factory_check", map[string]string{"found": "f"}, seen, problem("c"))
	}
	first, err := send()
	i := r.item(t, first, err)
	templates["factory_check"] = fixed{version: 2, source: was.source, parts: map[string]string{"what_happened": "{{.found}} {{.more}}"}}
	a, err := send()
	equal(t, []any{a, err}, []any{first, nil})
	equal(t, r.item(t, a, err), i)
}

func TestNothingIsReportedBeforeItIsPublished(t *testing.T) {
	r := begin(t)
	r.port.down.Store(true)
	c, facts := r.next(), map[string]string{"decision": "d"}
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if a, err := r.Raise(short, c, "owner_gate", facts, nil, problem("c")); err != nil || a.Disposition != publication.Unresolved || a.Changed != nil {
		t.Fatalf("not published: %+v %v", a, err)
	}
	if saved, err := r.db.After(ctx, 0); err != nil || len(saved) != 1 {
		t.Fatalf("%v %v", saved, err)
	}
	r.db.Close() // as after a restart
	r.port = &port{}
	r.open(t)
	if err := r.Lane.Retry(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := r.Raise(ctx, c, "owner_gate", facts, nil, problem("c"))
	first := r.item(t, a, err)
	a, err = r.Raise(ctx, r.next(), "owner_gate", facts, nil, problem("c"))
	if i := r.item(t, a, err); i.ID != first.ID || i.Revision != 2 {
		t.Errorf("two items after a restart: %+v", i)
	}
	type sent struct {
		c        store.Command
		name     string
		facts    map[string]string
		evidence []Ref
		p        Problem
	}
	for _, change := range []func(*sent){func(s *sent) { s.name = "worker_result" }, func(s *sent) { s.facts = map[string]string{"decision": "e"} }, func(s *sent) { s.evidence = seen },
		func(s *sent) { s.p.NextAction = "e" }, func(s *sent) { s.c.Actor = tid("act", 9) }, func(s *sent) { s.c.Target = &store.Ref{Kind: "attention_item", ID: first.ID, Revision: 1} }} {
		s := sent{c, "owner_gate", facts, nil, problem("c")}
		change(&s)
		r.refused(t, publication.ErrConflict.Error())(r.Raise(ctx, s.c, s.name, s.facts, s.evidence, s.p))
	}
}

func TestEachTypeNeedsAllPublished(t *testing.T) {
	all := []string{RaiseType, CloseType, NotClearType, RewordType}
	equal(t, Types(), map[string]publication.Type{RaiseType: {Needs: all, Control: true}, CloseType: {Needs: all, Control: true}, NotClearType: {Needs: all, Control: true}, RewordType: {Needs: all, Control: true}})
}

func TestARefusedProblemSavesNothing(t *testing.T) {
	r, facts, p := begin(t), map[string]string{"found": "f"}, problem("c")
	r.refused(t, "no template")(r.Raise(ctx, r.next(), "x", facts, nil, p))
	r.refused(t, ErrBlank.Error())(r.Raise(ctx, r.next(), "factory_check", facts, nil, problem(" ")))
	r.refused(t, store.ErrReference.Error())(r.Raise(ctx, r.next(), "factory_check", facts, []Ref{{"work_item", tid("wi", 1), 1}}, p))
}
