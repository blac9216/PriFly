package admission

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/findings"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx = context.Background()

// begin is a database with two projects, each with its policy and its repository.
func begin(t *testing.T) (*store.DB, *store.View) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "factory.db")
	err := store.Create(ctx, path, bundletest.ID("fac", 1), "v-test", time.Now)
	db, unopened := store.Open(ctx, path)
	if err = errors.Join(err, unopened); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	p, none := &plan{}, []any{}
	var about []store.Ref
	for n := 1; n <= 2; n++ { // the second one is for plans that touch another project's records
		prj, repo := bundletest.ID("prj", n), bundletest.ID("repo", n)
		p.records = append(p.records,
			object{"kind": "project", "schema_version": 1, "id": prj, "revision": 1, "name": "p", "system_boundary": "b", "owner": named("actor", bundletest.ID("act", 1)), "allowed_routes": none,
				"baseline_policy": object{"kind": "policy", "id": bundletest.ID("pol", n), "revision": 1}, "documentation_locations": none, "validation_environments": none, "standards_profiles": none},
			object{"kind": "policy", "schema_version": 1, "id": bundletest.ID("pol", n), "revision": 1, "project": named("project", prj), "statement": "s"},
			object{"kind": "repository", "schema_version": 1, "id": repo, "revision": 1, "project": named("project", prj), "provider": "github", "owner_name": "owner", "repository_name": "name",
				"observed_provider_id": n, "default_target_branch": "main", "capabilities": none})
		about = append(about, store.Ref{Kind: "project", ID: prj, Revision: 1}, store.Ref{Kind: "repository", ID: repo, Revision: 1})
	}
	return db, keep(t, db, p, about...)
}

// small is a plan without Work Items and evaluations.
func small(t *testing.T) bundletest.Draft {
	d := bundletest.Plan(t)
	bundletest.Without("wi1", "wi2", "est1", "xen1", "xen2", "qev1")(d)
	bundletest.Set("rpk2", "inputs", []any{"@bsl1", "@bsl2"})(d)
	bundletest.Set("rpk1", "change_size_limit", object{"net_lines": 300, "files": 10})(d) // not the imported package's
	bundletest.Set("pgr1", "phase", "ARCHITECTURE")(d)                                    // not the release's
	bundletest.Set("bsl2", "evidence", []any{"@ecr1"})(d)
	bundletest.Set("bsl2", "predecessor", object{"id": bundletest.ID("bsl", 9), "revision": 1, "sha256": strings.Repeat("9", 64)})(d)
	return d
}

// converted is what the graph of d becomes for a database that holds v, as a file of some revision.
func converted(t *testing.T, v *store.View, d bundletest.Draft, revision int64) *plan {
	t.Helper()
	dir, _ := d.Put(t)
	b, found, _ := bundle.Read(dir, bundle.Profile{{Producer: "planner", Reviewer: "reviewer"}})
	if len(found) > 0 {
		t.Fatal(found)
	}
	for i := range b.Files {
		if b.Files[i].Type == "PlanningGraph/v1" {
			b.Files[i].Revision = revision
		}
	}
	p := &plan{ctx: ctx, v: v, b: b}
	if p.record(p.of("PlanningGraph/v1")[0]); p.err != nil {
		t.Fatal(p.err)
	}
	return p
}

// keep writes what p made, with an event about a record, and is a copy of what db holds then.
func keep(t *testing.T, db *store.DB, p *plan, about ...store.Ref) *store.View {
	t.Helper()
	var events []store.Event
	for _, ref := range about {
		events = append(events, store.Event{ID: newID("evt"), Type: "t", TypeVersion: 1, Subject: ref})
	}
	n, path := int(time.Now().UnixNano()), filepath.Join(t.TempDir(), "copy")
	_, err := db.Write(ctx, store.Write{Command: store.Command{ID: bundletest.ID("cmd", n), Type: "test", TypeVersion: 1, Actor: bundletest.ID("act", 1), Correlation: "test", RequestDigest: strings.Repeat("b", 64)},
		Records: p.records, Names: p.names, Events: events})
	err = errors.Join(err, db.Copy(ctx, path))
	v, unopened := store.OpenView(ctx, path)
	if err = errors.Join(err, unopened); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Discard() })
	return v
}

func TestThePlansBasisIsMadeOnce(t *testing.T) {
	db, v := begin(t)
	d, plr := small(t), bundletest.ID("plr", 1)
	p := converted(t, v, d, 2)
	if len(p.found) != 0 || len(p.records) != 1 {
		t.Fatalf("%v %v", p.records, p.found)
	}
	rec := p.records[0]
	if rec["kind"] != "planning_record" || rec["id"] != plr || !same(rec["revision"], 1) || !same(rec["project"], named("project", bundletest.ID("prj", 1))) || rec["need"] != "n" || len(rec["nodes"].([]any)) != 3 {
		t.Errorf("%v", rec)
	}
	graph := p.of("PlanningGraph/v1")[0]
	file := store.Name{Name: name("file", graph.ID), Revision: 2, Digest: graph.Digest, ID: plr}
	if want := []store.Name{file, {Name: name("planning_record", plr), Revision: 4, ID: plr}}; !slices.Equal(p.names, want) {
		t.Errorf("the names are %v, not %v", p.names, want)
	}
	v = keep(t, db, p, store.Ref{Kind: "planning_record", ID: plr, Revision: 1})
	for revision := range int64(2) {
		if p := converted(t, v, d, 2+revision); len(p.records)+len(p.names)+len(p.found) != 0 {
			t.Errorf("the same record is saved again: %v %v %v", p.records, p.names, p.found)
		}
	}
	other := small(t)
	bundletest.Set("pgr1", "need", "another")(other)
	numbered := func(d bundletest.Draft, id string, revision int) bundletest.Draft {
		bundletest.Set("pgr1", "planning_record", object{"id": id, "revision": revision})(d)
		return d
	}
	refused := func(name, want string, d bundletest.Draft, revision int64) {
		if p := converted(t, v, d, revision); len(p.found) != 1 || p.found[0].Code != want || len(p.names) != 0 {
			t.Errorf("%s: %v %v", name, p.found, p.names)
		}
	}
	refused("other bytes", "changed-file", other, 2)
	refused("another need under the same revision", "changed-record", other, 3)
	refused("a new revision that says the same", "unchanged-record", numbered(small(t), plr, 5), 3)
	refused("a file of another record", "other-record", numbered(other, bundletest.ID("plr", 2), 5), 3)
	p = converted(t, v, numbered(other, plr, 5), 4)
	file.Revision, file.Digest = 4, p.of("PlanningGraph/v1")[0].Digest
	if len(p.records) != 1 || !same(p.records[0]["revision"], 2) || p.records[0]["need"] != "another" || !slices.Equal(p.names, []store.Name{file, {Name: name("planning_record", plr), Revision: 5, ID: plr}}) {
		t.Errorf("a changed record: %v %v", p.records, p.names)
	}
	v = keep(t, db, p, store.Ref{Kind: "planning_record", ID: plr, Revision: 2})
	refused("an earlier file", "older-file", numbered(small(t), plr, 6), 3)
	refused("an earlier Planning Record", "older-file", numbered(other, plr, 3), 5)
	if n, newest, err := v.Named(ctx, file.Name, 4); n != file || newest != 4 || err != nil {
		t.Errorf("its name gives %v %d %v", n, newest, err)
	}
	p = converted(t, v, small(t), 5)
	p.b.Project, p.found = bundletest.ID("prj", 2), nil
	if p.record(p.of("PlanningGraph/v1")[0]); p.found[0].Code != "other-project" {
		t.Errorf("another project's record: %v", p.found)
	}
}

// disk is storage that takes everything, while it isn't down.
type disk struct{ down *atomic.Bool }

func (d disk) Publish(context.Context, publication.Group, *r2transport.Ticket) error {
	if d.down != nil && d.down.Load() {
		return errors.New("no reply")
	}
	return nil
}
func (disk) Give(*r2transport.Ticket) {}
func (disk) Take(ctx context.Context, v *store.View, writes store.Size, had *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error) {
	return (*attempttest.Port)(nil).Take(ctx, v, writes, had)
}

type rig struct {
	*Importer
	db   *store.DB
	seen *query.Snapshot
	down *atomic.Bool
}

// importer imports into db, whose published copy is v.
func importer(t *testing.T, db *store.DB, v *store.View) *rig {
	t.Helper()
	seen := query.New(v)
	down := new(atomic.Bool)
	r := &rig{&Importer{Published: seen, Trusted: bundle.Profile{{Producer: "planner", Reviewer: "reviewer"}, {Producer: "another", Reviewer: "reviewer"}}}, db, seen, down}
	types, err := Types(), error(nil)
	maps.Copy(types, attention.Types())
	maps.Copy(types, findings.Types("test"))
	types["test"] = publication.Type{}
	if r.Lane, err = publication.New(ctx, db, disk{down}, r.seen, types, 7, t.TempDir(), disk{}); err != nil {
		t.Fatal(err)
	}
	return r
}

func command(n int) store.Command {
	return store.Command{ID: bundletest.ID("cmd", n), Actor: bundletest.ID("act", 1), Correlation: "test"}
}

// run imports d as command n.
func (r *rig) run(t *testing.T, n int, d bundletest.Draft) Answer {
	t.Helper()
	dir, _ := d.Put(t)
	a, err := r.Import(ctx, command(n), dir)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// read gives f the published copy.
func (r *rig) read(t *testing.T, f func(p *plan)) {
	t.Helper()
	if err := r.seen.Read(func(v *store.View) error { p := &plan{ctx: ctx, v: v}; f(p); return p.err }); err != nil {
		t.Fatal(err)
	}
}

// changed is a small plan with other words in it, each given after the one it replaces.
func changed(t *testing.T, words ...string) (d bundletest.Draft) {
	b, _ := json.Marshal(small(t))
	if err := json.Unmarshal([]byte(strings.NewReplacer(words...).Replace(string(b))), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestAPlanIsSaved(t *testing.T) {
	db, v := begin(t)
	r := importer(t, db, v)
	dir, digests := bundletest.Plan(t).Put(t)
	a, err := r.Import(ctx, command(1), dir)
	if err != nil || a.Disposition != publication.Released || len(a.Findings)+len(a.Notices) != 0 {
		t.Fatalf("%+v %v", a, err)
	}
	// Each ID and digest that isn't the plan's own gets a short name, in the order they are first met.
	short, got, sources := map[string]string{}, "", regexp.MustCompile(`[0-9a-f]{32,}`)
	files, _, _ := bundle.Read(dir, r.Trusted)
	r.read(t, func(p *plan) {
		for _, ref := range a.Changed {
			rec, _ := p.stored(ref.ID)
			b, _ := json.Marshal(rec)
			got += sources.ReplaceAllStringFunc(string(b), func(x string) string {
				if n := strings.TrimLeft(x, "0"); len(n) < 4 {
					return n
				} else if short[x] == "" {
					short[x] = fmt.Sprintf("~%d", len(short)+1)
				}
				return short[x]
			}) + "\n"
		}
		for _, f := range files.Files { // the database holds every file's exact bytes
			if b, err := p.v.Body(ctx, f.Digest); err != nil || string(b) != string(f.Raw) {
				t.Errorf("%s: %q %v", f.ID, b, err)
			}
		}
	})
	if want, _ := os.ReadFile("testdata/saved.txt"); got != string(want) {
		t.Errorf("other records than in testdata/saved.txt:\n%s", got)
	}
	b, _, _ := bundle.Read(dir, r.Trusted)
	r.read(t, func(p *plan) {
		p.b = b
		for _, other := range []object{{"revision": json.Number("2")}, {"sha256": strings.Repeat("9", 64)}} {
			ref := object{"id": bundletest.Name("ecr1"), "revision": json.Number("1"), "sha256": digests["ecr1"]}
			_, raw := p.find(ref)
			maps.Copy(ref, other)
			if r, wrong := p.find(ref); raw == nil || wrong != nil || r.ID != "" {
				t.Errorf("found with another %v: %v %s", other, r, wrong)
			}
		}
	})
	db, v = begin(t)
	r = importer(t, db, v)
	r.run(t, 1, small(t))
	if a := r.run(t, 2, small(t)); a.Disposition != publication.Released || len(a.Changed) != 1 {
		t.Errorf("the same bundle again: %+v", a)
	}
	next := changed(t, "rpk2", "rpk4") // it brings the first package again, which is held from another bundle
	if a := r.run(t, 3, next); a.Disposition != publication.Released || len(a.Changed) != 2 || a.Changed[0].Kind != "review_package" {
		t.Errorf("the next package: %+v", a)
	}
	dir, _ = next.Put(t)
	if _, err := r.Import(ctx, command(1), dir); !errors.Is(err, publication.ErrConflict) {
		t.Errorf("another bundle under the same command: %v", err)
	}
	later := r.run(t, 4, changed(t, "pgr1", "pgr3", `"revision":4`, `"revision":5`, `"need":"n"`, `"need":"m"`, "rpk1", "rpk6", "rpk2", "rpk5", "rel1", "rel3", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6"))
	r.read(t, func(p *plan) {
		if rec, _ := p.stored(later.Changed[slices.IndexFunc(later.Changed, func(r store.Ref) bool { return r.Kind == "ledger_event" })-1].ID); !strings.Contains(fmt.Sprint(rec["files"]), "record:"+fmt.Sprint(exact(store.Ref{Kind: "planning_record", ID: bundletest.ID("plr", 1), Revision: 2}))) {
			t.Errorf("the package of a later Planning Record: %v", rec)
		}
	})
	if is := Types()[ImportType]; is.Shares(ImportType) || !is.Shares("another") {
		t.Error("an import waits for earlier imports, whose records it uses, and for nothing else")
	}
}

func TestARefusedPlanSavesNothing(t *testing.T) {
	db, v := begin(t)
	r := importer(t, db, v)
	n := 0
	refused := func(want string, d bundletest.Draft) {
		t.Helper()
		n++
		a := r.run(t, n, d)
		if a.Disposition != publication.Rejected || a.Rejection.Reason != "INVALID_CONTENT" || len(a.Changed) != 0 || !strings.Contains(fmt.Sprint(a.Findings), want) || !strings.Contains(a.Rejection.Detail, want) {
			t.Errorf("%s: %+v", want, a)
		}
	}
	for want, change := range map[string]func(bundletest.Draft){
		"graph, got 2": func(d bundletest.Draft) { d["pgr2"] = d["pgr1"] },
		"graph, got 0": func(d bundletest.Draft) {
			delete(d, "pgr1")
			bundletest.Set("rpk1", "inputs", []any{"@ecr1"})(d)
			bundletest.Set("bsl1", "members", []any{"@ecr1"})(d)
			bundletest.Set("bsl2", "members", []any{"@ecr1"})(d)
			bundletest.Set("bsl3", "members", []any{"@ecr1"})(d)
		},
		"came from, got 2":                 func(d bundletest.Draft) { d["rpk4"] = d["rpk2"] },
		"came from, got 0":                 bundletest.Without("rpk2"),
		"revision-too-large":               bundletest.Set("pgr1", "planning_record", object{"id": bundletest.ID("plr", 1), "revision": json.Number("9223372036854775808")}),
		"1.blockers: a blocker":            bundletest.Set("vt1", "blockers", []any{"a blocker"}),
		"Work Items need one, got 2":       func(d bundletest.Draft) { d["bsl4"] = d["bsl1"] },
		"1.changes: it names":              bundletest.Set("bsl1", "changes", []any{"a change"}),
		"1.evidence: it names":             bundletest.Set("bsl1", "evidence", []any{"@pgr1"}),
		"1: it releases a Planning Record": bundletest.Set("rel1", "planning_record", object{"id": bundletest.ID("plr", 2), "revision": 4}),
		"a revision of one, that":          bundletest.Set("rel1", "planning_record", object{"id": bundletest.ID("plr", 1), "revision": 3}),
		"1.predecessor: neither":           bundletest.Set("bsl1", "predecessor", object{"id": bundletest.ID("bsl", 9), "revision": 1, "sha256": strings.Repeat("9", 64)}),
		"no checklist \"another/v1\"":      bundletest.Set("bsl1", "profiles", []any{"another/v1"}),
		"under the key \"R1\"":             func(d bundletest.Draft) { d["bsl1"]["obligations"].([]any)[0].(object)["key"] = "R1" },
		"does not fit 64 bits":             bundletest.Set("rel1", "budget", object{"attempts": json.Number("9223372036854775808"), "worker_minutes": 1}),
	} {
		d := small(t)
		change(d)
		refused(want, d)
	}
	wait := func(condition string) func(bundletest.Draft) {
		return bundletest.Set("wi1", "dependencies", []any{object{"work_item": "#wi2", "condition": condition}})
	}
	for want, change := range map[string]func(bundletest.Draft){
		"1.repository: the project has no repository": bundletest.Set("wi1", "repository", "owner/other"),
		"Work Items need one, got 0":                  bundletest.Set("bsl1", "baseline_kind", "DESIGN"),
		"1: neither this bundle nor Factory has":      bundletest.Set("wi1", "consumers", []any{bundletest.ID("wi", 9)}),
		"1.dependencies[1]: it waits for": func(d bundletest.Draft) {
			wait("PR integrated")(d)
			l := d["wi1"]["dependencies"].([]any)
			d["wi1"]["dependencies"] = append(l, l[0])
		},
		`"merged" can never be met`:            wait("PR integrated; merged"),
		`"profile qualified" can never be met`: wait("profile qualified"),
		`"target validated" can never be met`: func(d bundletest.Draft) {
			wait("target validated")(d)
			bundletest.Set("wi2", "validation_targets", []any{})(d)
		},
	} {
		d := bundletest.Plan(t)
		change(d)
		refused(want, d)
	}
	d := bundletest.Plan(t)
	d["wi1"]["predicted_size"].(object)["exception"] = "one table"
	delete(d["bsl2"], "scope")
	if a := r.run(t, 49, d); len(a.Notices) != 1 || len(a.Findings) != 1 || a.Rejection.Detail != "1 findings: "+a.Findings[0].String() || !strings.Contains(a.Rejection.Detail, "scope") {
		t.Errorf("a bundle that is refused as it is read: %+v", a)
	}
	if many := said(make([]bundle.Diagnostic, 25)); !strings.HasPrefix(many, "25 ") || strings.Count(many, ";") != 19 {
		t.Errorf("many findings are stored as %s", many)
	}
	if a, err := r.Import(ctx, command(50), t.TempDir()); err != nil || a.Disposition != "" || len(a.Findings) != 1 {
		t.Errorf("no bundle: %+v %v", a, err)
	}
	dir, _ := small(t).Put(t)
	_ = os.Remove(filepath.Join(dir, "rpk2"))
	if a, err := r.Import(ctx, command(48), dir); err != nil || a.Disposition != publication.Rejected || !strings.Contains(a.Rejection.NextAction, "bring back a file that is missing") {
		t.Errorf("a plan with a missing file: %+v %v", a, err)
	}
	r.read(t, func(p *plan) {
		if rec, _ := p.stored(bundletest.ID("plr", 1)); rec != nil {
			t.Errorf("a refused plan left %v", rec)
		}
	})
	r.run(t, 51, small(t))
	// Its Planning Record is made before the package is refused.
	refused("changed-file", changed(t, "pgr1", "pgr3", `"revision":4`, `"revision":5`, `"need":"n"`, `"need":"m"`))
	r.read(t, func(p *plan) {
		if rec, _ := p.stored(bundletest.ID("plr", 1)); rec["need"] != "n" {
			t.Errorf("a refused plan changed its record: %v", rec)
		}
		if n, _ := p.newest(name("file", bundletest.Name("pgr3")), 1); n.ID != "" {
			t.Errorf("a refused plan saved a name: %v", n)
		}
	})
	dir, _ = small(t).Put(t)
	raw, _ := os.ReadFile(filepath.Join(dir, "bundle.json"))
	_ = os.WriteFile(filepath.Join(dir, "bundle.json"), []byte(strings.ReplaceAll(string(raw), bundletest.ID("prj", 1), bundletest.ID("prj", 3))), 0o600)
	if a, err := r.Import(ctx, command(52), dir); err != nil || len(a.Findings) != 1 || !strings.Contains(a.Rejection.Detail, "unknown-project") {
		t.Errorf("another project: %+v %v", a, err)
	}
}

// published is the current record with this ID in the published copy.
func (r *rig) published(t *testing.T, id string) (rec object) {
	t.Helper()
	r.read(t, func(p *plan) { rec, _ = p.stored(id) })
	return rec
}

// kinds lists the records that a changed, as "kind revision".
func kinds(a Answer) (out []string) {
	for _, r := range a.Changed {
		if r.Kind != "ledger_event" {
			out = append(out, fmt.Sprint(r.Kind, " ", r.Revision))
		}
	}
	return out
}

func TestABundleHasALimit(t *testing.T) {
	db, v := begin(t)
	r, d, size := importer(t, db, v), small(t), 0
	bundletest.Set("rpk2", "split_rule", "x")(d)
	dir, digests := d.Put(t)
	for file := range digests {
		b, _ := os.ReadFile(filepath.Join(dir, file))
		size += len(b)
	}
	for n, want := range []publication.Disposition{publication.Rejected, publication.Released} { // of a byte more, and of 8 MiB
		bundletest.Set("rpk2", "split_rule", strings.Repeat("x", 8<<20-size+2-n))(d)
		a := r.run(t, n+1, d)
		if a.Disposition != want || n == 0 && (!strings.Contains(a.Rejection.Detail, "too-large") || r.published(t, bundletest.ID("plr", 1)) != nil) {
			t.Errorf("%d: %+v", n, a)
		}
	}
}

// write saves records as something else than an import does.
func (r *rig) write(t *testing.T, n int, records ...map[string]any) {
	t.Helper()
	w := store.Write{Records: records}
	for i, rec := range records {
		if kind := text(rec["kind"]); store.NeedsEvent(kind) {
			at, _ := rec["revision"].(json.Number).Int64()
			w.Events = append(w.Events, store.Event{ID: bundletest.ID("evt", 10*n+i), Type: "t", TypeVersion: 1, Subject: store.Ref{Kind: kind, ID: text(rec["id"]), Revision: at}})
		}
	}
	c := command(n)
	c.Type, c.TypeVersion, c.RequestDigest = "test", 1, strings.Repeat("b", 64)
	if a, err := r.Lane.Submit(ctx, c, func(*store.View) (store.Write, error) { return w, nil }); err != nil || a.Disposition != publication.Released {
		t.Fatalf("%+v %v", a, err)
	}
}

// advance saves the next revision of a record, with these members changed.
func (r *rig) advance(t *testing.T, n int, id string, members object) {
	t.Helper()
	rec := r.published(t, id)
	was, _ := rec["revision"].(json.Number).Int64()
	maps.Copy(rec, members)
	rec["revision"] = json.Number(fmt.Sprint(was + 1))
	r.write(t, n, rec)
}

// Each plan here has a package of its own, says much twice, and is the same as the first but for what a change makes different.
func TestALaterPlan(t *testing.T) {
	db, v := begin(t)
	r, n := importer(t, db, v), 0
	set, vt, saved := bundletest.Set, bundletest.ID("vt", 1), publication.Released
	run := func(want publication.Disposition, what string, changes ...func(bundletest.Draft)) Answer {
		t.Helper()
		d := small(t)
		set("rpk1", "inputs", []any{"@ecr1"})(d)                                                                                 // or no bundle could have a later graph beside this package
		d["bsl1"]["obligations"] = append(d["bsl1"]["obligations"].([]any), object{"key": "R2", "statement": "Two hosts agree"}) // whose node doesn't apply
		for name, list := range map[string]string{"bsl1": "thresholds members profiles obligations", "vt1": "scenarios requirements"} {
			for _, list := range strings.Fields(list) {
				d[name][list] = slices.Concat(d[name][list].([]any), d[name][list].([]any))
			}
		}
		d["vt1"]["requirements"] = append(d["vt1"]["requirements"].([]any), "OB1")
		d["bsl1"]["members"] = append(d["bsl1"]["members"].([]any), object{"id": bundletest.ID("bsl", 9), "revision": 1, "sha256": strings.Repeat("9", 64)})
		d["rpk3"], n = d["rpk2"], n+1
		delete(d, "rpk2")
		for _, change := range append(changes, set("rpk3", bundletest.Revision, n)) {
			change(d)
		}
		a := r.run(t, n, d)
		if got := fmt.Sprint(kinds(a)); a.Disposition != want || want == saved && got != "["+what+"review_package 1]" || want != saved && (len(a.Changed) > 1 || !strings.Contains(a.Rejection.Detail, what)) {
			t.Fatalf("plan %d changed %s: %+v", n, got, a)
		}
		return a
	}
	second := set("bsl2", bundletest.Revision, 2)
	first := run(saved, "planning_record 1 phase_release 1 design_baseline 1 requirement 1 requirement 1 requirement 1 validation_target 1 policy 1 constraint 1 constraint 1 delivery_baseline 1 review_package 1 ", second)
	unsaved := func(a Answer, want string) {
		t.Helper()
		at := slices.IndexFunc(a.Changed, func(r store.Ref) bool { return r.Kind == "ledger_event" })
		if rec := r.published(t, a.Changed[at-1].ID); fmt.Sprint(rec["unsaved"]) != "["+want+"an estimate correction a product baseline]" {
			t.Errorf("the package says that it lacks %v", rec["unsaved"])
		}
	}
	unsaved(first, "a member of the delivery baseline that neither the bundle nor Factory holds ")
	if rec := r.published(t, first.Changed[4].ID); rec["statement"] != "Two hosts agree" || rec["applicability"] != "NOT_APPLICABLE" {
		t.Errorf("the obligation hides that its node doesn't apply: %v", rec)
	}
	// An earlier revision of a design baseline is a record beside the later one.
	run(saved, "design_baseline 1 ", set("bsl2", "scope", "earlier"))
	if rec := r.published(t, first.Changed[2].ID); rec["scope"] != "s" || !same(rec["revision"], 1) {
		t.Errorf("the later baseline became %v", rec)
	}
	run(publication.Rejected, "changed-file", second, set("bsl2", "scope", "earlier"))
	unsaved(run(saved, "", second, set("rpk3", "change_size_limit", object{"net_lines": 300, "files": 15})), "a change size limit that isn't the saved delivery baseline's ")
	// The target goes on, and stays where it is until the plan changes it.
	r.advance(t, 90, vt, object{"state": "NOT_REQUIRED", "basis": "b", "policy": object{"kind": "policy", "id": bundletest.ID("pol", 1), "revision": 1}})
	unsaved(run(saved, "", second), "")
	target, at := []func(bundletest.Draft){second, set("vt1", "version_set", []any{object{"repository": "owner/name", "commit": strings.Repeat("5", 40)}})}, 0
	for name, value := range map[string]any{"capability": "c", "intended_behavior": "c", "configuration": "c", "scenarios": []any{"c"}, "requirements": []any{"R1"}} {
		at++
		target = append(target, set("vt1", bundletest.Revision, at+1), set("vt1", name, value))
		a := run(saved, fmt.Sprintf("validation_target %d ", at+2), target...)
		unsaved(a, "the versions that a Validation Target was planned against ")
		if rec, pack := r.published(t, vt), r.published(t, a.Changed[1].ID); rec["state"] != "PENDING_VALIDATION" || rec["basis"] != nil || !strings.Contains(fmt.Sprint(pack["files"]), fmt.Sprint(exact(store.Ref{Kind: "validation_target", ID: vt, Revision: int64(at + 2)}))) {
			t.Errorf("another %s: %v in %v", name, rec, pack["files"])
		}
	}
	run(publication.Rejected, "older-file", second)
	// An obligation that says something else is a revision of its requirement. The first baseline keeps the exact one it named.
	without, more := func(d bundletest.Draft) { delete(d, "vt1") }, set("bsl1", "obligations", []any{object{"key": "OB1", "statement": "More"}, object{"key": "R2", "statement": "Two hosts agree"}})
	run(saved, "requirement 2 delivery_baseline 1 ", second, without, more, set("bsl1", bundletest.Revision, 2))
	run(publication.Rejected, "older-file", second, without)
	ref := func(file string) (out object) {
		r.read(t, func(p *plan) {
			n, _ := p.newest(name("file", bundletest.Name(file)), 1)
			out = object{"id": bundletest.Name(file), "revision": json.Number("1"), "sha256": n.Digest}
		})
		return out
	}
	// A later Planning Record changes neither an earlier release nor what is in the same words. In another Planning Record they are others.
	run(saved, "planning_record 2 requirement 2 delivery_baseline 1 ", func(d bundletest.Draft) {
		b, _ := json.Marshal(d)
		graph, _ := json.Marshal(ref("pgr1"))
		_ = json.Unmarshal(bytes.ReplaceAll(bytes.ReplaceAll(b, []byte(`"@pgr1"`), graph), []byte("NOT_"), nil), &d)
		d["pgr3"] = d["pgr1"]
		delete(d, "pgr1")
		set("pgr3", "need", "m")(d)
		set("pgr3", "planning_record", object{"id": bundletest.ID("plr", 1), "revision": 5})(d)
	}, second, without, more, set("bsl1", bundletest.Revision, 3))
	another := func(d bundletest.Draft) {
		clear(d)
		maps.Copy(d, changed(t, "rpk1", "rpk6", "rel1", "rel3", "pgr1", "pgr2", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6", "rpk2", "rpk3", bundletest.ID("plr", 1), bundletest.ID("plr", 2)))
	}
	target[0] = another // and the target's file as Factory holds it
	run(publication.Rejected, "other-record "+vt, target...)
	run(publication.Rejected, "other-record "+vt, append(target, set("vt1", bundletest.Revision, at+2))...)
	run(publication.Rejected, "other-record "+bundletest.Name("bsl1"), another, without, func(d bundletest.Draft) { d["bsl1"] = d["bsl4"]; delete(d, "bsl4") }, set("bsl1", bundletest.Revision, 9), set("rpk3", "inputs", []any{"@bsl1", "@bsl5"}))
	run(saved, "planning_record 1 phase_release 1 design_baseline 1 requirement 1 constraint 1 constraint 1 delivery_baseline 1 review_package 1 ", another, without)
	release, graph, wrong := ref("rel1"), ref("pgr1"), ref("rel1")
	wrong["sha256"] = "x"
	r.read(t, func(p *plan) {
		p.b.Project = bundletest.ID("prj", 1)
		if got := p.refer("", "phase_release", release); len(p.found) != 0 || !same(got, exact(first.Changed[1])) {
			t.Errorf("an earlier import's release is %v %v", got, p.found)
		}
		p.refer("", "delivery_baseline", release)
		p.refer("", "phase_release", wrong)
		p.refs = map[string]store.Ref{p.graph.ID: {ID: bundletest.ID("plr", 2)}} // which can't have the first plan's baseline, unchanged
		p.place(bundle.File{ID: bundletest.Name("bsl1"), Revision: 3}, "delivery_baseline", "")
		if r, _ := p.find(graph); len(p.found) != 3 || p.found[2].Code != "other-record" || r.ID != "" {
			t.Errorf("found as another kind, by other bytes, by another plan, or a Planning Record that can change: %v", p.found)
		}
	})
}

// A key is one plan's, and a policy the project's: the same statement is the same policy, whatever another plan's key says.
func TestAPolicyIsTheProjects(t *testing.T) {
	for says, made := range map[string]int{"Three hosts": 1, "One host": 0} {
		db, v := begin(t)
		r, with := importer(t, db, v), []string{`"policies":["no paid API"]`, `"policies":["C1","no paid API"]`}
		a := r.run(t, 1, changed(t, with...))
		b := r.run(t, 2, changed(t, append(with, "One host", says, "rpk1", "rpk6", "rel1", "rel3", "pgr1", "pgr2", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6", "rpk2", "rpk3", "vt1", "vt2", bundletest.ID("plr", 1), bundletest.ID("plr", 2))...))
		r.read(t, func(p *plan) {
			first, _ := p.newest(name("pol", bundletest.ID("prj", 1), "One host"), 1)
			second, _ := p.newest(name("pol", bundletest.ID("prj", 1), says), 1)
			one, revision := p.stored(first.ID)
			if a.Disposition != publication.Released || strings.Count(fmt.Sprint(kinds(b)), "policy ") != made || revision != 1 || one["statement"] != "One host" || second.ID == "" {
				t.Errorf("%s: %v beside %v, after %+v", says, second, one, b)
			}
		})
	}
}

func TestEachPackageIsCompared(t *testing.T) {
	db, v := begin(t)
	r := importer(t, db, v)
	r.run(t, 1, small(t))
	earlier, imported := changed(t, "rpk2", "rpk3"), small(t) // the first is a new package, beside a held one with other bytes
	bundletest.Set("rpk1", "split_rule", "another")(earlier)
	bundletest.Set("rpk2", "split_rule", "another")(imported)
	for n, d := range []bundletest.Draft{earlier, imported} {
		name := fmt.Sprintf("rpk%d", n+1)
		if a := r.run(t, n+2, d); a.Disposition != publication.Rejected || len(a.Findings) == 0 || a.Findings[0].Code != "changed-file" || a.Findings[0].Path != bundletest.Name(name) {
			t.Errorf("other bytes of %s: %+v", name, a)
		}
	}
	dir, digests := imported.Put(t) // as revision 2, they are a package of their own
	raw, _ := os.ReadFile(filepath.Join(dir, "bundle.json"))
	_ = os.WriteFile(filepath.Join(dir, "bundle.json"), regexp.MustCompile(`("path":"rpk2","refs":\[\],"revision":)1`).ReplaceAll(raw, []byte("${1}2")), 0o600)
	a, err := r.Import(ctx, command(50), dir)
	r.read(t, func(p *plan) {
		one, newest := p.newest(name("file", bundletest.Name("rpk2")), 1)
		two, _ := p.newest(one.Name, 2)
		if err != nil || a.Disposition != publication.Released || newest != 2 || two.ID == one.ID || two.Digest != digests["rpk2"] || a.Changed[0] != (store.Ref{Kind: "review_package", ID: two.ID, Revision: 1}) {
			t.Errorf("revision 2 of a package's file is %+v beside %+v: %+v %v", two, one, a, err)
		}
	})
}

// beside is the small plan with a package and baselines of its own.
func beside(t *testing.T, pack string, words ...string) bundletest.Draft {
	return changed(t, append(words, "rpk1", "rpk6", "rel1", "rel3", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6", "rpk2", pack)...)
}

func TestAPackageComesAgain(t *testing.T) {
	db, v := begin(t)
	r, d := importer(t, db, v), small(t)
	dir, _ := d.Put(t)
	none := "no evaluation is of exactly this package"
	first := r.run(t, 1, d)
	was := r.published(t, first.Package)
	if first.Producer != "" || first.Unknown != none || !slices.Equal(first.Unsaved, []string{"an estimate correction", "a product baseline"}) || was["kind"] != "review_package" {
		t.Fatalf("%+v", first)
	}
	again := func(n int, producer, unknown string, evaluations int) {
		t.Helper()
		a := r.run(t, n, d)
		now := r.published(t, first.Package)
		if a.Package != first.Package || a.Producer != producer || a.Unknown != unknown || len(kinds(a)) != 1 || len(now["evaluations"].([]any)) != evaluations {
			t.Fatalf("import %d: %+v", n, a)
		}
		for _, name := range []string{"evaluations", "producer", "unknown_producer", "revision"} {
			delete(now, name)
			delete(was, name)
		}
		if !same(now, was) {
			t.Errorf("import %d changed the package: %v", n, now)
		}
	}
	d["qev1"] = bundletest.Evaluation(t, "@bsl2", "another") // not of the package
	again(2, "", none, 1)
	d["qev2"] = bundletest.Evaluation(t, "@rpk2", "planner")
	again(3, "planner", "", 2)
	delete(d, "qev2")
	d["qev3"] = bundletest.Evaluation(t, "@rpk2", "another")
	again(4, "", `its evaluations name different producers: "planner" and "another"`, 3)
	if a := r.run(t, 5, d); a.Disposition != publication.Released || len(kinds(a)) != 0 || a.Package != first.Package {
		t.Errorf("nothing new: %+v", a)
	}
	a, err := r.Import(ctx, command(1), dir)
	a.Sequence = first.Sequence // the last published one, which goes on
	if err != nil || !reflect.DeepEqual(a, first) {
		t.Errorf("the first command again: %+v %v, not %+v", a, err, first)
	}
	refused := func(n int, want string, d bundletest.Draft) {
		t.Helper()
		if a := r.run(t, n, d); a.Disposition != publication.Rejected || !strings.Contains(fmt.Sprint(a.Findings), want) {
			t.Errorf("import %d isn't refused as %s: %+v", n, want, a)
		}
	}
	bundletest.Set("qev1", "method", "another")(d)
	refused(6, "changed-file "+bundletest.Name("qev1"), d)
	delete(d, "qev1")
	bundletest.Set("vt1", bundletest.Revision, 2)(d)
	refused(7, "changed-file "+bundletest.Name("vt1")+": Factory holds this package already", d)
	// An evaluation of an earlier package counts there too.
	d = small(t)
	d["rpk4"] = d["rpk2"]
	delete(d, "rpk2")
	d["qev2"] = bundletest.Evaluation(t, "@rpk1", "planner")
	refused(8, "changed-file "+bundletest.Name("qev2"), d)
	d["qev2"][bundletest.Revision] = 2
	a = r.run(t, 9, d)
	if got := fmt.Sprint(kinds(a)); got != "[review_package 2 review_package 1]" || a.Unknown != none || r.published(t, a.Changed[0].ID)["producer"] != "planner" {
		t.Errorf("an earlier package is judged again: %s %+v", got, a)
	}
	// A revision of the graph's file that leaves the Planning Record as it was is only in its package's list.
	d = beside(t, "rpk5")
	bundletest.Set("pgr1", bundletest.Revision, 2)(d)
	if a := r.run(t, 10, d); a.Disposition != publication.Released || kinds(a)[0] != "phase_release 1" {
		t.Errorf("another revision of the graph's file: %+v", a)
	}
	bundletest.Set("pgr1", "need", "another")(d)
	refused(11, "changed-file "+bundletest.Name("pgr1"), d)
	dir, _ = d.Put(t)
	r.read(t, func(p *plan) { // a package is another revision's too, and no evaluation of that one counts
		p.b, _, _ = bundle.Read(dir, r.Trusted)
		one := p.of("ReviewPackage/v1")[0]
		p.b.Files = append(p.b.Files, bundle.File{ID: bundletest.Name("qev1"), Type: "QualityEvaluation/v1", Content: object{"subject": object{"id": one.ID, "revision": 2, "sha256": one.Digest}, "producer": "planner"}})
		rec := object{"source": source(one.ID, one.Revision, one.Digest), "evaluations": []any{}}
		if p.judge(rec, true); rec["unknown_producer"] != none {
			t.Errorf("an evaluation of another revision: %v", rec)
		}
	})
}

// A new package keeps every evaluation in the bundle, and comes again also after a later plan.
func TestAPackageKeepsItsEvaluations(t *testing.T) {
	db, v := begin(t)
	r, d := importer(t, db, v), small(t)
	d["qev1"], d["qev2"], d["qev3"] = bundletest.Evaluation(t, "@bsl2", "another"), bundletest.Evaluation(t, "@rpk2", "planner"), bundletest.Evaluation(t, "@rpk2", "planner")
	a := r.run(t, 1, d)
	dir, _ := d.Put(t)
	r.read(t, func(p *plan) {
		pack, _ := p.stored(a.Package)
		p.b, _, _ = bundle.Read(dir, r.Trusted)
		for i, f := range p.of("QualityEvaluation/v1") {
			if raw, err := p.v.Body(ctx, text(pack["evaluations"].([]any)[i].(object)["artifact"].(object)["digest"])); !bytes.Equal(raw, f.Raw) {
				t.Errorf("%s is saved as %s, %v", f.ID, raw, err)
			}
		}
		n, _ := p.newest(name("file", bundletest.Name("rpk1")), 1)
		earlier, _ := p.stored(n.ID)
		if all := pack["evaluations"].([]any); a.Producer != "planner" || len(all) != 3 || all[0].(object)["reviewer"] != "reviewer" || len(earlier["evaluations"].([]any)) != 0 {
			t.Errorf("%+v, with %v beside %v", a, all, earlier)
		}
		if n, _ := p.newest(name("file", bundletest.Name("vt1")), 1); n.ID != bundletest.ID("vt", 1) {
			t.Errorf("the target's file is found as %v", n)
		}
	})
	b := r.run(t, 2, changed(t, "pgr1", "pgr3", `"revision":4`, `"revision":5`, `"need":"n"`, `"need":"m"`, "rpk1", "rpk6", "rpk2", "rpk5", "rel1", "rel3", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6"))
	delete(d, "qev1")
	if a = r.run(t, 3, d); b.Disposition != publication.Released || a.Disposition != publication.Released || len(kinds(a)) != 0 {
		t.Errorf("after %+v, the first package again: %+v", b, a)
	}
}

// A file's first saved revision may be any, and still says whose it is.
func TestAFileStaysItsRecords(t *testing.T) {
	db, v := begin(t)
	r, first, other := importer(t, db, v), small(t), beside(t, "rpk4", bundletest.ID("plr", 1), bundletest.ID("plr", 2))
	bundletest.Set("pgr1", bundletest.Revision, 2)(first)
	bundletest.Set("pgr1", bundletest.Revision, 3)(other)
	delete(other, "vt1")
	if a, b := r.run(t, 1, first), r.run(t, 2, other); a.Disposition != publication.Released || !strings.Contains(fmt.Sprint(b.Findings), "other-record") {
		t.Errorf("%+v %+v", a, b)
	}
}

func TestAWorkItemKeepsItsParts(t *testing.T) {
	five, six := strings.Repeat("5", 40), strings.Repeat("6", 64)
	code, two := object{"path": "a", "commit": five, "draft": six}, object{"kind": "work_item", "id": bundletest.ID("wi", 2)}
	draft := object{"sha256": six, "commit": five, "lines_added": 3, "lines_removed": 1, "files": 1}
	for name, basis := range map[string][2]object{
		"a trial":           {{"rests_on": "TRIAL", "code": []any{code, code}, "draft": draft}, {"rests_on": "TRIAL", "code": []any{code}, "draft": draft}},
		"read code":         {{"rests_on": "READ", "code": []any{code}}, {"rests_on": "READ", "code": []any{code}}},
		"a planned":         {{"rests_on": "ASSUMED", "planned": []any{"#wi2", "#wi2"}}, {"rests_on": "ASSUMED", "planned": []any{two}}},
		"read, and planned": {{"rests_on": "ASSUMED", "code": []any{code}, "planned": []any{"#wi2"}}, {"rests_on": "ASSUMED", "code": []any{code}, "planned": []any{two}}},
	} {
		db, v := begin(t)
		r, d := importer(t, db, v), bundletest.Plan(t)
		size := func(basis object) object {
			lines, files := object{"low": 1, "expected": 2, "high": 3}, object{"low": 1, "expected": 1, "high": 2}
			return object{"net_lines": lines, "files": files, "basis": basis, "exception": "one table"}
		}
		for member, value := range map[string]any{"predicted_size": size(basis[0]), "divided_from": bundletest.ID("wi", 9), "consumers": []any{"#wi2", "#wi2"}, "validation_targets": []any{"#vt1", "#vt1"},
			"predicted_footprint": []any{"a", "a"}, "collision_keys": []any{"b", "a", "b"}, "dependencies": []any{object{"work_item": "#wi2", "condition": "PR integrated; target validated"}}} {
			bundletest.Set("wi1", member, value)(d)
		}
		bundletest.Set("wi2", "collision_keys", []any{"a", "b"})(d)
		if a := r.run(t, 1, d); a.Disposition != publication.Released {
			t.Fatalf("%s: %+v", name, a)
		}
		one, other := r.published(t, bundletest.ID("wi", 1)), r.published(t, bundletest.ID("wi", 2))
		for member, want := range map[string]any{"state": "PROPOSED", "predicted_size": size(basis[1]), "divided_from": object{"kind": "work_item", "id": bundletest.ID("wi", 9)}, "enables": []any{two},
			"validation_targets": []any{object{"kind": "validation_target", "id": bundletest.ID("vt", 1)}}, "predicted_footprint": []any{"a"}, "lane": other["lane"]} {
			if !same(one[member], want) {
				t.Errorf("%s: %s is %v, not %v", name, member, one[member], want)
			}
		}
	}
	db, v := begin(t)
	r := importer(t, db, v)
	d := bundletest.Plan(t)
	d["wi1"]["predicted_size"].(object)["basis"] = object{"planned": []any{"#wi2"}}
	dir, _ := d.Put(t)
	b, _, _ := bundle.Read(dir, r.Trusted)
	r.read(t, func(p *plan) { // a command may be tried again, so a try changes nothing in the bundle
		for range 2 {
			if p = (&plan{ctx: ctx, v: p.v, b: b}); p.run() == (store.Ref{}) || len(p.found) > 0 {
				t.Errorf("another try: %v", p.found)
			}
		}
		for _, other := range [][3]string{{bundletest.ID("prj", 3), "owner", "name"}, {bundletest.ID("prj", 1), "another", "name"}} {
			if id, err := p.v.Repository(ctx, other[0], other[1], other[2]); id != "" || err != nil {
				t.Errorf("the repository of %v: %s %v", other, id, err)
			}
		}
	})
	b.Files[slices.IndexFunc(b.Files, func(f bundle.File) bool { return f.ID == bundletest.ID("wi", 1) })].Content["to_divide"] = object{}
	r.read(t, func(p *plan) { // the check of a bundle may refuse a mark by itself
		if p.b = b; p.run() == (store.Ref{}) || len(p.found) != 1 || p.found[0].Code != "to-divide" {
			t.Errorf("a marked item: %v", p.found)
		}
	})
}

// Items that share only some collision keys have two lanes, and the name of each lane says that item's keys. Each dependency is a record of its own.
func TestWorkItemsKeepTheirKeysAndDependencies(t *testing.T) {
	db, v := begin(t)
	r, d := importer(t, db, v), bundletest.Plan(t)
	id := func(n int) string { return bundletest.ID("wi", n) }
	d["wi3"], d["xen3"] = maps.Clone(d["wi2"]), d["xen2"]
	bundletest.Set("wi3", "execution_envelope", "#xen3")(d)
	bundletest.Set("est1", "work_items", []any{"@wi1", "@wi2", "@wi3"})(d)
	bundletest.Set("rpk2", "inputs", []any{"@bsl1", "@bsl2", "@wi1", "@wi2", "@wi3"})(d)
	on := func(n int) any { return object{"work_item": fmt.Sprintf("#wi%d", n), "condition": "PR integrated"} }
	bundletest.Set("wi1", "dependencies", []any{on(2), on(3)})(d)
	bundletest.Set("wi2", "dependencies", []any{on(3)})(d)
	bundletest.Set("wi1", "collision_keys", []any{"store", "schema"})(d)
	bundletest.Set("wi2", "collision_keys", []any{"store"})(d)
	bundletest.Set("wi3", "collision_keys", []any{})(d)
	bundletest.Set("wi3", "projection", []any{object{"provider": "github", "subject": "an issue"}})(d)
	a := r.run(t, 1, d)
	if a.Disposition != publication.Released || !slices.Contains(a.Unsaved, "a provider projection") {
		t.Fatalf("%+v", a)
	}
	r.read(t, func(p *plan) {
		for n, keys := range map[int][]string{1: {"schema", "store"}, 2: {"store"}, 3: {id(3)}} {
			lane, _ := p.newest(name(append([]string{"lan", bundletest.ID("repo", 1)}, keys...)...), 1)
			if rec, _ := p.stored(id(n)); lane.ID == "" || !same(rec["lane"], named("lane", lane.ID)) {
				t.Errorf("item %d is in %v, and the lane of %q is %q", n, rec["lane"], keys, lane.ID)
			}
		}
		var waits []string
		for _, one := range a.Changed {
			if rec, _ := p.stored(one.ID); one.Kind == "work_item_dependency" {
				waits = append(waits, fmt.Sprint(rec["work_item"].(object)["id"], " ", rec["prerequisite"].(object)["id"]))
			}
		}
		slices.Sort(waits)
		if want := []string{id(1) + " " + id(2), id(1) + " " + id(3), id(2) + " " + id(3)}; !slices.Equal(waits, want) {
			t.Errorf("saved are the dependencies %v, not %v", waits, want)
		}
	})
}

func TestARevisedPlan(t *testing.T) {
	db, v := begin(t)
	r, n, one, two := importer(t, db, v), 0, bundletest.ID("wi", 1), bundletest.ID("wi", 2)
	first, now := map[string]int{"wi1": 1, "wi2": 1}, map[string]func(bundletest.Draft){}
	with := func(changes ...func(bundletest.Draft)) bundletest.Draft {
		d := next(bundletest.Plan(t))
		for _, name := range []string{"wi1", "wi2"} {
			bundletest.Set(name, bundletest.Revision, first[name])(d)
			if now[name] != nil {
				now[name](d)
			}
		}
		n++
		for _, change := range append(changes, bundletest.Set("rpk4", bundletest.Revision, n), bundletest.Set("est1", bundletest.Revision, n)) {
			change(d)
		}
		return d
	}
	saved := func(want string, changes ...func(bundletest.Draft)) Answer {
		t.Helper()
		a := r.run(t, n+1, with(changes...))
		if got := strings.Join(kinds(a), " "); a.Disposition != publication.Released || !strings.HasSuffix(got, want+"review_package 1") || want == "" && len(kinds(a)) != 1 {
			t.Fatalf("plan %d changed %s, not %s: %+v", n, got, want, a)
		}
		return a
	}
	refused := func(want string, changes ...func(bundletest.Draft)) {
		t.Helper()
		if a := r.run(t, n+1, with(changes...)); a.Disposition != publication.Rejected || !strings.Contains(fmt.Sprint(a.Findings), want) || len(a.Changed) != 0 {
			t.Errorf("plan %d: want %s, got %+v", n, want, a)
		}
	}
	revise := func(name, member string, value any) func(bundletest.Draft) {
		return func(d bundletest.Draft) {
			bundletest.Set(name, bundletest.Revision, first[name]+1)(d)
			bundletest.Set(name, member, value)(d)
		}
	}
	saved("delivery_baseline 1 review_package 1 ")
	saved("")
	// While the first item is PROPOSED, each of its members can change, and then change back.
	size := bundletest.Plan(t)["wi1"]["predicted_size"].(object)
	size["exception"] = "one table"
	outcomes := func(member string) any { // with one of them changed in this member
		list := bundletest.Plan(t)["wi1"]["outcomes"].([]any)
		list[0].(object)[member] = "another"
		return list
	}
	parts := []struct {
		member string
		value  any
		saves  string
	}{
		{"goal", "another", ""}, {"justification", "j", ""}, {"requirements", []any{"R1"}, ""}, {"constraints", []any{"C1"}, ""}, {"predicted_footprint", []any{"b"}, ""},
		{"collision_keys", []any{"b"}, ""}, {"predicted_size", size, ""}, {"divided_from", bundletest.ID("wi", 9), ""}, {"consumers", []any{"#wi2"}, ""}, {"validation_targets", []any{}, ""},
		{"design", []any{"C4"}, "implementation_envelope "}, {"outcomes", outcomes("statement"), ""}, {"outcomes", outcomes("verification"), "verification_plan "},
	}
	was, items := bundletest.Plan(t)["wi1"], 1
	for i, part := range parts {
		for _, value := range []any{part.value, was[part.member]} {
			items++
			want := fmt.Sprintf("work_item %d ", items)
			a := r.run(t, n+1, with(revise("wi1", part.member, value)))
			if got := strings.Join(kinds(a), " "); a.Disposition != publication.Released || !strings.HasSuffix(got, want+"review_package 1") || !strings.Contains(got, part.saves) {
				t.Fatalf("part %d, %s: changed %s, not %s: %+v", i, part.member, got, want, a)
			}
			first["wi1"]++
		}
	}
	parts = append(parts, parts[0])
	parts[len(parts)-1].member, parts[len(parts)-1].value = "probes", []any{"another"}
	saved("verification_plan 4 ", revise("wi1", "probes", []any{"another"})) // which the item doesn't name
	first["wi1"]++
	saved("verification_plan 5 ", revise("wi1", "probes", was["probes"]))
	first["wi1"]++
	refused("dropped-dependency "+one+".dependencies: Factory holds a dependency on "+two, revise("wi1", "dependencies", []any{}))
	refused("older-file "+one, bundletest.Set("wi1", bundletest.Revision, 1))
	refused("changed-file "+one, bundletest.Set("wi1", "goal", "another"))
	saved("work_item 2 work_item_dependency 2 ", revise("wi2", "kind", "SLICE"))
	first["wi2"], now["wi2"] = 2, bundletest.Set("wi2", "kind", "SLICE")
	for _, name := range []string{"wi1", "wi2", "xen1"} {
		refused("other-record "+bundletest.Name(name), func(d bundletest.Draft) {
			b, _ := json.Marshal(d)
			clear(d)
			_ = json.Unmarshal([]byte(strings.NewReplacer("rpk1", "rpk6", "rel1", "rel3", "pgr1", "pgr2", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6", bundletest.ID("plr", 1), bundletest.ID("plr", 2)).Replace(string(b))), &d)
			bundletest.Set("wi1", bundletest.Revision, first["wi1"]+1)(d)
			bundletest.Set("wi2", bundletest.Revision, first["wi2"]+1)(d)
		})
	}
	// The first item starts. What it waits for can still change.
	r.advance(t, 1000, one, object{"state": "READY"})
	begun := r.published(t, one)
	saved("")
	saved("work_item 3 ", revise("wi2", "goal", "again"))
	first["wi2"], now["wi2"] = 3, func(d bundletest.Draft) { d["wi2"]["kind"], d["wi2"]["goal"] = "SLICE", "again" }
	if held := r.published(t, one); !same(held, begun) || text(held["state"]) != "READY" {
		t.Errorf("the started item became %v", held)
	}
	for _, part := range parts {
		refused("not-proposed "+one+": it is READY", revise("wi1", part.member, part.value))
	}
	on := func(condition string) []any { return []any{object{"work_item": "#wi2", "condition": condition}} }
	refused("not-proposed "+one, revise("wi1", "dependencies", on("target validated")))
	refused("dropped-dependency", revise("wi1", "dependencies", []any{}))
	refused("not-proposed "+one, bundletest.Set("xen1", "storage", "2 GiB"), bundletest.Set("xen1", bundletest.Revision, 2))
	refused("not-proposed "+two, func(d bundletest.Draft) {
		r.advance(t, 1001, two, object{"state": "IMPLEMENTING"})
	}, revise("wi2", "goal", "later"))
	refused("not-proposed "+two, revise("wi2", "kind", "ENABLER"))
	refused("not-proposed "+two, revise("wi2", "dependencies", []any{object{"work_item": bundletest.Name("wi3"), "condition": "PR integrated"}}), more("wi3"))
	// A new baseline adds an item that waits for the started one, which stays under its own.
	wider := func(d bundletest.Draft) {
		b, _ := json.Marshal(d)
		clear(d)
		_ = json.Unmarshal([]byte(strings.NewReplacer("rpk1", "rpk6", "rel1", "rel3", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6").Replace(string(b))), &d)
		more("wi3")(d)
		for _, name := range []string{"wi1", "wi2"} {
			bundletest.Set(name, bundletest.Revision, first[name]+1)(d)
		}
		bundletest.Set("wi3", "dependencies", []any{object{"work_item": "#wi1", "condition": "PR integrated"}})(d)
		bundletest.Set("bsl4", "scope", "wider")(d)
	}
	saved("work_item 1 work_item_dependency 1 delivery_baseline 1 review_package 1 ", wider)
	three := r.published(t, bundletest.ID("wi", 3))
	if held := r.published(t, one); !same(held, begun) || same(three["delivery_baseline"], begun["delivery_baseline"]) || three["state"] != "PROPOSED" {
		t.Errorf("the started item is %v, and the new one %v", held, three)
	}
	refused("not-proposed "+one, wider, bundletest.Set("xen1", "storage", "2 GiB"), bundletest.Set("xen1", bundletest.Revision, 2))
	dir, _ := with().Put(t)
	b, _, _ := bundle.Read(dir, r.Trusted)
	b.Project = bundletest.ID("prj", 2)
	r.read(t, func(p *plan) {
		p.b = b
		if p.run(); !strings.Contains(fmt.Sprint(p.found), "other-project "+one) {
			t.Errorf("another project's Work Item: %v", p.found)
		}
	})
}

// more adds a Work Item like the first one, that waits for nothing.
func more(name string) func(bundletest.Draft) {
	return func(d bundletest.Draft) {
		d[name] = maps.Clone(d["wi1"])
		delete(d[name], bundletest.Revision)
		bundletest.Set(name, "dependencies", []any{})(d)
		bundletest.Set(name, "execution_envelope", "#xen3")(d)
		d["xen3"] = d["xen2"]
		d["est1"]["work_items"] = append(d["est1"]["work_items"].([]any), "@"+name)
		d["rpk4"]["inputs"] = append(d["rpk4"]["inputs"].([]any), "@"+name)
	}
}

// An item that is still PROPOSED comes under a later plan's baseline, and each of its dependencies stays.
func TestAProposedItemMoves(t *testing.T) {
	db, v := begin(t)
	r, d, on := importer(t, db, v), next(bundletest.Plan(t)), []any{}
	more("wi3")(d)
	for _, name := range []string{"#wi1", "#wi2"} {
		on = append(on, object{"work_item": name, "condition": "PR integrated"})
	}
	bundletest.Set("wi3", "dependencies", on)(d)
	first := r.run(t, 1, d)
	was := r.published(t, bundletest.ID("wi", 3))
	raw, _ := json.Marshal(d)
	var later bundletest.Draft
	_ = json.Unmarshal([]byte(strings.NewReplacer("rpk1", "rpk6", "rel1", "rel3", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6", "rpk4", "rpk5").Replace(string(raw))), &later)
	for _, name := range []string{"wi1", "wi2", "wi3", "est1"} { // their files name the baseline
		bundletest.Set(name, bundletest.Revision, 2)(later)
	}
	a := r.run(t, 2, later)
	now := r.published(t, bundletest.ID("wi", 3))
	if first.Disposition != publication.Released || a.Disposition != publication.Released || same(now["delivery_baseline"], was["delivery_baseline"]) || now["state"] != "PROPOSED" || !same(now["revision"], 2) {
		t.Errorf("%+v, then %+v: %v became %v", first, a, was, now)
	}
	bundletest.Set("rpk5", bundletest.Revision, 2)(later)
	bundletest.Set("wi3", bundletest.Revision, 3)(later)
	bundletest.Set("est1", bundletest.Revision, 3)(later)
	bundletest.Set("wi3", "dependencies", on[1:])(later)
	if a := r.run(t, 3, later); !strings.Contains(fmt.Sprint(a.Findings), "dropped-dependency") || !strings.Contains(fmt.Sprint(a.Findings), bundletest.ID("wi", 1)+", and can't") {
		t.Errorf("without its first dependency: %+v", a)
	}
}

func TestALaterPlanAddsAWorkItem(t *testing.T) {
	db, v := begin(t)
	r, d := importer(t, db, v), bundletest.Plan(t)
	bundletest.Set("rpk2", "proposed_release", "DELIVERY_PLANNING")(d) // before EXECUTION, an item needs no size
	bundletest.Set("wi1", "collision_keys", []any{})(d)
	bundletest.Set("wi2", "predicted_size", nil)(d)
	bundletest.Set("xen1", bundletest.Revision, 2)(d)
	if a := r.run(t, 1, d); a.Disposition != publication.Released {
		t.Fatalf("%+v", a)
	}
	one, two := r.published(t, bundletest.ID("wi", 1)), r.published(t, bundletest.ID("wi", 2))
	if same(one["lane"], two["lane"]) || two["predicted_size"] != nil {
		t.Errorf("items that collide with nothing, one without a size: %v %v", one, two)
	}
	later := next(d)
	later["wi3"] = later["wi1"]
	bundletest.Without("wi1", "wi2", "xen2")(later)
	bundletest.Set("est1", "work_items", []any{"@wi3"})(later)
	bundletest.Set("est1", bundletest.Revision, 2)(later)
	for member, value := range map[string]any{"consumers": []any{bundletest.ID("wi", 1)}, "dependencies": []any{}, "predicted_size": nil} {
		bundletest.Set("wi3", member, value)(later)
	}
	bundletest.Set("rpk4", "inputs", []any{"@bsl1", "@bsl2", "@wi3"})(later)
	for i, want := range []string{"older-file " + bundletest.ID("xen", 1) + ": Factory holds revision 2 of it", "changed-file " + bundletest.ID("xen", 1) + ": Factory holds other bytes under this ID and revision"} {
		bundletest.Set("xen1", bundletest.Revision, i+1)(later)
		bundletest.Set("xen1", "storage", "2 GiB")(later)
		if a := r.run(t, i+2, later); fmt.Sprint(a.Findings) != "["+want+"]" {
			t.Errorf("an envelope with other words: %+v", a)
		}
	}
	bundletest.Set("xen1", "storage", "1 GiB")(later)
	if a := r.run(t, 4, later); a.Disposition != publication.Released {
		t.Fatalf("%+v", a)
	}
	three := r.published(t, bundletest.ID("wi", 3))
	if want := []any{object{"kind": "work_item", "id": bundletest.ID("wi", 1)}}; !same(three["enables"], want) || !same(three["delivery_baseline"], one["delivery_baseline"]) ||
		!same(three["execution_envelope"], one["execution_envelope"]) || !same(one, r.published(t, bundletest.ID("wi", 1))) {
		t.Errorf("a new item for one that Factory holds: %v", three)
	}
	db, v = begin(t)
	alone := small(t)
	bundletest.Without("bsl1")(alone)
	bundletest.Set("rpk2", "inputs", []any{"@bsl2"})(alone)
	if a := importer(t, db, v).run(t, 1, alone); a.Disposition != publication.Released {
		t.Errorf("a plan without a delivery baseline and Work Items: %+v", a)
	}
}

// next is d with a package of its own.
func next(d bundletest.Draft) bundletest.Draft {
	d["rpk4"] = d["rpk2"]
	delete(d, "rpk2")
	delete(d, "qev1")
	return d
}

// A database that can't be read is an error, and no reason against the plan.
func TestAFailedReadIsAnError(t *testing.T) {
	db, v := begin(t)
	p, path := converted(t, v, small(t), 1), filepath.Join(t.TempDir(), "damaged")
	bad := small(t) // a plan that is refused, once the database can be read
	delete(bad, "rpk2")
	err := db.Copy(ctx, path)
	raw, _ := sql.Open("sqlite", path)
	_, undamaged := raw.Exec("UPDATE record_content SET bytes = x'7b' WHERE kind = 'project'")
	damaged, unopened := store.OpenView(ctx, path)
	if err = errors.Join(err, undamaged, raw.Close(), unopened); err != nil {
		t.Fatal(err)
	}
	q := &plan{ctx: ctx, v: damaged, b: p.b}
	if q.run(); q.err == nil || len(q.found)+len(q.records) != 0 {
		t.Errorf("a damaged record: %v %v %v", q.err, q.found, q.records)
	}
	r, plans := importer(t, db, damaged), map[int]bundletest.Draft{1: small(t), 2: bad}
	for n, d := range plans {
		dir, _ := d.Put(t)
		a, err := r.Import(ctx, command(n), dir)
		if _, saved, _ := r.Lane.Result(ctx, command(n).ID); err == nil || saved || a.Disposition != "" {
			t.Fatalf("an import that can't read: %+v %v, saved: %v", a, err, saved)
		}
	}
	r = importer(t, db, v)
	if a, b := r.run(t, 1, plans[1]), r.run(t, 2, plans[2]); a.Disposition != publication.Released || b.Disposition != publication.Rejected {
		t.Errorf("the same commands again: %+v %+v", a, b)
	}
	damaged.Discard() // and now it is closed
	db, _ = begin(t)
	err = db.Copy(ctx, path+"2")
	raw, _ = sql.Open("sqlite", path+"2")
	_, undamaged = raw.Exec("UPDATE record_content SET bytes = x'7b' WHERE kind = 'repository'") // which is read only by its name
	unnamed, unopened := store.OpenView(ctx, path+"2")
	if err = errors.Join(err, undamaged, raw.Close(), unopened); err != nil {
		t.Fatal(err)
	}
	defer unnamed.Discard()
	dir, _ := bundletest.Plan(t).Put(t)
	q.b, _, _ = bundle.Read(dir, r.Trusted)
	q = &plan{ctx: ctx, v: unnamed, b: q.b}
	if q.run(); q.err == nil {
		t.Errorf("a damaged repository: %v %v", q.err, q.found)
	}
	for name, read := range map[string]func(p *plan){"all": func(p *plan) { p.run() }, "a name": func(p *plan) { p.newest("n", 1) }, "a record": func(p *plan) { p.stored(p.b.Project) },
		"what an item waits for": func(p *plan) { p.dependencies(bundle.File{Content: object{"dependencies": []any{}}}, "", nil, false) }} {
		q = &plan{ctx: ctx, v: damaged, b: p.b}
		if read(q); q.err == nil || len(q.found)+len(q.records) != 0 {
			t.Errorf("%s: %v %v %v", name, q.err, q.found, q.records)
		}
	}
}

func TestSharedContentStays(t *testing.T) {
	_, v := begin(t)
	dir, _ := small(t).Put(t)
	path := filepath.Join(dir, "bundle.json")
	raw, _ := os.ReadFile(path)
	entry := regexp.MustCompile(`\{"id":"pgr_0{31}1","path".*?"sha256":"\w+"\}`).FindString(string(raw))
	err := os.WriteFile(path, []byte(strings.Replace(string(raw), entry, entry+","+strings.Replace(entry, "1", "8", 1), 1)), 0o600)
	b, found, _ := bundle.Read(dir, bundle.Profile{{Producer: "planner", Reviewer: "reviewer"}})
	p := &plan{ctx: ctx, v: v, b: b}
	graphs := p.of("PlanningGraph/v1")
	if len(graphs) != 2 {
		t.Fatalf("%d graphs: %v %v", len(graphs), err, found)
	}
	before := fmt.Sprint(graphs[1])
	if p.record(graphs[0]); len(p.records) != 1 || fmt.Sprint(graphs[1]) != before {
		t.Errorf("the other file with these bytes became %v", graphs[1])
	}
}

// A second project's plan with the first one's files is refused, each record once, and changes nothing of the first.
func TestAnotherProjectsRecords(t *testing.T) {
	db, v := begin(t)
	r := importer(t, db, v)
	first := r.run(t, 1, bundletest.Plan(t))
	var before, after []object
	records := func(into *[]object) {
		for _, ref := range first.Changed {
			if ref.Kind != "ledger_event" {
				*into = append(*into, r.published(t, ref.ID))
			}
		}
	}
	records(&before)
	second := func(b []byte) []byte {
		return bytes.ReplaceAll(b, []byte(bundletest.ID("prj", 1)), []byte(bundletest.ID("prj", 2)))
	}
	var d bundletest.Draft
	b, _ := json.Marshal(next(bundletest.Plan(t)))
	_ = json.Unmarshal(second(b), &d)
	for _, name := range []string{"wi1", "wi2", "est1"} { // which say their project, so their bytes are others
		bundletest.Set(name, bundletest.Revision, 2)(d)
	}
	dir, _ := d.Put(t)
	raw, _ := os.ReadFile(filepath.Join(dir, "bundle.json"))
	_ = os.WriteFile(filepath.Join(dir, "bundle.json"), second(raw), 0o600)
	a, err := r.Import(ctx, command(2), dir)
	if err != nil || a.Disposition != publication.Rejected {
		t.Fatalf("%+v %v", a, err)
	}
	for _, name := range []string{"plr", "xen", "wi", "vt"} { // the plan names these records itself
		if n := strings.Count(fmt.Sprint(a.Findings), "other-project "+bundletest.ID(name, 1)+":"); n != 1 {
			t.Errorf("%s is said %d times: %v", name, n, a.Findings)
		}
	}
	if records(&after); fmt.Sprint(before) != fmt.Sprint(after) {
		t.Error("a record of the first project changed")
	}
}
