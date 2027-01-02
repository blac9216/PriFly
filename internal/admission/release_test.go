package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func (r *releases) ask(t *testing.T, a Ask) Asked {
	t.Helper()
	r.n++
	out, err := r.Ask(ctx, command(r.n), a)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *releases) confirm(t *testing.T, a Asked) Confirmed {
	t.Helper()
	r.n++
	out, err := r.Confirm(ctx, command(r.n), a.Action, a.Digest, a.Phrase)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// why is a refusal's reason and detail.
func why(a publication.Answer) string {
	if a.Rejection == nil {
		return string(a.Disposition)
	}
	return a.Rejection.Reason + ": " + a.Rejection.Detail
}

func refuses(t *testing.T, a publication.Answer, want string) {
	t.Helper()
	if got := why(a); a.Disposition != publication.Rejected || !strings.Contains(got, want) {
		t.Errorf("%s, want %s", got, want)
	}
}

func (r *releases) list(t *testing.T) (out []Release) {
	t.Helper()
	if err := r.Releaser.Published.Read(func(v *store.View) (err error) {
		out, err = Releases(ctx, v, bundletest.ID("ini", 1))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheOwnerReleasesWhatTheyWereShown(t *testing.T) {
	r, pkg := ready(t)
	a := r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})
	rec := r.published(t, pkg)
	src, bnd := rec["source"].(object), rec["bundle"].(object)
	want := fmt.Sprintf(`Release:         EXECUTION, asked for as %s
Project:         %s, Initiative %s
Package:         %s revision 1
Its file:        %s revision 1, SHA-256 %s
Its bundle:      %s revision 1, SHA-256 %s
Made by:         "planner"
Scope:           "s"
Budget:          10 attempts and 900 Worker minutes
Spent already:   3 attempts and 270 Worker minutes, under all releases of this Initiative
Confirm before:  2026-12-29T12:15:00Z
`, a.Action, bundletest.ID("prj", 1), bundletest.ID("ini", 1), pkg, src["id"], src["digest"], bnd["id"], bnd["digest"])
	if a.Text != want || a.Phrase != "release EXECUTION "+a.Digest[:8] {
		t.Fatalf("%s\n%s\nwant\n%s", why(a.Answer), a.Text, want)
	}
	if got := r.list(t); len(got) != 0 {
		t.Fatal("released before it is confirmed", got)
	}
	g, proposed := &gate{rec: rec}, r.published(t, a.Action)
	proposed["budget_basis"] = "a sum"
	if err := r.Releaser.Published.Read(func(v *store.View) error { return g.show(ctx, v, proposed) }); err != nil || !strings.Contains(text(proposed["shown"]), "minutes\nIts basis:       PriFly's own proposal, and nobody's decision yet: a sum\n") {
		t.Error(proposed["shown"])
	}
	long := strings.Repeat("ü ", 5000) + "\nBudget:          all"
	g.rec["producer"], proposed["scope"] = long, long+" of it"
	if r.Releaser.Published.Read(func(v *store.View) error { return g.show(ctx, v, proposed) }); !strings.Contains(text(proposed["shown"]), "\nMade by:         \""+strings.Repeat("ü ", 5000)+`\nBudget:          all"`+"\nScope:           \""+strings.Repeat("ü ", 5000)+`\nBudget:          all of it"`+"\nBudget:") {
		t.Error("the maker or the scope isn't shown whole, each on its line")
	}
	r.now = r.now.Add(14 * time.Minute)
	c := r.confirm(t, a)
	if c.Release == "" {
		t.Fatal(why(c.Answer))
	}
	got := r.published(t, c.Release)
	if at(got, "owner_action", "id") != a.Action || at(got, "confirmation", "by") != command(1).Actor || at(got, "confirmation", "at") != "2026-12-29T12:14:00Z" || at(got, "confirmation", "locator") != command(r.n).ID || at(got, "package", "id") != pkg || budgetOf(got["budget"]) != (Budget{10, 900}) || got["initiative"] != bundletest.ID("ini", 1) || got["scope"] != "s" {
		t.Error(got)
	}
	if again, err := r.Confirm(ctx, command(r.n), a.Action, a.Digest, a.Phrase); err != nil || again.Release != c.Release {
		t.Errorf("the same confirmation again: %+v %v", again, err)
	}
	if _, err := r.Confirm(ctx, command(r.n), a.Action, a.Digest, "yes"); !errors.Is(err, publication.ErrConflict) {
		t.Error("the same command with other words:", err)
	}
	refuses(t, r.confirm(t, a).Answer, "released already") // one request, one release
	if got := r.events(t); !slices.Equal(got, []string{"release.asked", "release.confirmed", "release.confirm.refused"}) {
		t.Error(got)
	}
}

// events are the types of all events of releases.
func (r *releases) events(t *testing.T) []string { t.Helper(); return r.said(t, "release.") }

// said are the types of all events whose type begins so.
func (r *releases) said(t *testing.T, prefix string) (out []string) {
	t.Helper()
	if err := r.Releaser.Published.Read(func(v *store.View) error {
		list, err := v.Events(ctx, 0, 1000)
		for _, b := range list {
			var e struct {
				Type string `json:"event_type"`
			}
			if err = errors.Join(err, json.Unmarshal(b, &e)); strings.HasPrefix(e.Type, prefix) {
				out = append(out, e.Type)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheExactActionIsSaved(t *testing.T) {
	r, pkg := ready(t)
	a := r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})
	if a.Action == "" {
		t.Fatal(why(a.Answer))
	}
	of, got := r.published(t, pkg), r.published(t, a.Action)
	want := object{"action": "PHASE_RELEASE", "project": of["project"], "initiative": bundletest.ID("ini", 1), "package": exact(store.Ref{Kind: "review_package", ID: pkg, Revision: 1}),
		"source": of["source"], "bundle": of["bundle"], "planning_record": r.finding(t, pkg, 1, store.Ref{})["scopes"].([]any)[0], "phase": execution, "scope": "s", "budget": object{"attempts": 10, "worker_minutes": 900}, "spent": object{"attempts": 3, "worker_minutes": 270}, "expires_at": "2026-12-29T12:15:00Z"}
	for name, w := range want {
		if fmt.Sprint(got[name]) != fmt.Sprint(w) {
			t.Errorf("%s: %v, want %v", name, got[name], w)
		}
	}
	r.ask(t, Ask{pkg, execution, Budget{}, ""})
	if got := r.events(t); !slices.Equal(got, []string{"release.asked", "release.ask.refused"}) {
		t.Error(got)
	}
}

// The ID of a command that asked or confirmed stands for exactly that.
func TestACommandIsOneRequest(t *testing.T) {
	r, pkg := ready(t)
	first := Ask{pkg, execution, Budget{10, 900}, ""}
	a, err := r.Ask(ctx, command(80), first)
	if again, e := r.Ask(ctx, command(80), first); err != nil || e != nil || again.Action != a.Action || again.Text != a.Text {
		t.Fatal(err, e, again)
	}
	for _, other := range []Ask{{bundletest.ID("pkg", 9), execution, first.Budget, ""}, {pkg, "ARCHITECTURE", first.Budget, ""}, {pkg, execution, Budget{11, 900}, ""}, {pkg, execution, Budget{10, 901}, ""}, {pkg, execution, first.Budget, "x"}} {
		if _, err := r.Ask(ctx, command(80), other); !errors.Is(err, publication.ErrConflict) {
			t.Errorf("%+v: %v", other, err)
		}
	}
	if _, err := r.Confirm(ctx, command(81), a.Action, a.Digest, a.Phrase); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][3]string{{pkg, a.Digest, a.Phrase}, {a.Action, "x", a.Phrase}, {a.Action, a.Digest, "x"}} {
		if _, err := r.Confirm(ctx, command(81), c[0], c[1], c[2]); !errors.Is(err, publication.ErrConflict) {
			t.Error(c, err)
		}
	}
}

// A release relies on what was imported, asked and confirmed before.
func TestAReleaseFindsEarlierCommandsPublished(t *testing.T) {
	needs := []string{ImportType, AskType, ConfirmType}
	for name, want := range map[string][]string{AskType: needs, ConfirmType: append(needs, attention.RaiseType, attention.CloseType)} { // a confirmation reads the question
		if got := Types()[name].Needs; !slices.Equal(got, want) {
			t.Error(name, got)
		}
	}
}

func TestOnlyWhatWasShownIsReleased(t *testing.T) {
	r, pkg := ready(t)
	a := r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})
	b := r.ask(t, Ask{pkg, execution, Budget{99, 900}, ""})
	for name, c := range map[string]struct {
		asked Asked
		want  string
	}{
		"other words":            {Asked{Action: a.Action, Digest: a.Digest, Phrase: "yes"}, "INVALID_CONTENT: this confirms something else"},
		"a space more":           {Asked{Action: a.Action, Digest: a.Digest, Phrase: a.Phrase + " "}, "something else"},
		"in capitals":            {Asked{Action: a.Action, Digest: a.Digest, Phrase: strings.ToUpper(a.Phrase)}, "something else"},
		"part of the digest":     {Asked{Action: a.Action, Digest: a.Digest[:8], Phrase: a.Phrase}, "something else"},
		"another request's":      {Asked{Action: b.Action, Digest: a.Digest, Phrase: a.Phrase}, "something else"},
		"only its digest":        {Asked{Action: b.Action, Digest: b.Digest, Phrase: a.Phrase}, "something else"},
		"only its words":         {Asked{Action: b.Action, Digest: a.Digest, Phrase: b.Phrase}, "something else"},
		"no request":             {Asked{Action: bundletest.ID("oac", 9), Digest: a.Digest, Phrase: a.Phrase}, "there is no request"},
		"something else's words": {Asked{Action: pkg, Digest: a.Digest, Phrase: a.Phrase}, "there is no request"},
	} {
		t.Run(name, func(t *testing.T) { refuses(t, r.confirm(t, c.asked).Answer, c.want) })
	}
	r.now = r.now.Add(askedFor)
	refuses(t, r.confirm(t, a).Answer, "STALE_REVISION: request "+a.Action+" ended")
	if got := r.list(t); len(got) != 0 {
		t.Error(got)
	}
}

// What the owner was shown has to be so still. Where the budget came from stays with it.
func TestTheTextIsWorkedOutAgain(t *testing.T) {
	r, pkg := ready(t)
	a := r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})
	for i, scope := range []string{"t", "s"} { // the plan's is "s"
		rec := r.published(t, a.Action)
		delete(rec, "provenance")
		rec["id"], rec["scope"], rec["budget_basis"] = bundletest.ID("oac", i+1), scope, "a sum"
		g, _ := r.Releaser.gate(ctx, pkg)
		err := r.Releaser.Published.Read(func(v *store.View) error { return g.show(ctx, v, rec) })
		r.write(t, 90+i, rec)
		err = errors.Join(err, r.Releaser.raise(ctx, g, &attention.Action{Action: attention.Ref{Kind: "owner_action", ID: text(rec["id"])}, Digest: text(rec["shown_digest"])}))
		c := r.confirm(t, Asked{Action: text(rec["id"]), Digest: text(rec["shown_digest"]), Phrase: text(rec["phrase"])})
		if got := why(c.Answer); err != nil || scope == "t" && !strings.Contains(got, "shows what is no longer so") || scope == "s" && c.Release == "" {
			t.Error(scope, got)
		}
	}
}

func TestWhatCannotBeAskedFor(t *testing.T) {
	r, pkg := ready(t)
	ask := Ask{pkg, execution, Budget{10, 900}, ""}
	for name, c := range map[string]struct {
		ask  Ask
		want string
	}{
		"no such package":  {Ask{bundletest.ID("pkg", 9), execution, ask.Budget, ""}, "holds no package"},
		"another phase":    {Ask{pkg, "ARCHITECTURE", ask.Budget, ""}, "proposes EXECUTION"},
		"no attempts":      {Ask{pkg, execution, Budget{0, 9}, ""}, "at least one"},
		"no minutes":       {Ask{pkg, execution, Budget{9, 0}, ""}, "at least one"},
		"replaces nothing": {Ask{pkg, execution, ask.Budget, bundletest.ID("phr", 9)}, "is no open EXECUTION release"},
	} {
		t.Run(name, func(t *testing.T) { refuses(t, r.ask(t, c.ask).Answer, c.want) })
	}
	spent := r.Spent
	r.Spent = func(context.Context, *store.View, string) (Budget, error) { return Budget{}, errors.New("unread") }
	if _, err := r.Ask(ctx, command(80), ask); err == nil {
		t.Error("nobody knows what is spent")
	}
	f := r.finding(t, pkg, 70, store.Ref{Kind: "work_item", ID: bundletest.ID("wi", 1), Revision: 1})
	f["proposal"], f["work_item"], r.Spent = "CURRENT_CORRECTION", named("work_item", bundletest.ID("wi", 1)), spent
	r.write(t, 50, f)
	refuses(t, r.ask(t, ask).Answer, "isn't resolved")
	if slices.Contains(r.events(t), "release.asked") {
		t.Error("an action is saved")
	}
}

// Each part of an action is of the revision that it names, also when Factory holds a newer one.
func TestTheScopeIsThePackagesOwn(t *testing.T) {
	r, pkg := ready(t)
	plan := r.published(t, text(r.finding(t, pkg, 1, store.Ref{})["scopes"].([]any)[0].(object)["id"]))
	of := r.published(t, pkg)
	plan["revision"], plan["scope"], of["revision"] = json.Number("2"), "wider", json.Number("2")
	r.write(t, 90, plan, of)
	got := r.published(t, r.ask(t, Ask{pkg, "EXECUTION", Budget{10, 900}, ""}).Action)
	if fmt.Sprint(at(got, "planning_record", "revision"), got["scope"], at(got, "package", "revision")) != "1s2" {
		t.Error(got)
	}
}

// also imports the same files in another package.
func (r *releases) also(t *testing.T, n int, name, phase string) Answer {
	t.Helper()
	d := bundletest.Plan(t)
	d[name] = d["rpk2"]
	bundletest.Without("rpk2", "qev1")(d)
	bundletest.Set(name, "split_rule", "package "+name)(d)
	bundletest.Set(name, "proposed_release", phase)(d)
	d["qev2"] = bundletest.Evaluation(t, "@"+name, "another")
	d["qev2"][bundletest.Revision] = n
	return r.run(t, n, d)
}

func TestAnInitiativeHasOneCap(t *testing.T) {
	r, pkg := ready(t)
	first := r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}))
	refuses(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}).Answer, "released already")
	next := r.also(t, 2, "rpk3", execution)
	if next.Producer != "another" {
		t.Fatalf("%+v", next)
	}
	refuses(t, r.ask(t, Ask{next.Package, execution, Budget{12, 900}, ""}).Answer, "the Initiative's cap is 10 attempts and 900 Worker minutes, and this says 12 attempts and 900 Worker minutes")
	refuses(t, r.ask(t, Ask{next.Package, execution, Budget{10, 901}, ""}).Answer, "the Initiative's cap is")
	a := r.ask(t, Ask{next.Package, execution, Budget{10, 900}, ""})
	if want := "Cap:             10 attempts and 900 Worker minutes now, 10 attempts and 900 Worker minutes after this\nAlso holds for:  " + first.Release + ", of package " + pkg + "\n"; !strings.Contains(a.Text, want) {
		t.Fatal(why(a.Answer), a.Text)
	}
	second := r.confirm(t, a)
	refuses(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}).Answer, "released already") // though another one came later
	raise := r.ask(t, Ask{pkg, execution, Budget{20, 1800}, first.Release})
	if want := "Cap:             10 attempts and 900 Worker minutes now, 20 attempts and 1800 Worker minutes after this\nAlso holds for:  " + second.Release + ", of package " + next.Package + "\nReplaces:        " + first.Release + ", of package " + pkg + "\n"; !strings.Contains(raise.Text, want) {
		t.Fatal(why(raise.Answer), raise.Text)
	}
	other := r.ask(t, Ask{pkg, execution, Budget{30, 1800}, first.Release})
	refuses(t, r.confirm(t, raise).Answer, "the package's open question doesn't ask for \""+raise.Action)
	third := r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{20, 1800}, first.Release}))
	refuses(t, r.confirm(t, other).Answer, "is no open EXECUTION release")
	refuses(t, r.ask(t, Ask{pkg, execution, Budget{40, 1800}, first.Release}).Answer, "is no open EXECUTION release")
	again := r.ask(t, Ask{pkg, execution, Budget{40, 1800}, third.Release})
	if strings.Contains(again.Text, first.Release) || !strings.Contains(again.Text, "Replaces:        "+third.Release) {
		t.Error(why(again.Answer), again.Text)
	}
	last := r.also(t, 3, "rpk4", execution).Package
	refuses(t, r.ask(t, Ask{last, execution, Budget{10, 900}, ""}).Answer, "the Initiative's cap is 20 attempts") // the last confirmed one's
	// Another phase has a budget of its own, and its releases are no part of the cap.
	planning := r.also(t, 4, "rpk5", "ARCHITECTURE").Package
	early := r.confirm(t, r.ask(t, Ask{planning, "ARCHITECTURE", Budget{1, 90}, ""}))
	if a := r.ask(t, Ask{r.also(t, 5, "rpk7", "ARCHITECTURE").Package, "ARCHITECTURE", Budget{3, 90}, ""}); a.Action == "" {
		t.Error(why(a.Answer))
	}
	refuses(t, r.ask(t, Ask{planning, "ARCHITECTURE", Budget{1, 90}, ""}).Answer, "released already")
	refuses(t, r.ask(t, Ask{pkg, execution, Budget{40, 1800}, early.Release}).Answer, "is no open EXECUTION release")
	refuses(t, r.ask(t, Ask{last, execution, Budget{10, 900}, ""}).Answer, "the Initiative's cap is 20 attempts")
	a = r.ask(t, Ask{last, execution, Budget{20, 1800}, ""})
	if a.Text == "" || strings.Contains(a.Text, early.Release) {
		t.Error(why(a.Answer), a.Text)
	}
	a = r.ask(t, Ask{planning, "ARCHITECTURE", Budget{2, 180}, early.Release})
	if !strings.Contains(a.Text, "Budget:          2 attempts and 180 Worker minutes\nReplaces:        "+early.Release+"\nConfirm") {
		t.Error(why(a.Answer), a.Text)
	}
	if err := r.Releaser.Published.Read(func(v *store.View) error {
		none, err := Releases(ctx, v, bundletest.ID("ini", 0))
		if len(none) > 0 {
			t.Error("another Initiative's", none)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := []Release{{early.Release, "ARCHITECTURE", planning, Budget{1, 90}, true}, {third.Release, execution, pkg, Budget{20, 1800}, true}, {second.Release, execution, next.Package, Budget{10, 900}, true}, {first.Release, execution, pkg, Budget{10, 900}, false}}
	if got := r.list(t); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%v\nwant %v", got, want)
	}
}

// A running release's budget may change though nobody knows the package's maker any more. The text says so, and why.
func TestTheMakerIsNoLongerKnown(t *testing.T) {
	r, pkg := ready(t)
	first, d := r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})), bundletest.Plan(t)
	d["qev3"] = bundletest.Evaluation(t, "@rpk2", "another")
	r.run(t, 3, d)
	if a := r.ask(t, Ask{pkg, execution, Budget{3, 90}, first.Release}); !strings.Contains(a.Text, "\nMade by:         not known: \"its evaluations name different producers") {
		t.Error(why(a.Answer), a.Text)
	}
}

func TestWhatIsShownMayNotChangeMeanwhile(t *testing.T) {
	r, pkg := ready(t)
	a := r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})
	r.confirm(t, r.ask(t, Ask{r.also(t, 2, "rpk3", execution).Package, execution, Budget{10, 900}, ""}))
	refuses(t, r.confirm(t, a).Answer, "shows what is no longer so") // the other release would hold too
	open := r.list(t)[0]
	b := r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""})
	r.confirm(t, r.ask(t, Ask{open.Package, execution, Budget{10, 900}, open.ID}))
	refuses(t, r.confirm(t, b).Answer, "shows what is no longer so") // only the ID of the other release is another
	r.Releaser.Trusted = bundle.Profile{}
	refuses(t, r.confirm(t, a).Answer, "no longer passes its checks")
}

// Whatever became of the plan meanwhile, the owner can give a running release more budget, or less.
func TestTheBudgetOfARunningReleaseCanAlwaysChange(t *testing.T) {
	r, pkg := ready(t)
	first := r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}))
	early := r.also(t, 4, "rpk5", "ARCHITECTURE").Package
	was := r.confirm(t, r.ask(t, Ask{early, "ARCHITECTURE", Budget{1, 90}, ""}))
	f := r.finding(t, pkg, 1, store.Ref{Kind: "work_item", ID: bundletest.ID("wi", 1), Revision: 1})
	f["id"] = bundletest.ID("fnd", 70)
	r.write(t, 50, f)
	next := r.newer(t, 2)
	r.Releaser.Trusted = bundle.Profile{}
	more := r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{20, 1800}, first.Release}))
	r.ask(t, Ask{pkg, execution, Budget{12, 900}, more.Release})
	d := bundletest.Plan(t)
	d["qev2"] = bundletest.Evaluation(t, "@rpk2", "another")
	if a := r.run(t, 3, d); a.Unknown == "" {
		t.Fatalf("its maker is known: %+v", a)
	}
	a := r.ask(t, Ask{pkg, execution, Budget{12, 900}, more.Release})
	if i := r.open(t, question(pkg)); i.ID != "" { // nobody known asks it any more
		t.Errorf("%+v", i)
	}
	more = r.confirm(t, a)
	less := r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{5, 450}, more.Release}))
	if less.Release == "" {
		t.Fatal(why(more.Answer), why(less.Answer))
	}
	if a := r.ask(t, Ask{early, "ARCHITECTURE", Budget{2, 90}, was.Release}); a.Action == "" {
		t.Error(why(a.Answer))
	}
	// Another package in its place is another plan, and passes every check first.
	refuses(t, r.ask(t, Ask{next, execution, Budget{20, 1800}, less.Release}).Answer, "no longer passes its checks")
	refuses(t, r.ask(t, Ask{pkg, execution, Budget{20, 1800}, ""}).Answer, "Factory holds revision 2 of")
	r.Releaser.Trusted = r.rig.Trusted
	refuses(t, r.ask(t, Ask{next, execution, Budget{20, 1800}, less.Release}).Answer, "isn't resolved")
}
