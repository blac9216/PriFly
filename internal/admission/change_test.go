package admission

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// follow imports the plan again as the nth later one, after edits. Unless they change it, it says the same as the first.
func (r *releases) follow(t *testing.T, n int, edits ...func(bundletest.Draft)) (a Answer) {
	t.Helper()
	d := bundletest.Plan(t)
	for _, edit := range edits {
		edit(d)
	}
	for name := range d { // every file names another baseline, package or release now
		if name != "ecr1" && name != "vt1" && !strings.HasPrefix(name, "xen") && !strings.HasPrefix(name, "pgr") {
			d[name][bundletest.Revision] = n
		}
	}
	r.n++
	return r.run(t, r.n, d)
}

func set(name, member string, value any) func(bundletest.Draft) {
	return bundletest.Set(name, member, value)
}

// release asks for a package's release and confirms it. It says what the owner was shown of the change.
func (r *releases) release(t *testing.T, pkg, replaces string) (shown string, release string) {
	t.Helper()
	a := r.ask(t, Ask{pkg, execution, Budget{10, 900}, replaces})
	if a.Disposition != publication.Released {
		t.Fatal(why(a.Answer))
	}
	for _, l := range strings.Split(a.Text, "\n") {
		if strings.HasPrefix(l, "Changed:") {
			shown += strings.Join(strings.Fields(l), " ") + "\n"
		}
	}
	c := r.confirm(t, a)
	if c.Disposition != publication.Released {
		t.Fatal(why(c.Answer))
	}
	return shown, c.Release
}

// begun is a released plan whose first Work Item is in review, in a plan whose target is proved.
func begun(t *testing.T) (r *releases, first string) {
	r, pkg := ready(t)
	_, first = r.release(t, pkg, "")
	r.n++
	r.advance(t, r.n, wi1, object{"state": "IN_REVIEW"})
	r.n++
	r.advance(t, r.n, vt1, object{"state": "NOT_REQUIRED", "basis": "b", "policy": exact(store.Ref{Kind: "policy", ID: bundletest.ID("pol", 1), Revision: 1})})
	return r, first
}

var wi1, wi2, vt1 = bundletest.ID("wi", 1), bundletest.ID("wi", 2), bundletest.ID("vt", 1)

// The owner reads what a later plan says otherwise.
func TestTheOwnerReadsWhatAPlanChanges(t *testing.T) {
	member := func(name, list string, i int, member string, value any) func(bundletest.Draft) {
		return func(d bundletest.Draft) { d[name][list].([]any)[i].(object)[member] = value }
	}
	add := func(name, list string, value any) func(bundletest.Draft) {
		return func(d bundletest.Draft) { d[name][list] = append(d[name][list].([]any), value) }
	}
	revised := func(n int) func(bundletest.Draft) { // the planning graph
		return func(d bundletest.Draft) {
			d["pgr1"]["planning_record"].(object)["revision"], d["rel1"]["planning_record"].(object)["revision"] = n+3, n+3
			d["pgr1"][bundletest.Revision] = n
		}
	}
	graph, again := revised(2), revised(3)
	risk := func(says string) func(bundletest.Draft) { // there is a concern "privacy" too
		return add("pgr1", "nodes", object{"key": "privacy", "kind": "RISK", "statement": says, "applicability": "APPLICABLE", "provenance": "p"})
	}
	cost := func(says string) func(bundletest.Draft) {
		return add("pgr1", "concerns", object{"concern": "cost", "applicability": "APPLICABLE", "disposition": says})
	}
	owed := add("bsl1", "obligations", object{"key": "R1", "statement": "A restore reaches the frontier"})
	long := strings.Repeat("no cloud but ours, ", 40) + "except when it is cheaper"
	// The new plan leaves out what was begun under the old words.
	less := []func(bundletest.Draft){bundletest.Without("wi1", "xen1"), set("wi2", "kind", "SLICE"), set("wi2", "consumers", nil), set("est1", "work_items", []any{"@wi2"}), set("rpk2", "inputs", []any{"@bsl1", "@bsl2", "@wi2"})}
	for name, c := range map[string]struct {
		edits []func(bundletest.Draft)
		shown string                   // of the change, and nothing if nothing changed
		was   []func(bundletest.Draft) // of a plan in between, if there is one
	}{
		"nothing changed":           {},
		"another size limit":        {edits: []func(bundletest.Draft){set("rpk2", "change_size_limit", object{"net_lines": 300, "files": 9})}},
		"a new obligation":          {[]func(bundletest.Draft){add("bsl1", "obligations", object{"key": "OB3", "statement": "more"})}, `requirement "more" is new`, nil},
		"a new statement":           {[]func(bundletest.Draft){graph, add("pgr1", "nodes", object{"key": "R3", "kind": "CONSTRAINT", "statement": "s", "applicability": "APPLICABLE", "provenance": "p"})}, `statement "R3" is new`, nil},
		"not a word":                {[]func(bundletest.Draft){set("bsl1", "scope", "wider")}, `delivery baseline's "scope" changed`, nil},
		"a long constraint":         {[]func(bundletest.Draft){add("bsl1", "constraints", long)}, `constraint "` + long + `" is new`, nil},
		"a requirement":             {append(less, member("bsl1", "obligations", 0, "statement", "Little is lost")), `requirement "Nothing is lost" changed`, nil},
		"another policy":            {[]func(bundletest.Draft){set("bsl1", "policies", []any{"no API"})}, `policy "no paid API" is gone`, nil},
		"another threshold":         {[]func(bundletest.Draft){member("bsl1", "thresholds", 0, "value", 600)}, `threshold "restore in seconds" changed`, nil},
		"another design":            {[]func(bundletest.Draft){member("bsl2", "obligations", 0, "statement", "other")}, `design baseline "` + bundletest.ID("bsl", 2) + `" changed`, nil},
		"a design's checklists":     {[]func(bundletest.Draft){add("bsl2", "profiles", "implementation-quality/v1")}, `design baseline "` + bundletest.ID("bsl", 2) + `" changed`, nil},
		"a design's policies":       {[]func(bundletest.Draft){set("bsl2", "policies", []any{})}, `design baseline "` + bundletest.ID("bsl", 2) + `" changed`, nil},
		"a design's constraints":    {[]func(bundletest.Draft){set("bsl2", "constraints", []any{})}, `design baseline "` + bundletest.ID("bsl", 2) + `" changed`, nil},
		"a design's thresholds":     {[]func(bundletest.Draft){member("bsl2", "thresholds", 0, "value", 600)}, `design baseline "` + bundletest.ID("bsl", 2) + `" changed`, nil},
		"another product":           {[]func(bundletest.Draft){set("bsl3", "scope", "other")}, `product baseline "` + bundletest.ID("bsl", 3) + `" changed`, nil},
		"a statement changed":       {[]func(bundletest.Draft){graph, member("pgr1", "nodes", 2, "statement", "Two hosts")}, `statement "C1" changed`, nil},
		"a statement's source":      {[]func(bundletest.Draft){graph, member("pgr1", "nodes", 2, "provenance", "somebody else")}, `statement "C1" changed`, nil},
		"a concern is gone":         {[]func(bundletest.Draft){graph, member("pgr1", "concerns", 0, "concern", "cost")}, `statement "privacy" is gone`, nil},
		"an edge":                   {[]func(bundletest.Draft){graph, member("pgr1", "edges", 0, "relation", "other")}, `statement "R1 to C1: r" is gone`, nil},
		"the plan's scope":          {[]func(bundletest.Draft){graph, set("pgr1", "scope", "other")}, `plan's "scope" changed`, nil},
		"another checklist":         {[]func(bundletest.Draft){add("bsl1", "profiles", "implementation-quality/v1")}, `is new`, nil},
		"the need":                  {[]func(bundletest.Draft){graph, set("pgr1", "need", "other")}, `plan's "need" changed`, nil},
		"a risk named as a concern": {[]func(bundletest.Draft){again, risk("huge")}, `statement "privacy" changed`, []func(bundletest.Draft){graph, risk("small")}},
		"the first of two concerns": {[]func(bundletest.Draft){again, cost("b"), cost("z")}, `statement "cost" changed`, []func(bundletest.Draft){graph, cost("a"), cost("z")}},
		"one less of a name":        {[]func(bundletest.Draft){again, cost("a")}, `statement "cost" is gone`, []func(bundletest.Draft){graph, cost("a"), cost("a")}},
		"in another order":          {[]func(bundletest.Draft){again, cost("z"), cost("a")}, ``, []func(bundletest.Draft){graph, cost("a"), cost("z")}},
		"it applies no more":        {append(less, graph, owed, member("pgr1", "nodes", 0, "applicability", "NOT_APPLICABLE")), `requirement "A restore reaches the frontier" changed`, []func(bundletest.Draft){owed}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, first := begun(t)
			was := r.published(t, wi1)
			n := 2
			if c.was != nil {
				_, first = r.release(t, r.follow(t, n, c.was...).Package, first)
				n++
			}
			a := r.follow(t, n, c.edits...)
			if a.Disposition != publication.Released {
				t.Fatalf("%+v", a)
			}
			shown, second := r.release(t, a.Package, first)
			if changed := strings.HasPrefix(shown, "Changed: "); changed != (c.shown != "") || !strings.Contains(strings.Split(shown, "\n")[0], c.shown) {
				t.Errorf("shown: %s", shown)
			}
			if again := r.budget(t, second); again != "" {
				t.Error("a budget alone changes", again)
			}
			if !same(was, r.published(t, wi1)) {
				t.Error("the Work Item itself changed")
			}
		})
	}
}

// leaving is a caller's context that tells how often it is looked at.
type leaving struct {
	context.Context
	looked func()
}

func (l leaving) Done() <-chan struct{} { l.looked(); return l.Context.Done() }

// Whichever read fails, the owner is told nothing of the change but the error.
func TestAFailedReadIsNoComparison(t *testing.T) {
	p := &plan{}
	if p.read(nil, context.Canceled); p.read([]byte("{}"), nil) == nil || p.err != context.Canceled {
		t.Error("a later read hides the error:", p.err)
	}
	r, _ := begun(t)
	g, err := r.gate(ctx, r.follow(t, 2, set("bsl3", "scope", "other")).Package)
	if err != nil {
		t.Fatal(err)
	}
	for n, ended := int64(1), true; ended; n++ {
		in, stop := context.WithCancel(ctx)
		var looks atomic.Int64
		var shown string
		err := r.Releaser.Published.Read(func(v *store.View) (err error) {
			shown, err = g.changes(leaving{in, func() {
				if looks.Add(1) == n {
					stop()
				}
			}}, v, execution)
			return err
		})
		stop()
		if ended = looks.Load() >= n; err == nil && shown == "" || err != nil && !errors.Is(err, context.Canceled) || !ended && (err != nil || n < 20) {
			t.Fatalf("ended at look %d: %+v, %v", n, shown, err)
		}
	}
}

// No plan can name another revision of a checklist yet.
func TestAnotherRevisionOfAChecklistCounts(t *testing.T) {
	_, first := (&plan{}).says(object{"kind": "rubric_profile", "id": "c", "revision": 1})
	if name, second := (&plan{}).says(object{"kind": "rubric_profile", "id": "c", "revision": 2}); same(first, second) || name != `checklist "c"` {
		t.Error(name, first, second)
	}
}

// budget gives an open release another budget, and says what is shown of a change.
func (r *releases) budget(t *testing.T, release string) (shown string) {
	t.Helper()
	for _, one := range r.list(t) {
		if one.ID == release {
			a := r.ask(t, Ask{one.Package, execution, Budget{20, 1800}, release})
			if strings.Contains(a.Text, "Changed:") {
				shown = a.Text
			}
			if c := r.confirm(t, a); c.Disposition != publication.Released || len(c.Changed) != 2 {
				t.Errorf("%+v", c)
			}
		}
	}
	return shown
}

// A plan that asks for no work changes none, and the next that does is compared with the last one that did.
func TestAPlanWithoutWorkChangesNothing(t *testing.T) {
	r, first := begun(t)
	a := r.follow(t, 2, set("bsl1", "scope", "wider"), set("rpk2", "proposed_release", "ARCHITECTURE"))
	asked := r.ask(t, Ask{a.Package, "ARCHITECTURE", Budget{10, 900}, ""})
	if c := r.confirm(t, asked); c.Disposition != publication.Released || strings.Contains(asked.Text, "Changed:") {
		t.Error(why(c.Answer), asked.Text)
	}
	if shown, _ := r.release(t, r.follow(t, 3).Package, first); shown != "" {
		t.Error(shown)
	}
}

// An earlier release that is still open may get another budget, and that brings back nothing of its plan.
func TestAnotherBudgetForAnEarlierPlanChangesNothing(t *testing.T) {
	r, first := begun(t)
	r.release(t, r.follow(t, 2, set("bsl1", "scope", "wider")).Package, "")
	if shown := r.budget(t, first); shown != "" {
		t.Error(shown)
	}
}
