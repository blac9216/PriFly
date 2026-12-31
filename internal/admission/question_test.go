package admission

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/store"
)

// settled settles twice, and checks that the second time changes nothing. It returns the open question about a package.
func (r *releases) settled(t *testing.T, pkg string) attention.Item {
	t.Helper()
	if err := r.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	before, _ := r.db.After(ctx, 0)
	if err := r.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if after, _ := r.db.After(ctx, 0); len(after) != len(before) {
		t.Errorf("%d more commands though nothing changed", len(after)-len(before))
	}
	return r.open(t, question(pkg))
}

func (r *releases) open(t *testing.T, condition string) (i attention.Item) {
	t.Helper()
	if err := r.Releaser.Published.Read(func(v *store.View) (err error) {
		i, err = attention.Open(v.Attention(ctx, condition))
		return err
	}); err != nil && !errors.Is(err, attention.ErrNoItem) {
		t.Fatal(err)
	}
	return i
}

// shown is what the owner is shown of an open question's action.
func (r *releases) shown(t *testing.T, i attention.Item) (a Asked) {
	t.Helper()
	if i.OwnerAction == nil {
		t.Fatalf("nothing can be confirmed: %+v", i)
	}
	if err := r.Releaser.read(ctx, i.OwnerAction.Action.ID, &a); err != nil || a.Digest != i.OwnerAction.Digest {
		t.Fatalf("%+v %v", a, err)
	}
	return a
}

func TestAReadyPackageIsAskedAboutOnce(t *testing.T) {
	r, pkg := ready(t)
	i := r.settled(t, pkg)
	of, by := []attention.Ref{{Kind: "review_package", ID: pkg, Revision: 1}}, attention.Author{Producer: "planner"}
	want := attention.Item{Kind: "attention_item", SchemaVersion: 1, ID: i.ID, Revision: 1, Source: "OWNER_GATE", Author: by, Scope: of, Urgency: "ACTION_REQUIRED", Condition: "to confirm: " + pkg,
		FirstRaisedAt: r.now.UTC(), NextAction: "Confirm the release, or say what should change.", State: "OPEN", Answer: "NEEDED", OwnerAction: i.OwnerAction, Parts: attention.Parts{
			"needed": {Author: by, Text: "n"}, "background": {Author: by, Text: "b"}, "what_happened": {Author: by, Facts: "f", Evidence: of}, "why_it_matters": {Author: by, Text: "w"},
			"options": {Author: by, Offered: []attention.Option{{Option: "go", Consequence: "c"}, {Option: "wait", Consequence: "c"}}, Recommendation: attention.Option{Option: "go", Reason: "r"}},
			"cost":    {Author: by, Options: []attention.Option{{Option: "go", Cost: "c", Undo: "u"}, {Option: "wait", Cost: "c", Undo: "u"}}}}}
	if fmt.Sprint(i) != fmt.Sprint(want) {
		t.Fatalf("%+v\nwant %+v", i, want)
	}
	sent, _ := r.db.After(ctx, 0)
	if err := r.Releaser.Published.Read(func(v *store.View) error {
		b, _, err := v.Record(ctx, sent[len(sent)-1].Command)
		if !strings.Contains(string(b), `"provenance":{"actor":{"id":"`+r.Actor+`"`) {
			t.Errorf("Factory's own command: %s", b)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a := r.shown(t, i)
	if i.OwnerAction.Option != "go" || !strings.Contains(a.Text, "Budget:          8 attempts and 720 Worker minutes\n") || !strings.Contains(a.Text, "Confirm before:  2027-01-05T12:00:00Z\n") {
		t.Error(i.OwnerAction, a.Text)
	}
	// After a week the action is prepared anew, in the same item.
	r.now = r.now.Add(standing)
	refuses(t, r.confirm(t, a).Answer, "ended at")
	later := r.settled(t, pkg)
	if later.ID != i.ID || later.Revision != 2 || later.OwnerAction.Action == i.OwnerAction.Action {
		t.Errorf("%+v", later)
	}
	// Another budget is another action, and the question then asks for that one alone.
	a = r.shown(t, later)
	other := r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})
	refuses(t, r.confirm(t, a).Answer, "open question doesn't ask for \""+a.Action)
	if i := r.settled(t, pkg); i.ID != later.ID || i.OwnerAction.Action.ID != other.Action {
		t.Errorf("%+v", i)
	}
	if c := r.confirm(t, other); c.Release == "" {
		t.Fatal(why(c.Answer))
	}
	for range 2 { // the confirmation closed it, and it isn't asked again
		if i := r.open(t, question(pkg)); i.ID != "" {
			t.Errorf("%+v", i)
		}
		r.settled(t, pkg)
	}
	if i := r.published(t, later.ID); i["state"] != "CLOSED" || at(i, "closed", "reason") != "Nothing is asked any more: the package was released" {
		t.Error(i)
	}
	// To change the budget is the owner's own wish, so its question stands until it ends.
	a = r.ask(t, Ask{pkg, execution, Budget{20, 900}, r.list(t)[0].ID})
	if err := r.end(ctx, question(pkg), "r"); err != nil {
		t.Fatal(err)
	}
	refuses(t, r.confirm(t, a).Answer, "open question doesn't ask for") // none is open
	r.ask(t, Ask{pkg, execution, Budget{20, 900}, r.list(t)[0].ID})
	r.now = r.now.Add(askedFor)
	if i := r.settled(t, pkg); i.ID != "" {
		t.Errorf("%+v", i)
	}
}

func TestWhatIsProposed(t *testing.T) {
	r, pkg := ready(t)
	r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}))
	next := r.also(t, 2, "rpk3", execution).Package
	early := r.also(t, 3, "rpk4", "ARCHITECTURE").Package
	for of, want := range map[string]string{next: "10 attempts and 900 Worker minutes\n", early: "8 attempts and 720 Worker minutes\n"} {
		if i := r.settled(t, of); !strings.Contains(r.shown(t, i).Text, "Budget:          "+want) {
			t.Error(r.shown(t, i).Text)
		}
	}
	r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{15, 900}, r.list(t)[0].ID}))
	if i := r.settled(t, next); !strings.Contains(r.shown(t, i).Text, "Budget:          15 attempts") { // the last one
		t.Error(r.shown(t, i).Text)
	}
	// A package that another one replaced was released once, and isn't asked about again.
	r.confirm(t, r.ask(t, Ask{next, execution, Budget{20, 900}, r.list(t)[0].ID}))
	if i := r.settled(t, pkg); i.ID != "" {
		t.Errorf("%+v", i)
	}
}

// What speaks against a plan withdraws its question, but not the one about another budget for its open release.
func TestWhatWithdrawsAQuestion(t *testing.T) {
	for want, change := range map[string]func(*releases, string){
		"a Finding that blocks the package isn't resolved": func(r *releases, pkg string) {
			r.write(t, 50, r.finding(t, pkg, 1, store.Ref{Kind: "work_item", ID: bundletest.ID("wi", 1), Revision: 1}))
		},
		"Factory holds revision 2 of":             func(r *releases, _ string) { r.newer(t, 2) },
		"the package no longer passes its checks": func(r *releases, _ string) { r.Releaser.Trusted = bundle.Profile{} },
	} {
		r, pkg := ready(t)
		i := r.settled(t, pkg)
		change(r, pkg)
		if open := r.settled(t, pkg); open.ID != "" || !strings.HasPrefix(text(at(r.published(t, i.ID), "closed", "reason")), "Nothing is asked any more: "+want) {
			t.Errorf("%s: %+v", want, r.published(t, i.ID))
		}
		r, pkg = ready(t)
		a := r.ask(t, Ask{pkg, execution, Budget{20, 1800}, r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})).Release})
		change(r, pkg)
		if i := r.settled(t, pkg); i.OwnerAction == nil || i.OwnerAction.Action.ID != a.Action || r.confirm(t, a).Release == "" {
			t.Errorf("%s: the running budget: %+v", want, i)
		}
	}
}
