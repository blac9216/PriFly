package admission

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx = context.Background()

// begin is a database with a project and its policy.
func begin(t *testing.T) (*store.DB, *store.View) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "factory.db")
	err := store.Create(ctx, path, bundletest.ID("fac", 1), "v-test", time.Now)
	db, unopened := store.Open(ctx, path)
	if err = errors.Join(err, unopened); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	none, prj := []any{}, bundletest.ID("prj", 1)
	return db, keep(t, db, &plan{records: []map[string]any{
		{"kind": "project", "schema_version": 1, "id": prj, "revision": 1, "name": "p", "system_boundary": "b", "owner": named("actor", bundletest.ID("act", 1)), "allowed_routes": none,
			"baseline_policy": object{"kind": "policy", "id": bundletest.ID("pol", 1), "revision": 1}, "documentation_locations": none, "validation_environments": none, "standards_profiles": none},
		{"kind": "policy", "schema_version": 1, "id": bundletest.ID("pol", 1), "revision": 1, "project": named("project", prj), "statement": "s"}}}, store.Ref{Kind: "project", ID: prj, Revision: 1})
}

// small is a plan without a delivery baseline and Work Items.
func small(t *testing.T) bundletest.Draft {
	d := bundletest.Plan(t)
	bundletest.Without("wi1", "wi2", "est1", "xen1", "xen2", "vt1", "bsl1", "qev1")(d)
	bundletest.Set("rpk2", "inputs", []any{"@bsl2"})(d)
	return d
}

// converted is what d becomes for a database that holds v, with its graph at a revision.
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
	if p.run(); p.err != nil {
		t.Fatal(p.err)
	}
	return p
}

// keep writes what p made, with an event about a record, and is a copy of what db holds then.
func keep(t *testing.T, db *store.DB, p *plan, about store.Ref) *store.View {
	t.Helper()
	n, path := int(time.Now().UnixNano()), filepath.Join(t.TempDir(), "copy")
	_, err := db.Write(ctx, store.Write{Command: store.Command{ID: bundletest.ID("cmd", n), Type: "test", TypeVersion: 1, Actor: bundletest.ID("act", 1), Correlation: "test", RequestDigest: strings.Repeat("b", 64)},
		Records: p.records, Names: p.names, Events: []store.Event{{ID: bundletest.ID("evt", n), Type: "t", TypeVersion: 1, Subject: about}}})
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
	p := converted(t, v, d, 1)
	if len(p.found) != 3 || p.found[0].Code != "unsaved-record" || len(p.records) != 1 {
		t.Fatalf("%v %v", p.records, p.found)
	}
	rec := p.records[0]
	if rec["kind"] != "planning_record" || rec["id"] != plr || !same(rec["revision"], 1) || !same(rec["project"], named("project", bundletest.ID("prj", 1))) || rec["need"] != "n" || len(rec["nodes"].([]any)) != 3 {
		t.Errorf("%v", rec)
	}
	graph := p.of("PlanningGraph/v1")[0]
	file := store.Name{Name: name("file", graph.ID), Revision: 1, Digest: graph.Digest, ID: plr}
	if want := []store.Name{file, {Name: name("planning_record", plr), Revision: 4, ID: plr}}; !slices.Equal(p.names, want) {
		t.Errorf("the names are %v, not %v", p.names, want)
	}
	v = keep(t, db, p, store.Ref{Kind: "planning_record", ID: plr, Revision: 1})
	for revision := range int64(2) {
		if p := converted(t, v, d, 1+revision); len(p.records)+len(p.names) != 0 || len(p.found) != 3 {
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
		if p := converted(t, v, d, revision); p.found[len(p.found)-1].Code != want || len(p.names) != 0 {
			t.Errorf("%s: %v %v", name, p.found, p.names)
		}
	}
	refused("other bytes", "changed-file", other, 1)
	refused("another need under the same revision", "changed-record", other, 2)
	refused("a new revision that says the same", "unchanged-record", numbered(small(t), plr, 5), 2)
	refused("a file of another record", "other-record", numbered(other, bundletest.ID("plr", 2), 5), 2)
	p = converted(t, v, numbered(other, plr, 5), 3)
	file.Revision, file.Digest = 3, p.of("PlanningGraph/v1")[0].Digest
	if len(p.records) != 1 || !same(p.records[0]["revision"], 2) || p.records[0]["need"] != "another" || !slices.Equal(p.names, []store.Name{file, {Name: name("planning_record", plr), Revision: 5, ID: plr}}) {
		t.Errorf("a changed record: %v %v", p.records, p.names)
	}
	v = keep(t, db, p, store.Ref{Kind: "planning_record", ID: plr, Revision: 2})
	refused("an earlier file", "older-file", numbered(small(t), plr, 6), 2)
	refused("an earlier Planning Record", "older-file", numbered(other, plr, 3), 4)
	if n, newest, err := v.Named(ctx, file.Name, 3); n != file || newest != 3 || err != nil {
		t.Errorf("its name gives %v %d %v", n, newest, err)
	}
	p = converted(t, v, small(t), 4)
	p.b.Project, p.found = bundletest.ID("prj", 2), nil
	if p.record(p.of("PlanningGraph/v1")[0]); p.found[0].Code != "other-project" {
		t.Errorf("another project's record: %v", p.found)
	}
}

func TestWhatFactoryCannotSaveYet(t *testing.T) {
	_, v := begin(t)
	for want, change := range map[string]func(bundletest.Draft){
		"want-one-graph":     func(d bundletest.Draft) { d["pgr2"] = d["pgr1"] },
		"want-one-package":   func(d bundletest.Draft) { d["rpk4"] = d["rpk2"] },
		"revision-too-large": bundletest.Set("pgr1", "planning_record", object{"id": bundletest.ID("plr", 1), "revision": json.Number("9223372036854775808")}),
	} {
		d := small(t)
		change(d)
		if p := converted(t, v, d, 1); !slices.ContainsFunc(p.found, func(f bundle.Diagnostic) bool { return f.Code == want }) || len(p.records) != 0 {
			t.Errorf("%s: %v %v", want, p.found, p.records)
		}
	}
	p := converted(t, v, small(t), 1)
	p.b.Project, p.found, p.records = bundletest.ID("prj", 2), nil, nil
	if p.run(); len(p.found) != 1 || p.found[0].Code != "unknown-project" || len(p.records) != 0 {
		t.Errorf("another project: %v %v", p.found, p.records)
	}
	d := bundletest.Plan(t)
	d["qev1"] = bundletest.Evaluation(t, "@rpk2", "planner")
	whole := fmt.Sprint(converted(t, v, d, 1).found)
	for _, kind := range later {
		if !strings.Contains(whole, kind) {
			t.Errorf("%s is not refused: %s", kind, whole)
		}
	}
}

// A database that can't be read is an error, and no reason against the plan.
func TestAFailedReadIsAnError(t *testing.T) {
	db, v := begin(t)
	p, path := converted(t, v, small(t), 1), filepath.Join(t.TempDir(), "damaged")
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
	damaged.Discard() // and now it is closed
	for name, read := range map[string]func(p *plan){"all": (*plan).run, "a name": func(p *plan) { p.newest("n", 1) }, "a record": func(p *plan) { p.stored(p.b.Project) }} {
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
