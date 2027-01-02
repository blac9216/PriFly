package admission

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// releases is a database with an imported plan, whose package may be released.
type releases struct {
	*rig
	*Releaser
	saved []store.Ref // by the import
	n     int
	now   time.Time
}

func ready(t *testing.T) (r *releases, pkg string) { return releasable(t, bundletest.Plan(t)) }

func releasable(t *testing.T, d bundletest.Draft) (r *releases, pkg string) {
	t.Helper()
	db, v := begin(t)
	r = &releases{rig: importer(t, db, v), n: 200, now: time.Date(2026, 12, 29, 14, 0, 0, 0, time.FixedZone("x", 7200))}
	r.Releaser = &Releaser{Lane: r.rig.Lane, Published: r.rig.Published, Trusted: r.rig.Trusted, Folder: t.TempDir(), Now: func() time.Time { return r.now },
		Desk: &attention.Desk{Lane: r.rig.Lane, Now: func() time.Time { return r.now }}, Actor: bundletest.ID("act", 7),
		Spent: func(_ context.Context, _ *store.View, initiative string) (Budget, error) {
			if initiative != bundletest.ID("ini", 1) {
				return Budget{}, errors.New("spent in " + initiative)
			}
			return Budget{3, 270}, nil
		}}
	a := r.run(t, 1, d)
	if a.Package == "" {
		t.Fatal(a.Findings)
	}
	r.saved = a.Changed
	return r, a.Package
}

// wrong checks a package again, and fails unless that says what is wrong with it.
func (r *releases) wrong(t *testing.T, pkg, want string) {
	t.Helper()
	g, err := r.gate(ctx, pkg)
	if err == nil {
		err = r.Releaser.Published.Read(func(v *store.View) error {
			graph, err := g.check(ctx, v, false)
			if err == nil && graph["kind"] != "planning_record" {
				t.Error(graph)
			}
			return err
		})
	}
	var why *refusal
	if errors.As(err, &why) {
		err = errors.New("refused: " + why.detail + "; " + why.next)
	}
	if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
		t.Errorf("%v, want %q", err, want)
	}
	if left, _ := os.ReadDir(r.Folder); len(left) > 0 {
		t.Error("files are left over", left)
	}
}

func TestAPackageIsCheckedAgain(t *testing.T) {
	r, pkg := ready(t)
	r.wrong(t, pkg, "")
	r.wrong(t, bundletest.ID("pkg", 9), `refused: Factory holds no package "`+bundletest.ID("pkg", 9)+`"; correct the plan or what is asked for`)
	r.wrong(t, bundletest.ID("prj", 1), "holds no package")
	was := r.Releaser.Trusted
	r.Releaser.Trusted = bundle.Profile{}
	r.wrong(t, pkg, "the package no longer passes its checks: 1 findings: ")
	r.Releaser.Trusted = was
	const resolved = "refused: a Finding that blocks the package isn't resolved: fnd_"
	item := store.Ref{Kind: "work_item", ID: bundletest.ID("wi", 1), Revision: 1}
	project := store.Ref{Kind: "project", ID: bundletest.ID("prj", 1), Revision: 1}
	other := r.published(t, item.ID)
	other["id"] = bundletest.ID("wi", 9)
	r.write(t, 49, other)
	wi := func(n int) any { return exact(store.Ref{Kind: "work_item", ID: bundletest.ID("wi", n), Revision: 1}) }
	for n, c := range []struct { // which Finding stops the package
		about          store.Ref
		proposal, want string
		blocks         []any
	}{
		{item, "CURRENT_CORRECTION", resolved, nil},
		{item, "FOLLOW_UP", resolved, []any{wi(9), wi(2)}},
		{project, "FOLLOW_UP", resolved, []any{wi(1)}},
		{item, "FOLLOW_UP", "", nil},          // a later improvement stops nothing
		{item, "FOLLOW_UP", "", []any{wi(9)}}, // and neither does what blocks only another package
		{project, "PLANNING_CHANGE", "", nil},
	} {
		f := r.finding(t, pkg, 70+n, c.about)
		f["proposal"], f["treatment"], f["hold_reason"], f["reconsideration"] = c.proposal, "HELD", "h", "r"
		if c.proposal == "CURRENT_CORRECTION" {
			f["work_item"] = named("work_item", item.ID)
		}
		if c.want != "" {
			c.want += text(f["id"])[4:]
		}
		r.write(t, 50+3*n, f)
		if c.blocks != nil { // its newest revision counts
			r.advance(t, 51+3*n, text(f["id"]), object{"blocks": c.blocks})
		}
		r.wrong(t, pkg, c.want)
		r.advance(t, 52+3*n, text(f["id"]), object{"treatment": "RESOLVED", "closure": object{"authority": named("actor", command(1).Actor), "rationale": "r", "evidence": f["evidence"]}})
		r.wrong(t, pkg, "")
	}
	d := bundletest.Plan(t)
	d["rpk3"] = d["rpk2"]
	bundletest.Without("rpk2", "qev1")(d)
	revise(d, "vt1", 2, "configuration", "two hosts")
	if a := r.run(t, 2, d); a.Disposition != publication.Released {
		t.Fatalf("%+v", a)
	}
	r.wrong(t, pkg, "Factory holds revision 2 of "+bundletest.ID("vt", 1))
}

// A Finding stops the package if it is about a record of its plan, and not if it is about another plan's or the project's.
func TestWhatAPackageBrought(t *testing.T) {
	r, pkg := ready(t)
	item, ids, open := r.published(t, bundletest.ID("wi", 1)), "", []object{}
	item["id"] = bundletest.ID("wi", 9)
	others, kinds := []object{item}, []string{"requirement", "constraint", "implementation_envelope", "verification_plan", "work_item_dependency"}
	for n, ref := range r.saved[:slices.IndexFunc(r.saved, func(ref store.Ref) bool { return ref.Kind == "ledger_event" })] {
		open = append(open, r.finding(t, pkg, 100+n, ref))
		if ref.Kind != "policy" {
			ids += " " + text(open[len(open)-1]["id"])
		}
		if i := slices.Index(kinds, ref.Kind); i >= 0 {
			other := r.published(t, ref.ID)
			if kinds[i], other["id"] = "", bundletest.ID(ref.ID[:3], 9); other["work_item"] != nil {
				other["work_item"] = named("work_item", text(item["id"]))
			}
			others = append(others, other)
			open = append(open, r.finding(t, pkg, 200+n, store.Ref{Kind: ref.Kind, ID: text(other["id"]), Revision: 1}))
		}
	}
	r.write(t, 50, others...)
	r.write(t, 51, open...)
	r.wrong(t, pkg, "isn't resolved:"+ids+"; Resolve it")
}

func TestAPackageOfNobodysIsntReleased(t *testing.T) {
	r, _ := ready(t)
	d := bundletest.Plan(t)
	bundletest.Set("rpk2", "split_rule", "another package")(d)
	bundletest.Set("qev1", bundletest.Revision, 2)(d)
	bundletest.Set("qev1", "subject", "@wi1")(d)
	d["rpk3"] = d["rpk2"]
	delete(d, "rpk2")
	r.wrong(t, r.run(t, 2, d).Package, "who made the package isn't known: no evaluation is of exactly this package; Import an evaluation")
}

// A package is checked before the lane is entered, and may change until then.
func TestAPackageChangedWhileItWasChecked(t *testing.T) {
	r, pkg := ready(t)
	g, err := r.gate(ctx, pkg)
	if err != nil {
		t.Fatal(err)
	}
	d := bundletest.Plan(t)
	d["qev2"] = bundletest.Evaluation(t, "@rpk2", "another")
	r.run(t, 2, d)
	for _, running := range []bool{false, true} { // a budget is of exactly this package too
		if err := r.Releaser.Published.Read(func(v *store.View) error {
			_, err := g.check(ctx, v, running)
			return err
		}); err == nil || *err.(*refusal) != (refusal{reason: "STALE_REVISION", detail: "package " + pkg + " has changed", next: "ask for the release again, and read what it shows then"}) {
			t.Error(running, err)
		}
	}
}

// newer imports a newer revision of the plan, with more changes.
func (r *releases) newer(t *testing.T, n int, more ...func(bundletest.Draft)) (pkg string) {
	t.Helper()
	b, _ := json.Marshal(bundletest.Plan(t))
	var d bundletest.Draft
	_ = json.Unmarshal([]byte(strings.NewReplacer("pgr1", "pgr3", "rpk1", "rpk6", "rpk2", "rpk4", "rel1", "rel3", "bsl1", "bsl4", "bsl2", "bsl5", "bsl3", "bsl6").Replace(string(b))), &d)
	revise(d, "wi1", 2, "goal", "another")
	for name, revision := range map[string]int{"wi2": 2, "est1": 2, "qev1": 9} { // each names what is another file now
		bundletest.Set(name, bundletest.Revision, revision)(d)
	}
	for _, change := range more {
		change(d)
	}
	a := r.run(t, n, d)
	if a.Disposition != publication.Released {
		t.Fatalf("%+v", a)
	}
	return a.Package
}

// finding is an open one about a record.
func (r *releases) finding(t *testing.T, pkg string, n int, about store.Ref) object {
	t.Helper()
	b, err := os.ReadFile("../store/testdata/records/finding.json")
	var file struct{ Valid []object }
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err = errors.Join(err, d.Decode(&file)); err != nil {
		t.Fatal(err)
	}
	var plan object
	for _, one := range r.published(t, pkg)["files"].([]any) {
		if ref, _ := at(one, "record").(object); ref["kind"] == "planning_record" {
			plan = ref
		}
	}
	f := file.Valid[5] // an event reports it
	delete(f, "provenance")
	f["id"], f["revision"], f["subject"], f["scopes"], f["violated"] = bundletest.ID("fnd", n), json.Number("1"), exact(about), []any{plan}, []any{exact(store.Ref{Kind: "policy", ID: bundletest.ID("pol", 1), Revision: 1})}
	f["evidence"] = []any{r.published(t, pkg)["manifest"]}
	f["producer"] = object{"source_event": named("ledger_event", r.saved[len(r.saved)-1].ID)}
	return f
}

// A package whose bundle can't be put together whole is refused, and the refusal says what is missing.
func TestAPackageThatIsntHeldWhole(t *testing.T) {
	r, pkg := ready(t)
	rec := r.published(t, pkg)
	list, file := text(at(rec, "manifest", "digest")), text(at(rec["files"].([]any)[0], "artifact", "digest"))
	wants := map[string]string{
		"DELETE FROM artifact_blob WHERE digest = '" + list + "'": `refused: the package can't be put together whole: Factory no longer holds "bundle.json", SHA-256 ` + list + "; Import a new package",
		"DELETE FROM artifact_blob WHERE digest = '" + file + "'": `Factory no longer holds "ecr1", SHA-256 ` + file,
		"ALTER TABLE artifact_blob RENAME TO gone":                "SQL", // a failed read refuses nothing for good
		"ALTER TABLE finding RENAME TO gone":                      "SQL",
	}
	try := func(change, want string, running bool) {
		t.Helper()
		at := filepath.Join(t.TempDir(), "copy")
		copied := r.db.Copy(ctx, at)
		db, err := sql.Open("sqlite", "file:"+at)
		v, opened := store.OpenView(ctx, at)
		_, changed := db.Exec(change)
		if err := errors.Join(copied, err, opened, changed, db.Close()); err != nil {
			t.Fatal(err)
		}
		r.Releaser.Published = query.New(v)
		r.wrong(t, pkg, want)
		_, name, missing := strings.Cut(want, "no longer holds ")
		if err := r.settle(ctx, pkg); (err == nil) != missing {
			t.Fatal(err)
		}
		r.Releaser.Published = r.rig.Published
		if name, _, _ = strings.Cut(name, ","); missing && strings.Contains(r.open(t, trouble("package_refused", pkg)).Parts["what_happened"].Facts, "no longer holds "+name) == running {
			t.Error(want, running)
		}
	}
	for change, want := range wants {
		try(change, want, false)
	}
	r.confirm(t, r.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}))
	for _, lost := range []string{list, file} { // its work runs, so nobody is told that it can't be confirmed
		try("DELETE FROM artifact_blob WHERE digest = '"+lost+"'", "no longer holds ", true)
	}
}

// revise changes a file of the plan, as its given revision.
func revise(d bundletest.Draft, name string, revision int, member string, value any) {
	bundletest.Set(name, bundletest.Revision, revision)(d)
	bundletest.Set(name, member, value)(d)
}
