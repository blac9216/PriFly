package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/publication"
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
	if i.OwnerAction.Option != "go" || !strings.Contains(a.Text, "Budget:          19 attempts and 1530 Worker minutes\nIts basis:       PriFly's own proposal, and nobody's decision yet: the package's own work, because it states no Initiative cap. The package's own work comes to 19 attempts and 1530 Worker minutes: what its 2 Execution Envelopes allow, and 3 attempts and 90 Worker minutes for each of its 1 tests of integrated work. A test") || !strings.Contains(a.Text, "Confirm before:  2027-01-05T12:00:00Z\n") {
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
	for of, want := range map[string]string{next: "10 attempts and 900 Worker minutes\nIts basis:       PriFly's own proposal, and nobody's decision yet: the last budget", early: "8 attempts and 720 Worker minutes\nIts basis:       PriFly's own proposal, and nobody's decision yet: the limits of one"} {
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
		if told := r.open(t, trouble("package_refused", pkg)); (told.ID != "") != strings.Contains(want, "its checks") { // a Finding and a newer revision have their own records
			t.Errorf("%s: %+v", want, told)
		}
		r, pkg = ready(t)
		a := r.ask(t, Ask{pkg, execution, Budget{20, 1800}, r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})).Release})
		change(r, pkg)
		if i := r.settled(t, pkg); i.OwnerAction == nil || i.OwnerAction.Action.ID != a.Action || r.confirm(t, a).Release == "" {
			t.Errorf("%s: the running budget: %+v", want, i)
		}
	}
}

func TestAnUnknownMakerIsAskedFor(t *testing.T) {
	r, known := ready(t)
	open := r.confirm(t, r.ask(t, Ask{known, execution, Budget{10, 900}, ""}))
	evaluated := bundletest.Plan(t)
	bundletest.Set("rpk2", "split_rule", "another package")(evaluated)
	evaluated["rpk3"] = evaluated["rpk2"]
	delete(evaluated, "rpk2")
	revise(evaluated, "qev1", 3, "subject", "@rpk3")
	unknown := maps.Clone(evaluated)
	unknown["qev1"] = bundletest.Evaluation(t, "@wi1", "planner")
	unknown["qev1"][bundletest.Revision] = 2
	pkg := r.run(t, 2, unknown).Package
	digest := at(r.published(t, pkg), "source", "digest")
	ask, maker := r.settled(t, pkg), r.open(t, trouble("unknown_producer", pkg))
	const said = "it isn't known who made it: no evaluation is of exactly this package."
	if ask.ID != "" || maker.Answer != "NONE" || maker.Urgency != "ACTION_REQUIRED" || maker.NextAction != "Import an evaluation of exactly this package, or a new package if its evaluations name different producers." || maker.OwnerAction != nil || maker.Author.Template != "unknown_producer" || !strings.Contains(maker.Parts["what_happened"].Facts, said) || !strings.Contains(maker.Parts["what_happened"].Facts, pkg) {
		t.Fatalf("%+v\n%+v", ask, maker)
	}
	refuses(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}).Answer, "who made the package isn't known")
	refuses(t, r.ask(t, Ask{pkg, execution, Budget{12, 900}, open.Release}).Answer, "who made the package isn't known") // the exception is for its own open release
	r.run(t, 3, evaluated)
	if ask, maker = r.settled(t, pkg), r.open(t, trouble("unknown_producer", pkg)); ask.ID == "" || maker.ID != "" || at(r.published(t, pkg), "source", "digest") != digest || ask.Author.Producer != "planner" {
		t.Fatalf("%+v\n%+v", ask, maker)
	}
	// Another evaluation names somebody else.
	a := r.shown(t, ask)
	evaluated["qev2"] = bundletest.Evaluation(t, "@rpk3", "another")
	r.run(t, 4, evaluated)
	refuses(t, r.confirm(t, a).Answer, "different producers")
	if ask, maker = r.settled(t, pkg), r.open(t, trouble("unknown_producer", pkg)); ask.ID != "" || !strings.Contains(maker.Parts["what_happened"].Facts, "different producers") {
		t.Fatalf("%+v\n%+v", ask, maker)
	}
	r.newer(t, 5)
	if ask, maker = r.settled(t, pkg), r.open(t, trouble("unknown_producer", pkg)); ask.ID != "" || maker.ID != "" {
		t.Errorf("%+v\n%+v", ask, maker)
	}
}

func TestAChangedPackageIsAskedAboutAnew(t *testing.T) {
	r, pkg := ready(t)
	was := r.settled(t, pkg)
	next := r.newer(t, 2)
	refuses(t, r.confirm(t, r.shown(t, was)).Answer, "Factory holds revision 2 of")
	old := r.settled(t, pkg)
	if i := r.open(t, question(next)); old.ID != "" || i.ID == "" || i.ID == was.ID {
		t.Errorf("%+v\n%+v", old, i)
	}
	// Whoever checks the packages isn't trusted any more: nothing is asked, and one message says why, until they are again.
	r.Releaser.Trusted = bundle.Profile{}
	i, told := r.settled(t, next), r.open(t, trouble("package_refused", next))
	if i.ID != "" || told.Author.Template != "package_refused" || told.Answer != "NONE" || !strings.Contains(told.Parts["what_happened"].Facts, next+" was imported, and can't be confirmed: ") {
		t.Errorf("%+v %+v", i, told)
	}
	if old := r.open(t, trouble("package_refused", pkg)); old.ID != "" { // that one was replaced before
		t.Errorf("%+v", old)
	}
	r.Releaser.Trusted = r.rig.Trusted
	if i, told := r.settled(t, next), r.open(t, trouble("package_refused", next)); i.ID == "" || told.ID != "" {
		t.Errorf("%+v %+v", i, told)
	}
}

// Pilot's words stay while the package file is the same one. The question of a changed file shows only what that file says.
func TestARewordedQuestionStaysWithItsFile(t *testing.T) {
	r, pkg := ready(t)
	reword := func(n int, i attention.Item) {
		c := command(n)
		c.Actor, c.Target = bundletest.ID("act", 9), &store.Ref{Kind: "attention_item", ID: i.ID, Revision: i.Revision}
		by, cost := attention.Author{Sender: attention.Ref{Kind: "actor", ID: c.Actor}}, i.Parts["cost"]
		cost.Author = by
		if a, err := r.Desk.Reword(ctx, c, attention.Parts{"background": {Author: by, Text: "Pilot's"}, "cost": cost}); err != nil || a.Disposition != publication.Released {
			t.Fatal(a, err)
		}
	}
	evaluated := func(n int) { // another evaluation of the same package, by the same producer
		d := bundletest.Plan(t)
		d[fmt.Sprint("qev", n)] = bundletest.Evaluation(t, "@rpk2", "planner")
		if a := r.run(t, n, d); a.Package != pkg || len(a.Changed) == 0 {
			t.Fatalf("%+v", a)
		}
	}
	first := r.settled(t, pkg)
	reword(80, first)
	evaluated(2)
	if i := r.settled(t, pkg); i.ID != first.ID || i.Parts["background"].Text != "Pilot's" || *i.OwnerAction != *first.OwnerAction {
		t.Errorf("only an evaluation came: %+v", i)
	}
	if c := r.confirm(t, r.shown(t, first)); c.Release == "" {
		t.Fatal(why(c.Answer))
	}
	r.ask(t, Ask{pkg, execution, Budget{40, 3600}, r.list(t)[0].ID})
	budget := r.settled(t, pkg)
	reword(81, budget)
	evaluated(3)
	d := bundletest.Plan(t)
	bundletest.Set("rpk2", bundletest.Revision, 2)(d)
	q := d["rpk2"]["question"].(map[string]any)
	q["what_happened"].(map[string]any)["facts"] = "other facts"
	q["options"].([]any)[0].(map[string]any)["cost"] = "another cost"
	bundletest.Set("qev1", bundletest.Revision, 2)(d)
	newer := r.run(t, 4, d)
	i, next := r.settled(t, pkg), r.open(t, question(newer.Package))
	if i.ID != budget.ID || i.Parts["background"].Text != "Pilot's" {
		t.Errorf("the running budget's question: %+v", i)
	}
	if by := (attention.Author{Producer: "planner"}); next.ID == "" || next.ID == budget.ID || next.Parts["what_happened"].Facts != "other facts" || next.Parts["background"].Author != by || next.Parts["cost"].Author != by || next.Parts["cost"].Options[0].Cost != "another cost" {
		t.Errorf("%+v of %+v", next, newer)
	}
}

// What only came as the basis of a plan is asked about in no way.
func TestHistoryAsksNothing(t *testing.T) {
	r, pkg := ready(t)
	r.settled(t, pkg)
	var all []string
	if err := r.Releaser.Published.Read(func(v *store.View) (err error) {
		all, err = v.Packages(ctx)
		return err
	}); err != nil || len(all) != 2 || !slices.Contains(all, pkg) {
		t.Fatal(all, err)
	}
	pkg = slices.DeleteFunc(all, func(one string) bool { return one == pkg })[0]
	for _, tell := range troubles {
		if i := r.open(t, trouble(tell, pkg)); i.ID != "" {
			t.Errorf("%+v", i)
		}
	}
	refuses(t, r.ask(t, Ask{pkg, "DELIVERY_PLANNING", Budget{1, 1}, ""}).Answer, "the package is only the history of "+bundletest.Name("rpk2"))
	d := bundletest.Plan(t)
	delete(d["rpk2"]["question"].(map[string]any), "confirms")
	bundletest.Set("rpk2", "split_rule", "another package")(d)
	d["rpk3"] = d["rpk2"]
	delete(d, "rpk2")
	revise(d, "qev1", 2, "subject", "@rpk3")
	undecided := r.run(t, 2, d).Package
	refuses(t, r.ask(t, Ask{undecided, execution, Budget{1, 1}, ""}).Answer, "offers nothing that a confirmation chooses")
	if i, told := r.settled(t, undecided), r.open(t, trouble("package_refused", undecided)); i.ID != "" || !strings.Contains(told.Parts["what_happened"].Facts, "offers nothing") {
		t.Errorf("%+v %+v", i, told)
	}
	r.Releaser.Trusted = bundle.Profile{} // another reason is another message
	r.settled(t, undecided)
	if told := r.open(t, trouble("package_refused", undecided)); !strings.Contains(told.Parts["what_happened"].Facts, "untrusted-binding") || r.open(t, trouble("package_refused", pkg)).ID != "" { // history isn't refused
		t.Errorf("%+v", told)
	}
	r.Releaser.Trusted = r.rig.Trusted
	// A confirmation needn't choose what is recommended.
	d["rpk3"]["question"].(map[string]any)["confirms"] = "wait"
	d["rpk4"] = d["rpk3"]
	bundletest.Without("rpk3", "qev1")(d)
	d["qev2"] = bundletest.Evaluation(t, "@rpk4", "another")
	other := r.run(t, 3, d).Package
	if i := r.settled(t, other); i.OwnerAction == nil || i.OwnerAction.Option != "wait" || i.Author.Producer != "another" {
		t.Errorf("%+v", i)
	}
}

func TestOnlyAPublishedCommandIsDone(t *testing.T) {
	for d, want := range map[publication.Disposition]bool{publication.Released: true, publication.Rejected: false, publication.Unresolved: false} {
		if err := done(publication.Answer{Disposition: d}, nil); (err == nil) != want {
			t.Error(d, err)
		}
	}
}

// The question may stop at any command, and the next call completes it.
func TestAnInterruptedQuestionIsCompleted(t *testing.T) {
	r, pkg := ready(t)
	r.also(t, 2, "rpk3", execution)
	spent, n := r.Spent, 0
	r.Spent = func(ctx context.Context, v *store.View, initiative string) (Budget, error) {
		if n++; n == 1 {
			return Budget{}, errors.New("not known")
		}
		return spent(ctx, v, initiative)
	}
	if err := r.Settle(ctx); err == nil || n != 2 { // one package that can't be asked about doesn't hide itself or stop the others
		t.Error(n, err)
	}
	r.Spent = spent
	r.down.Store(true)
	short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if err := r.Settle(short); err == nil {
		t.Fatal("no error though nothing can be published")
	}
	r.down.Store(false)
	if err := r.rig.Lane.Retry(ctx); err != nil {
		t.Fatal(err)
	}
	if i := r.settled(t, pkg); i.ID == "" || i.Revision != 1 {
		t.Errorf("%+v", i)
	}
}

// An item of Factory's own at an owner gate, about the same package, is another one, whichever comes first.
func TestAPackagesQuestionIsItsOwn(t *testing.T) {
	r, pkg := ready(t)
	of := []attention.Ref{{Kind: "review_package", ID: pkg, Revision: 1}}
	for n, about := range []string{"before", "after"} {
		if a, err := r.Desk.Raise(ctx, command(90+n), "owner_gate", map[string]string{"decision": "d"}, of, attention.Problem{Condition: pkg + ": " + about, Scope: of, Urgency: "ACTION_REQUIRED", NextAction: "n", Answer: "NEEDED"}); err != nil || a.Disposition != publication.Released {
			t.Fatal(a, err)
		}
		if gate, i := r.open(t, pkg+": "+about), r.settled(t, pkg); gate.Author.Template != "owner_gate" || i.Author.Producer != "planner" || i.ID == gate.ID {
			t.Errorf("%+v\n%+v", gate, i)
		}
	}
	// The question's own digest counts, and not only the action that it names.
	i := r.settled(t, pkg)
	a := r.shown(t, i)
	i.OwnerAction.Digest = strings.Repeat("9", 64)
	if _, err := r.Desk.Ask(ctx, command(95), "planner", attention.Problem{Condition: i.Condition, Scope: of, Urgency: i.Urgency, NextAction: i.NextAction, Answer: i.Answer, Action: i.OwnerAction}, i.Parts); err != nil {
		t.Fatal(err)
	}
	refuses(t, r.confirm(t, a).Answer, "open question doesn't ask for")
	if _, err := r.Show(ctx, a.Action); err == nil || !strings.Contains(err.Error(), "open question doesn't ask for") {
		t.Error(err)
	}
}

// A command that is sent again changes no question that has moved on, and completes one that a stop left out.
func TestARepeatedCommandChangesNothing(t *testing.T) {
	r, pkg := ready(t)
	release, actions := "", map[int]string{}
	send := func(n, want int) {
		t.Helper()
		a, err := r.Ask(ctx, command(400+n), Ask{pkg, execution, Budget{int64(10 * n), 900}, release})
		if actions[n] == "" {
			actions[n] = a.Action
		}
		i := r.open(t, question(pkg))
		if err != nil || a.Action != actions[n] || i.ID != "" && i.OwnerAction.Action.ID != actions[want] || (i.ID == "") != (want == 0) {
			t.Errorf("command %d: %+v %v %+v", n, a, err, i)
		}
	}
	send(1, 1)
	if send(1, 1); r.open(t, question(pkg)).Revision != 1 {
		t.Error("the same is asked again")
	}
	send(2, 2)
	send(1, 2)
	won := r.confirm(t, r.shown(t, r.open(t, question(pkg)))).Release
	send(2, 0) // it is released
	release = won
	short, stop := context.WithCancel(ctx)
	r.Desk.Now = func() time.Time { stop(); return r.now }
	if _, err := r.Ask(short, command(403), Ask{pkg, execution, Budget{30, 900}, release}); err == nil || r.open(t, question(pkg)).ID != "" {
		t.Fatal("no stop", err)
	}
	send(3, 3)
}

func TestAPlanMayStateTheCapOfItsInitiative(t *testing.T) {
	r, pkg := ready(t)
	limit := func(name string, n int, unit string) object {
		return object{"name": name, "value": json.Number(fmt.Sprint(n)), "unit": unit}
	}
	all, minutes := limit("Initiative cap", 24, "attempts"), limit("Initiative cap", 1600, "Worker minutes")
	proposed := func(want, small string, stated ...any) {
		t.Helper()
		g, err := r.gate(ctx, pkg)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range g.b.Files {
			if typeOf(f) == "Baseline/v1 DELIVERY" {
				f.Content["thresholds"] = stated
			}
		}
		if err := r.Releaser.Published.Read(func(v *store.View) error {
			ask, of, err := g.wanted(ctx, v)
			if got := fmt.Sprint(ask.Budget, ", ", of); !strings.HasPrefix(got, want) || !strings.HasSuffix(got, small) || small == "" && strings.Contains(got, "fit") || strings.Count(got, "It states the cap") != strings.Count(small, "It states the cap") {
				t.Errorf("%s, want %s", got, want+small)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	const work = ". The package's own work comes to 19 attempts and 1530 Worker minutes: what its 2 Execution Envelopes allow"
	const capped, small = "the cap that the package states for its whole Initiative" + work, " That doesn't fit into the cap of "
	proposed("24 attempts and 1600 Worker minutes, "+capped, "", limit("restore", 900, "seconds"), all, minutes)
	proposed("18 attempts and 1600 Worker minutes, "+capped, small+"18 attempts and 1600 Worker minutes", limit("Initiative cap", 18, "attempts"), minutes)
	proposed("24 attempts and 1529 Worker minutes, "+capped, small+"24 attempts and 1529 Worker minutes", all, limit("Initiative cap", 1529, "Worker minutes"))
	proposed("19 attempts and 1530 Worker minutes, "+capped, "", limit("Initiative cap", 19, "attempts"), limit("Initiative cap", 1530, "Worker minutes"))
	const own = "19 attempts and 1530 Worker minutes, the package's own work, because "
	proposed(own+"its Initiative cap has no Worker minutes"+work, "", all, limit("Initiative cap", 1600, "minutes"))
	proposed(own+"its Initiative cap has no attempts"+work, "", limit("initiative cap", 24, "attempts"), minutes)
	proposed(own+"it states no Initiative cap"+work, "")
	proposed("18 attempts and 1600 Worker minutes, "+capped, " It states the cap with 24 and with 18 attempts, and the later number is the one that counts."+small+"18 attempts and 1600 Worker minutes", all, minutes, limit("Initiative cap", 18, "attempts"))
	proposed("24 attempts and 1600 Worker minutes, "+capped, " It states the cap with 1700 and with 1600 Worker minutes, and the later number is the one that counts", all, all, limit("Initiative cap", 1700, "Worker minutes"), minutes)
	r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}))
	g, err := r.gate(ctx, r.also(t, 2, "rpk3", execution).Package)
	if err != nil {
		t.Fatal(err)
	}
	pkg = text(g.rec["id"])
	proposed("10 attempts and 900 Worker minutes, the last budget that the owner gave this phase"+work, "", all, minutes)
	g, err = r.gate(ctx, r.also(t, 3, "rpk4", "ARCHITECTURE").Package)
	if err != nil {
		t.Fatal(err)
	}
	pkg = text(g.rec["id"])
	proposed("8 attempts and 720 Worker minutes, the limits of one Work Item, because the package states none for this phase", "", all, minutes)
}
