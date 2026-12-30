package admission

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// releases is a database with an imported plan, whose package may be released.
type releases struct {
	*rig
	*Releaser
	event string // one that the import saved
}

func ready(t *testing.T) (r *releases, pkg string) {
	t.Helper()
	db, v := begin(t)
	r = &releases{rig: importer(t, db, v)}
	r.Releaser = &Releaser{Published: r.rig.Published, Trusted: r.rig.Trusted, Folder: t.TempDir()}
	a := r.run(t, 1, bundletest.Plan(t))
	r.event = a.Changed[len(a.Changed)-1].ID
	return r, a.Package
}

// wrong checks a package again, and fails unless that says what is wrong with it.
func (r *releases) wrong(t *testing.T, pkg, want string) {
	t.Helper()
	g, err := r.gate(ctx, pkg)
	if err != nil {
		t.Fatal(err)
	}
	err = r.Releaser.Published.Read(func(v *store.View) error {
		graph, err := g.check(ctx, v)
		if err == nil && graph["kind"] != "planning_record" {
			t.Error(graph)
		}
		return err
	})
	if !errors.As(err, new(*refusal)) && err != nil || err == nil && want != "" || err != nil && (want == "" || !strings.Contains(err.Error(), want)) {
		t.Errorf("%v, want %q", err, want)
	}
	if left, _ := os.ReadDir(r.Folder); len(left) > 0 {
		t.Error("files are left over", left)
	}
}

func TestAPackageIsCheckedAgain(t *testing.T) {
	r, pkg := ready(t)
	r.wrong(t, pkg, "")
	r.wrong(t, bundletest.ID("pkg", 9), "holds no package")
	r.wrong(t, bundletest.ID("prj", 1), "holds no package")
	was := r.Releaser.Trusted
	r.Releaser.Trusted = bundle.Profile{}
	r.wrong(t, pkg, "the package no longer passes its checks: 1 findings: ")
	r.Releaser.Trusted = was
	const resolved = "a Finding that blocks the package isn't resolved: fnd_"
	item := store.Ref{Kind: "work_item", ID: bundletest.ID("wi", 1), Revision: 1}
	project := store.Ref{Kind: "project", ID: bundletest.ID("prj", 1), Revision: 1}
	other := r.published(t, item.ID)
	other["id"] = bundletest.ID("wi", 9)
	r.write(t, 49, other)
	for n, c := range []struct { // which Finding stops the package
		about                  store.Ref
		proposal, blocks, want string
	}{
		{store.Ref{Kind: "review_package", ID: pkg, Revision: 1}, "PLANNING_CHANGE", "", resolved},
		{item, "PLANNING_CHANGE", "", resolved},
		{item, "CURRENT_CORRECTION", "", resolved},
		{item, "FOLLOW_UP", bundletest.ID("wi", 2), resolved},
		{project, "FOLLOW_UP", item.ID, resolved},
		{item, "FOLLOW_UP", "", ""},                     // a later improvement stops nothing
		{item, "FOLLOW_UP", bundletest.ID("wi", 9), ""}, // and neither does what blocks only another package
		{project, "PLANNING_CHANGE", "", ""},
	} {
		f := r.finding(t, pkg, c.about)
		f["id"], f["proposal"], f["treatment"], f["hold_reason"], f["reconsideration"] = bundletest.ID("fnd", 70+n), c.proposal, "HELD", "h", "r"
		if c.proposal == "CURRENT_CORRECTION" {
			f["work_item"] = named("work_item", item.ID)
		}
		if c.want != "" {
			c.want += text(f["id"])[4:]
		}
		if c.blocks != "" {
			f["blocks"] = []any{exact(store.Ref{Kind: "work_item", ID: c.blocks, Revision: 1})}
		}
		r.write(t, 50+2*n, f)
		r.wrong(t, pkg, c.want)
		f = r.published(t, text(f["id"]))
		f["revision"], f["treatment"] = json.Number("2"), "RESOLVED"
		f["closure"] = object{"authority": named("actor", command(1).Actor), "rationale": "r", "evidence": f["evidence"]}
		r.write(t, 51+2*n, f)
		r.wrong(t, pkg, "")
	}
	one, two := r.finding(t, pkg, item), r.finding(t, pkg, item) // nobody has decided on them yet
	one["id"], two["id"] = bundletest.ID("fnd", 90), bundletest.ID("fnd", 91)
	r.write(t, 90, one, two)
	r.wrong(t, pkg, resolved+text(one["id"])[4:]+" "+text(two["id"]))
}

func TestAPackageOfNobodysIsntReleased(t *testing.T) {
	r, _ := ready(t)
	d := bundletest.Plan(t)
	bundletest.Set("rpk2", "split_rule", "another package")(d)
	bundletest.Set("qev1", bundletest.Revision, 2)(d)
	bundletest.Set("qev1", "subject", "@wi1")(d)
	d["rpk3"] = d["rpk2"]
	delete(d, "rpk2")
	r.wrong(t, r.run(t, 2, d).Package, "who made the package isn't known: no evaluation is of exactly this package")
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
	if err := r.Releaser.Published.Read(func(v *store.View) error {
		_, err := g.check(ctx, v)
		return err
	}); err == nil || err.Error() != "package "+pkg+" has changed" {
		t.Error(err)
	}
}

// finding is an open one about a record.
func (r *releases) finding(t *testing.T, pkg string, about store.Ref) object {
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
	f["revision"], f["subject"], f["scopes"], f["violated"] = json.Number("1"), exact(about), []any{plan}, []any{exact(store.Ref{Kind: "policy", ID: bundletest.ID("pol", 1), Revision: 1})}
	f["evidence"] = []any{r.published(t, pkg)["manifest"]}
	f["producer"] = object{"source_event": named("ledger_event", r.event)}
	return f
}

// A package whose bundle can't be put together whole is refused, and the refusal says what is missing.
func TestAPackageThatIsntHeldWhole(t *testing.T) {
	r, pkg := ready(t)
	rec := r.published(t, pkg)
	for digest, name := range map[string]string{text(at(rec, "manifest", "digest")): "bundle.json", text(at(rec["files"].([]any)[0], "artifact", "digest")): "ecr1"} {
		at := filepath.Join(t.TempDir(), "copy")
		if err := r.db.Copy(ctx, at); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", "file:"+at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("DELETE FROM artifact_blob WHERE digest = ?", digest); err != nil {
			t.Fatal(err)
		}
		v, err := store.OpenView(ctx, at)
		if err = errors.Join(err, db.Close()); err != nil {
			t.Fatal(err)
		}
		was := r.Releaser.Published
		r.Releaser.Published = query.New(v)
		r.wrong(t, pkg, `the package can't be put together whole: Factory no longer holds "`+name+`", SHA-256 `+digest)
		r.Releaser.Published = was
	}
}
