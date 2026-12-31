package admission

import (
	"strings"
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
		for _, name := range []string{"Changed:"} {
			if strings.HasPrefix(l, name) {
				shown += strings.Join(strings.Fields(l), " ") + "\n"
			}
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
	scope := set("bsl1", "scope", "wider")
	member := func(name, list string, i int, member string, value any) func(bundletest.Draft) {
		return func(d bundletest.Draft) { d[name][list].([]any)[i].(object)[member] = value }
	}
	add := func(name, list string, value any) func(bundletest.Draft) {
		return func(d bundletest.Draft) { d[name][list] = append(d[name][list].([]any), value) }
	}
	graph := func(d bundletest.Draft) {
		d["pgr1"]["planning_record"].(object)["revision"], d["rel1"]["planning_record"].(object)["revision"] = 5, 5
		d["pgr1"][bundletest.Revision] = 2
	}
	requirement := func(d bundletest.Draft) { // the new plan leaves out what was begun under the old words
		for _, edit := range []func(bundletest.Draft){bundletest.Without("wi1", "xen1"), set("wi2", "kind", "SLICE"), set("wi2", "consumers", nil), set("est1", "work_items", []any{"@wi2"}), set("rpk2", "inputs", []any{"@bsl1", "@bsl2", "@wi2"})} {
			edit(d)
		}
		d["bsl1"]["obligations"].([]any)[0].(object)["statement"] = "Little is lost"
	}
	for name, c := range map[string]struct {
		edits []func(bundletest.Draft)
		shown string // of the change, and nothing if nothing changed
	}{
		"nothing changed":     {},
		"another size limit":  {edits: []func(bundletest.Draft){set("rpk2", "change_size_limit", object{"net_lines": 300, "files": 9})}},
		"a new obligation":    {[]func(bundletest.Draft){add("bsl1", "obligations", object{"key": "OB3", "statement": "more"})}, `requirement "more" is new`},
		"a new statement":     {[]func(bundletest.Draft){graph, add("pgr1", "nodes", object{"key": "R3", "kind": "CONSTRAINT", "statement": "s", "applicability": "APPLICABLE", "provenance": "p"})}, `statement "R3" is new`},
		"not a word":          {[]func(bundletest.Draft){scope}, `delivery baseline's "scope" changed`},
		"a new constraint":    {[]func(bundletest.Draft){add("bsl1", "constraints", "no network")}, `constraint "no network" is new`},
		"a requirement":       {[]func(bundletest.Draft){requirement}, `requirement "Nothing is lost" changed`},
		"another policy":      {[]func(bundletest.Draft){set("bsl1", "policies", []any{"no API"})}, `policy "no paid API" is gone`},
		"another threshold":   {[]func(bundletest.Draft){member("bsl1", "thresholds", 0, "value", 600)}, `threshold "restore in seconds" changed`},
		"another design":      {[]func(bundletest.Draft){member("bsl2", "obligations", 0, "statement", "other")}, `design baseline "` + bundletest.ID("bsl", 2) + `" changed`},
		"another product":     {[]func(bundletest.Draft){set("bsl3", "scope", "other")}, `product baseline "` + bundletest.ID("bsl", 3) + `" changed`},
		"a statement changed": {[]func(bundletest.Draft){graph, member("pgr1", "nodes", 2, "statement", "Two hosts")}, `statement "C1" changed`},
		"a concern is gone":   {[]func(bundletest.Draft){graph, member("pgr1", "concerns", 0, "concern", "cost")}, `statement "privacy" is gone`},
		"an edge":             {[]func(bundletest.Draft){graph, member("pgr1", "edges", 0, "relation", "other")}, `statement "R1 to C1: r" is gone`},
		"the plan's scope":    {[]func(bundletest.Draft){graph, set("pgr1", "scope", "other")}, `plan's "scope" changed`},
		"another checklist":   {[]func(bundletest.Draft){add("bsl1", "profiles", "implementation-quality/v1")}, `is new`},
		"the need":            {[]func(bundletest.Draft){graph, set("pgr1", "need", "other")}, `plan's "need" changed`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, first := begun(t)
			was := r.published(t, wi1)
			a := r.follow(t, 2, c.edits...)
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

// budget gives an open release another budget, and says what is shown of a change.
func (r *releases) budget(t *testing.T, release string) (shown string) {
	t.Helper()
	for _, one := range r.list(t) {
		if one.ID == release {
			a := r.ask(t, Ask{one.Package, execution, Budget{20, 1800}, release})
			for _, name := range []string{"Changed:"} {
				if strings.Contains(a.Text, name) {
					shown += name
				}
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
