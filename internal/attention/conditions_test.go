package attention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/store"
)

func (r *rig) items(t *testing.T, state string) (all []Item) {
	t.Helper()
	if err := r.published.Read(func(v *store.View) error {
		raw, err := v.List(ctx, "attention_item", state, "", 100)
		for _, b := range raw {
			var i Item
			err = errors.Join(err, json.Unmarshal(b, &i))
			all = append(all, i)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return all
}

// The parts of the program know no more of it than this.
var _ interface {
	Raise(ctx context.Context, condition, facts string) error
	Open(ctx context.Context) ([]string, error)
	End(ctx context.Context, condition string) error
} = &Conditions{}

func TestWhatPriFlyFindsIsToldOnceForEachCondition(t *testing.T) {
	r := begin(t)
	c := &Conditions{Desk: r.Desk, Published: r.published, Actor: tid("act", 1)}
	own := Ref{Kind: "actor", ID: c.Actor}
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	one := func(facts string, revision int64, about Ref) Item {
		t.Helper()
		open := r.items(t, "OPEN")
		if len(open) != 1 || open[0].Revision != revision || !strings.HasSuffix(open[0].Parts["what_happened"].Facts, facts) || !reflect.DeepEqual(open[0].Scope, []Ref{about}) || open[0].NextAction == "" {
			t.Fatalf("%+v", open)
		}
		return open[0]
	}
	do(c.End(ctx, "sign-in of a")) // nothing is open
	do(c.Raise(ctx, "sign-in of a", "it is refused"))
	do(c.Raise(ctx, "sign-in of a", "it is refused"))
	first := one("it is refused", 1, own)
	do(c.Raise(ctx, "sign-in of a", "it has ended"))
	one("it has ended", 2, own)

	c = &Conditions{Desk: c.Desk, Published: c.Published, Actor: c.Actor} // PriFly starts again
	do(c.Raise(ctx, "sign-in of a", "it has ended"))
	do(c.Raise(ctx, "sign-in of a", "it has ended"))
	if i := one("it has ended", 3, own); i.ID != first.ID {
		t.Errorf("another item: %s", i.ID)
	}

	a, err := r.Raise(ctx, r.next(), "worker_result", map[string]string{"words": "x"}, seen, problem("sign-in of b"))
	r.item(t, a, err)
	if open, err := c.Open(ctx); err != nil || !reflect.DeepEqual(open, []string{"sign-in of a"}) {
		t.Errorf("%q %v", open, err)
	}
	do(c.End(ctx, "sign-in of a"))
	do(c.End(ctx, "sign-in of a"))
	if open, err := c.Open(ctx); err != nil || open != nil {
		t.Errorf("%q %v", open, err)
	}
	if closed := r.items(t, "CLOSED"); len(closed) != 1 || closed[0].Closed.Reason == "" {
		t.Errorf("%+v", closed)
	}
	do(c.Raise(ctx, "sign-in of a", "it has ended")) // it is so again
	if len(r.items(t, "OPEN")) != 2 {
		t.Error("it isn't told again")
	}

	do(c.Raise(ctx, "update of "+first.ID, "x"))
	if open := r.items(t, "OPEN"); !slices.ContainsFunc(open, func(i Item) bool { return i.Scope[0] == Ref{Kind: "attention_item", ID: first.ID} }) {
		t.Errorf("%+v", open)
	}

	// A Worker's item isn't PriFly's to close, and one that somebody else closed is told again.
	do(c.End(ctx, "sign-in of b"))
	before := len(r.items(t, "OPEN"))
	if before != 3 {
		t.Errorf("%d are open", before)
	}
	a, err = r.Close(ctx, r.next(), "sign-in of a", "I saw it")
	r.item(t, a, err)
	do(c.Raise(ctx, "sign-in of a", "it has ended"))
	if n := len(r.items(t, "OPEN")); n != before {
		t.Errorf("%d are open, not %d", n, before)
	}
	for _, f := range []func(context.Context, string) error{c.End, func(ctx context.Context, s string) error { return c.Raise(ctx, s, "x") }} {
		if err := f(ctx, " "); !errors.Is(err, ErrBlank) {
			t.Errorf("a condition without a name: %v", err)
		}
	}

	// While one waits for the storage, another with nothing to do goes on, and none waits longer than it may.
	r.port.down.Store(true)
	long, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	waits := make(chan error, 1)
	go func() { waits <- c.Raise(long, "sign-in of c", "x") }()
	for taken := false; !taken; time.Sleep(time.Millisecond) {
		c.mu.Lock()
		taken = c.each["sign-in of c"] != nil && len(c.each["sign-in of c"].turn) == 1
		c.mu.Unlock()
	}
	do(c.Raise(ctx, "sign-in of a", "it has ended"))
	short, end := context.WithTimeout(ctx, 100*time.Millisecond)
	defer end()
	if err := c.End(short, "sign-in of c"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("it had its turn, or waited too long: %v", err)
	}
	if long.Err() != nil {
		t.Error("one held up the others")
	}
	stop()
	if err := <-waits; err == nil || c.each["sign-in of c"].known {
		t.Errorf("it counts as told, and isn't published: %v", err)
	}
}

// What is sent in an outage has no known outcome, and is published after it. So nothing that was told before counts then.
func TestFactsThatComeBackAfterAnOutage(t *testing.T) {
	r := begin(t)
	c := &Conditions{Desk: r.Desk, Published: r.published, Actor: tid("act", 1)}
	outage := func(all ...func(context.Context) error) {
		t.Helper()
		r.port.down.Store(true)
		for _, send := range all {
			short, end := context.WithTimeout(ctx, 100*time.Millisecond)
			if err := send(short); err == nil {
				t.Error("it counts as done, and isn't published")
			}
			end()
		}
		r.port.down.Store(false)
		if err := r.Lane.Retry(ctx); err != nil {
			t.Fatal(err)
		}
	}
	one := func() {
		t.Helper()
		if err := c.Raise(ctx, "sign-in of a", "one"); err != nil {
			t.Fatal(err)
		}
		if open := r.items(t, "OPEN"); len(open) != 1 || !strings.HasSuffix(open[0].Parts["what_happened"].Facts, ": one") {
			t.Errorf("%+v", open)
		}
	}
	one()
	outage(func(ctx context.Context) error { return c.Raise(ctx, "sign-in of a", "two") })
	one()
	outage(func(ctx context.Context) error { return c.End(ctx, "sign-in of a") },
		func(ctx context.Context) error { return c.Raise(ctx, "sign-in of a", "one") })
	one()
}

func TestWhatWaitsForTheOwnerAsks(t *testing.T) {
	r := begin(t)
	c := &Conditions{Desk: r.Desk, Published: r.published, Actor: tid("act", 1), Kinds: []Kind{{Begins: "sign-in of ", Settles: true}, {Begins: "limit of ", Template: "owner_test"}}}
	templates["owner_test"] = fixed{1, "FACTORY_CHECK", map[string]string{"needed": "More, or an end.", "what_happened": "{{.found}}"}}
	defer delete(templates, "owner_test")
	for condition, want := range map[string]struct {
		answer  string
		missing string
	}{"sign-in of a": {"NONE", "why_it_matters"}, "limit of a": {"NEEDED", "background why_it_matters options cost"},
		"a limit, not a sign-in of a": {"NEEDED", "needed background why_it_matters options cost"}, "nobody named this": {"NEEDED", "needed background why_it_matters options cost"}} {
		if err := c.Raise(ctx, condition, "x"); err != nil {
			t.Fatal(err)
		}
		open := r.items(t, "OPEN")
		i := open[slices.IndexFunc(open, func(i Item) bool { return i.Condition == condition })]
		if i.Answer != want.answer || strings.Join(i.Missing(), " ") != want.missing {
			t.Errorf("%s: %+v", condition, i)
		}
	}
	like := r.items(t, "OPEN")[0]
	all := c.command("many")
	all.Type, all.TypeVersion, all.RequestDigest = RaiseType, 1, strings.Repeat("0", 64)
	if err := published(r.Lane.Submit(ctx, all, func(*store.View) (w store.Write, err error) {
		for n := range 100 { // more than one look at the store lists
			i := like
			i.ID, i.Condition, i.Revision = newID("atn"), fmt.Sprint("sign-in of ", n), 1
			rec, e := i.record()
			err = errors.Join(err, e)
			w.Records = append(w.Records, rec)
			w.Events = append(w.Events, store.Event{ID: newID("evt"), Type: "attention_item.raised", TypeVersion: 1, Subject: store.Ref{Kind: i.Kind, ID: i.ID, Revision: 1}})
		}
		return w, err
	})); err != nil {
		t.Fatal(err)
	}
	if open, err := c.Open(ctx); err != nil || len(open) != 104 {
		t.Errorf("%d are open: %v", len(open), err)
	}
	c.Published = unread{}
	if err := errors.Join(c.End(ctx, "sign-in of a"), c.Raise(ctx, "sign-in of b", "y")); strings.Count(fmt.Sprint(err), errUnread.Error()) != 2 {
		t.Errorf("told without knowing what is open: %v", err)
	}
	c.Published = r.published // and each gave its turn back
	if err := errors.Join(c.End(ctx, "sign-in of a"), c.Raise(ctx, "sign-in of b", "y")); err != nil {
		t.Error(err)
	}
}

var errUnread = errors.New("the store can't be read")

type unread struct{}

func (unread) Read(func(*store.View) error) error { return errUnread }
