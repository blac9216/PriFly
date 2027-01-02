package admission

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/closure"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

var initiative = bundletest.ID("ini", 1)

// report fails unless the Initiative is in this state, and has exactly these rows, each given as "part ID: part of the reasons". It
// leaves out the requirements, whose IDs are drawn, and counts them.
func (w *work) report(t *testing.T, state string, requirements int, want ...string) {
	t.Helper()
	var one query.Row
	var parts []closure.Part
	if err := w.rig.Published.Read(func(v *store.View) (err error) {
		one, parts, err = closure.Evaluate(ctx, v, initiative, 50)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, open := []string{}, false
	for _, l := range parts {
		if !slices.Contains(one.Reason, fmt.Sprintf("%s: %d", l.Name, l.Total)) && l.Name != closure.Merged && l.Name != closure.Validated {
			t.Errorf("%s isn't among %q", l.Name, one.Reason)
		}
		if l.Name == closure.Requirements {
			if requirements -= l.Total; l.Rows[0].State != "" || l.Rows[0].What == "" {
				t.Error(l.Rows)
			}
			open = true
			continue
		}
		for _, r := range l.Rows {
			if l.Name != closure.Release && (r.State == "" || r.What == "") {
				t.Errorf("%+v", r)
			}
			for _, e := range r.Evidence {
				r.Reason = append(r.Reason, e.Kind+" "+e.ID+fmt.Sprint(e.Revision))
			}
			got = append(got, strings.TrimSpace(l.Name+" "+r.ID+": "+strings.Join(r.Reason, "; ")))
		}
	}
	wrong := len(got) != len(want)
	for i := range min(len(got), len(want)) {
		wrong = wrong || !strings.HasPrefix(got[i], want[i]) || strings.HasSuffix(want[i], ":") && got[i] != want[i]
	}
	if wrong || one.State != state || requirements != 0 || open && state != closure.Open || one.ID != initiative {
		t.Errorf("%s, %d requirements too few:\n%s\nwant %s:\n%s", one.State, requirements, strings.Join(got, "\n"), state, strings.Join(want, "\n"))
	}
	for _, what := range closure.Beyond {
		if !slices.Contains(one.Reason, "not judged here: "+what) {
			t.Error(one.Reason)
		}
	}
}

// version is a repository's code, as a target names it.
func version(repository int) []any {
	return []any{object{"repository": named("repository", bundletest.ID("repo", repository)), "commit": strings.Repeat("a", 40), "tree": strings.Repeat("b", 40)}}
}

// stored puts a stored artifact in the place of each one in v.
func stored(v, artifact any) any {
	switch v := v.(type) {
	case object:
		if v["location"] != nil {
			return artifact
		}
		for name, one := range v {
			v[name] = stored(one, artifact)
		}
	case []any:
		for i, one := range v {
			v[i] = stored(one, artifact)
		}
	}
	return v
}

func rows(part, reason string, items ...int) (out []string) {
	for _, n := range items {
		out = append(out, part+" "+wi(n)+":"+strings.TrimSuffix(" "+reason, " "))
	}
	return out
}

func (w *work) state(t *testing.T, state string, items ...int) {
	t.Helper()
	for _, n := range items {
		w.set(t, wi(n), object{"state": state})
	}
}

func TestPlannedWorkIsOpen(t *testing.T) {
	w := planned(t)
	none := []string{closure.Release + " " + initiative + ": the owner released no work of it"}
	target := closure.Targets + " " + bundletest.ID("vt", 1) + ":"
	w.report(t, closure.Open, 1, append(append(none, rows(closure.Work, "it is planned, and the owner's release doesn't cover it", 1, 2, 3, 4, 5)...), target)...)
	if err := w.rig.Published.Read(func(v *store.View) error {
		if one, parts, err := closure.Evaluate(ctx, v, initiative, 2); err != nil || one.Reason[1] != "unfinished work: 5" || parts[1].Total != 5 || len(parts[1].Rows) != 2 { // a long part is cut
			t.Error(one, parts, err)
		}
		_, _, err := closure.Evaluate(ctx, v, bundletest.ID("ini", 2), 50)
		return err
	}); !errors.Is(err, query.ErrNone) {
		t.Error(err)
	}
	w.newer(t, 2) // nobody released the first plan, so what only that one holds was never promised
	want := append(append(none, rows(closure.Work, "it is planned, and", 1, 2)...), target)
	w.report(t, closure.Open, 1, want...)
	d := five(t) // the older one gets another evaluation, and stays the older one
	d["qev2"] = bundletest.Evaluation(t, "@rpk2", "planner")
	if a := w.run(t, 3, d); a.Package != w.pkg || len(a.Changed) == 0 {
		t.Fatalf("%+v", a)
	}
	w.report(t, closure.Open, 1, want...)
}

// One import can bring a plan with the package that it is based on. Their IDs are drawn, so one run in two would show a wrong order.
func TestAPlanComesAfterItsBasis(t *testing.T) {
	for range 6 {
		w := planned(t, func(d bundletest.Draft) {
			d["rpk1"]["inputs"], d["rpk2"]["inputs"] = []any{"@pgr1", "@wi5"}, []any{"@bsl1", "@bsl2", "@wi1", "@wi2", "@wi3", "@wi4"}
		})
		w.report(t, closure.Open, 1, append(append([]string{closure.Release + " "}, rows(closure.Work, "it is planned, and", 1, 2, 3, 4)...), closure.Targets+" ")...)
		was := w.proposed(t)
		w.newer(t, 2) // another import, whose manifest holds no plan that is based on the older package
		other := w.published(t, w.proposed(t)[2])
		w.set(t, was[0], object{"manifest": other["manifest"]})
		if now := w.proposed(t); len(was) != 2 || len(now) != 3 || !slices.Equal(now[:2], was) {
			t.Errorf("%q, then %q", was, now)
		}
	}
}

// proposed is the packages of the Initiative, in their order.
func (w *work) proposed(t *testing.T) (packages []string) {
	t.Helper()
	if err := w.rig.Published.Read(func(v *store.View) error {
		all, err := v.Proposed(ctx, initiative)
		for _, one := range all {
			packages = append(packages, one.Package)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return slices.Compact(packages)
}

func TestEachBaselineCounts(t *testing.T) {
	w := released(t)
	w.confirm(t, w.ask(t, Ask{w.newer(t, 2, func(d bundletest.Draft) { // the newer plan promises something else
		d["bsl4"]["obligations"].([]any)[0].(map[string]any)["key"] = "OB9"
		for _, name := range []string{"wi1", "wi2"} {
			d[name]["outcomes"].([]any)[0].(map[string]any)["obligation"] = "OB9"
		}
		d["wi2"]["requirements"] = []any{"OB9"}
	}), execution, Budget{10, 900}, ""}))
	w.report(t, closure.Open, 2, append(rows(closure.Work, "", 1, 2, 3, 4, 5), closure.Targets+" ")...)
}

// Only what the plan calls not applicable needs no work. What nobody has decided on does.
func TestAnUndecidedRequirementIsOpen(t *testing.T) {
	w := released(t)
	work := append(rows(closure.Work, "", 1, 2, 3, 4, 5), closure.Targets+" ")
	w.report(t, closure.Open, 1, work...)
	for _, m := range w.published(t, text(w.published(t, wi(1))["delivery_baseline"].(object)["id"]))["members"].([]any) {
		if m := m.(object); m["kind"] == "requirement" {
			w.set(t, text(m["id"]), object{"applicability": "NOT_APPLICABLE"})
			w.report(t, closure.Open, 0, work...)
			w.set(t, text(m["id"]), object{"applicability": "UNKNOWN"})
		}
	}
	w.report(t, closure.Open, 1, work...)
}

func TestAReleasedPlanIsNoReleasedWork(t *testing.T) {
	w := planned(t, bundletest.Set("rpk2", "proposed_release", "DELIVERY_PLANNING"))
	w.confirm(t, w.ask(t, Ask{w.pkg, "DELIVERY_PLANNING", Budget{10, 900}, ""}))
	w.report(t, closure.Open, 1, slices.Concat([]string{closure.Release + " " + initiative + ": the owner released no work of it"}, rows(closure.Work, "it is planned, and", 1, 2, 3, 4, 5), []string{closure.Targets + " "})...)
}

func TestMergedIsNotValidated(t *testing.T) {
	w := released(t)
	vt := bundletest.ID("vt", 1)
	work, merged, target := rows(closure.Work, "", 1, 2, 3, 4, 5), rows(closure.Merged, "", 1, 2, 3, 4, 5), closure.Targets+" "+vt+":"
	w.report(t, closure.Open, 1, append(slices.Clone(work), target)...)
	w.state(t, "INTEGRATED", 2, 3, 4)
	w.state(t, "MERGE_PENDING", 5)
	w.report(t, closure.Open, 0, slices.Concat([]string{work[0], work[4], target}, merged[1:4])...)
	w.state(t, "INTEGRATED", 5)
	for _, state := range []string{"PROPOSED", "READY", "IMPLEMENTING", "IN_REVIEW", "ACCEPTED", "MERGE_PENDING"} {
		w.state(t, state, 1)
		w.report(t, closure.Open, 0, slices.Concat([]string{work[0], target}, merged[1:])...)
	}
	w.state(t, "INTEGRATED", 1)
	w.report(t, closure.Open, 0, append([]string{target}, merged...)...)
	target1 := w.published(t, vt)
	delete(target1, "provenance")
	proof := like(t, "verification_evidence", 2, 1, nil)
	stored(proof, target1["configuration"])
	proof["scope"].(object)["requirements"], proof["subject"].(object)["validation_targets"] = target1["requirements"], []any{exact(store.Ref{Kind: "validation_target", ID: vt, Revision: 1})}
	maps.Copy(target1, object{"revision": json.Number("2"), "state": "VALIDATED", "version_set": version(1), "evidence": []any{exact(store.Ref{Kind: "verification_evidence", ID: text(proof["id"]), Revision: 1})}})
	w.n++
	w.write(t, w.n, proof, target1)
	proved := ": verification_evidence " + text(proof["id"]) + "1"
	w.report(t, closure.Review, 0, append(slices.Clone(merged), closure.Validated+" "+vt+proved)...)
	w.set(t, vt, object{"version_set": version(2)})
	w.report(t, closure.Open, 0, append([]string{target + " it was tested without " + bundletest.ID("repo", 1) + "; verification_evidence"}, merged...)...)
	w.set(t, wi(1), object{"repository": named("repository", bundletest.ID("repo", 2))}) // now its work is in two
	for with, without := range []int{1: 2, 2: 1} {
		if with > 0 {
			w.set(t, vt, object{"version_set": version(with)})
			w.report(t, closure.Open, 0, append([]string{target + " it was tested without " + bundletest.ID("repo", without) + "; verification_evidence"}, merged...)...)
		}
	}
	w.set(t, vt, object{"version_set": append(version(1), version(2)...)})
	w.report(t, closure.Review, 0, append(slices.Clone(merged), closure.Validated+" "+vt+proved)...)
	w.save(t, "worker_attempt", 5, object{"work_item": named("work_item", wi(2)), "inputs": []any{}, "outputs": []any{}, "input_artifacts": []any{}, "manifest": w.published(t, w.pkg)["manifest"], "state": "RUNNING", "cancellation": nil, "evidence": []any{}, "predecessor": nil})
	found := like(t, "finding", 0, 1, object{"scopes": []any{w.published(t, text(w.published(t, wi(1))["delivery_baseline"].(object)["id"]))["phase_release"]},
		"subject": exact(store.Ref{Kind: "verification_evidence", ID: text(proof["id"]), Revision: 1}), "violated": target1["requirements"],
		"producer": object{"worker_attempt": named("worker_attempt", bundletest.ID("att", 5)), "role": "VALIDATOR"}})
	stored(found, target1["configuration"])
	w.n++
	w.write(t, w.n, found)
	w.set(t, vt, object{"state": "VALIDATION_FAILED", "blockers": []any{named("finding", bundletest.ID("fnd", 1))}})
	w.report(t, closure.Open, 0, append([]string{target + " verification_evidence"}, merged...)...)
	w.validated(t, vt)
	w.report(t, closure.Review, 0, append(slices.Clone(merged), closure.Validated+" "+vt+proved)...)
}

// validated ends the wait for a target.
func (w *work) validated(t *testing.T, vt string) {
	t.Helper()
	w.set(t, vt, object{"state": "NOT_REQUIRED", "basis": "b", "policy": exact(store.Ref{Kind: "policy", ID: bundletest.ID("pol", 1), Revision: 1})})
}

// finished is a released plan, all of whose work is merged and validated.
func finished(t *testing.T, more ...func(bundletest.Draft)) (w *work, shown []string) {
	w = planned(t, more...)
	w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""}))
	w.state(t, "INTEGRATED", 1, 2, 3, 4, 5)
	w.validated(t, bundletest.ID("vt", 1))
	return w, append(rows(closure.Merged, "", 1, 2, 3, 4, 5), closure.Validated+" "+bundletest.ID("vt", 1)+":")
}

func TestLessThanWasReleasedIsSaid(t *testing.T) {
	w, shown := finished(t)
	w.state(t, "CANCELLED", 3)
	w.report(t, closure.Reduced, 0, slices.Concat(rows(closure.Dropped, "it was cancelled", 3), shown[:2], shown[3:])...)
	w.state(t, "CANCELLED", 1, 2, 4, 5)
	w.report(t, closure.Open, 1, rows(closure.Dropped, "it was cancelled", 1, 2, 3, 4, 5)...)
}

func TestABlockerIsSaid(t *testing.T) {
	w, shown := finished(t)
	w.state(t, "IMPLEMENTING", 2)
	w.save(t, "work_item_blocker", 1, object{"work_item": named("work_item", wi(2)), "reason": "too big", "clear_condition": "a new plan", "cause": exact(store.Ref{Kind: "work_item", ID: wi(2), Revision: 1})})
	shown = slices.Delete(shown, 1, 2)
	w.save(t, "work_item_blocker", 2, object{"work_item": named("work_item", wi(2)), "reason": "no key", "clear_condition": "a new key", "cause": exact(store.Ref{Kind: "work_item", ID: wi(2), Revision: 1})})
	w.report(t, closure.Open, 0, append(rows(closure.Work, "too big; no key", 2), shown...)...)
	w.set(t, bundletest.ID("blk", 2), object{"state": "CLEARED"})
	w.report(t, closure.Open, 0, append(rows(closure.Work, "too big", 2), shown...)...)
	w.set(t, bundletest.ID("blk", 1), object{"state": "CLEARED"})
	w.report(t, closure.Open, 0, append([]string{closure.Work + " " + wi(2) + ":"}, shown...)...)
}

// An enabler is tested with what it enables.
func TestWorkWithoutATargetIsUntested(t *testing.T) {
	without := func(names ...string) func(bundletest.Draft) {
		return func(d bundletest.Draft) {
			for _, n := range names {
				d[n]["validation_targets"] = []any{}
			}
		}
	}
	w, shown := finished(t, without("wi2"))
	w.report(t, closure.Review, 0, shown...)
	w.state(t, "CANCELLED", 1) // what it enabled is gone, and its target with it
	w.report(t, closure.Open, 0, slices.Concat(rows(closure.Untested, "", 2), rows(closure.Dropped, "it was cancelled", 1), shown[1:])...)
	w, shown = finished(t, without("wi1", "wi2"))
	w.report(t, closure.Open, 0, append(rows(closure.Untested, "", 1, 2, 3, 4, 5)[:2], shown...)...)
}

// What only a plan holds that nobody released is never tested, so nothing is tested with it.
func TestAnEnablerNeedsWorkOfTheReport(t *testing.T) {
	w := planned(t)
	pkg := w.newer(t, 2, bundletest.Set("wi2", "validation_targets", []any{}), func(d bundletest.Draft) { // 2 alone, which enables 1
		d["rpk4"]["inputs"] = slices.DeleteFunc(d["rpk4"]["inputs"].([]any), func(one any) bool { return one == "@wi1" })
	})
	w.confirm(t, w.ask(t, Ask{pkg, execution, Budget{10, 900}, ""}))
	w.state(t, "INTEGRATED", 2)
	w.report(t, closure.Open, 0, append(rows(closure.Untested, "", 2), rows(closure.Merged, "", 2)...)...)
}

// Whatever can't be read makes the report fail. It never gets shorter, and so better.
func TestAReportIsWholeOrNone(t *testing.T) {
	w := released(t)
	w.state(t, "INTEGRATED", 1, 3, 4, 5) // 2 is why the report looks for a blocker
	block := bundletest.ID("blk", 1)
	w.save(t, "work_item_blocker", 1, object{"work_item": named("work_item", wi(2)), "reason": "too big", "clear_condition": "a new plan", "cause": exact(store.Ref{Kind: "work_item", ID: wi(2), Revision: 1})})
	at := filepath.Join(t.TempDir(), "copy")
	db, err := sql.Open("sqlite", "file:"+at)
	if err = errors.Join(err, w.rig.db.Copy(ctx, at)); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, err := store.OpenView(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Discard()
	one := func(what, damage, repair, id string) {
		t.Helper()
		_, err := db.Exec(damage, id)
		row, parts, failed := closure.Evaluate(ctx, v, initiative, 50)
		if failed == nil || row.State != "" || parts != nil {
			t.Errorf("without %s: %+v %+v", what, row, parts)
		}
		if _, repaired := db.Exec(repair, id); err != nil || repaired != nil {
			t.Fatal(err, repaired)
		}
	}
	base := w.published(t, text(w.published(t, wi(2))["delivery_baseline"].(object)["id"]))
	read := []string{wi(1), wi(2), wi(3), wi(4), wi(5), text(base["id"]), block, bundletest.ID("vt", 1)}
	for _, id := range read {
		one(id, "UPDATE record_content SET bytes = CAST('x' || CAST(bytes AS TEXT) AS BLOB) WHERE digest IN (SELECT content FROM record_revision WHERE record_id = ?)",
			"UPDATE record_content SET bytes = CAST(substr(CAST(bytes AS TEXT), 2) AS BLOB) WHERE digest IN (SELECT content FROM record_revision WHERE record_id = ?)", id)
	}
	for _, table := range []string{"review_package", "phase_release", "work_item_blocker"} {
		one(table, "ALTER TABLE "+table+" RENAME TO gone -- ?", "ALTER TABLE gone RENAME TO "+table+" -- ?", "")
	}
	if _, _, err := closure.Evaluate(ctx, v, initiative, 50); err != nil {
		t.Error(err)
	}
	if _, err := db.Exec("UPDATE record_content SET bytes = CAST(replace(CAST(bytes AS TEXT), 'PROPOSED', 'INTEGRATED') AS BLOB)"); err != nil { // so only one query reads the releases
		t.Fatal(err)
	}
	one("the releases", "ALTER TABLE phase_release RENAME TO gone -- ?", "ALTER TABLE gone RENAME TO phase_release -- ?", "")
	one("the target at all", "DELETE FROM record_revision WHERE record_id = ?", "SELECT ?", bundletest.ID("vt", 1))
}

// Nobody waits for the target of work that a later release left out.
func TestDroppedWorkNeedsNoTarget(t *testing.T) {
	w := planned(t)
	first := w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""})).Release
	pkg := w.newer(t, 2, bundletest.Set("wi1", "validation_targets", []any{}), bundletest.Set("wi2", "validation_targets", []any{}))
	w.confirm(t, w.ask(t, Ask{pkg, execution, Budget{10, 900}, first}))
	w.report(t, closure.Open, 1, append(rows(closure.Work, "", 1, 2), rows(closure.Dropped, "a later release doesn't have it", 3, 4, 5)...)...)
	w.state(t, "IMPLEMENTING", 3) // but for that of begun work they do
	w.report(t, closure.Open, 1, slices.Concat(rows(closure.Work, "", 1, 2), rows(closure.Work, "it is planned, and", 3), []string{closure.Targets + " " + bundletest.ID("vt", 1) + ":"}, rows(closure.Dropped, "a later release", 4, 5))...)
}

// What a later release leaves out was promised once. What only a package proposes that nobody released is no promise.
func TestTheReleasesInForceCount(t *testing.T) {
	for _, replaces := range []bool{false, true} {
		w := planned(t)
		first := w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""})).Release
		pkg := w.newer(t, 2) // it holds 1 and 2 alone
		target := closure.Targets + " " + bundletest.ID("vt", 1) + ":"
		all := append(rows(closure.Work, "", 1, 2, 3, 4, 5), target)
		w.report(t, closure.Open, 1, all...)
		ask := Ask{pkg, execution, Budget{10, 900}, ""}
		if replaces {
			ask.Replaces = first
		}
		w.confirm(t, w.ask(t, ask))
		if !replaces {
			w.report(t, closure.Open, 1, all...)
			continue
		}
		w.report(t, closure.Open, 1, slices.Concat(all[:2], []string{target}, rows(closure.Dropped, "a later release doesn't have it", 3, 4, 5))...)
		w.state(t, "INTEGRATED", 1, 2, 3)
		w.state(t, "IMPLEMENTING", 4) // begun work is finished or cancelled
		w.validated(t, bundletest.ID("vt", 1))
		done := append(rows(closure.Merged, "", 1, 2, 3), closure.Validated+" "+bundletest.ID("vt", 1)+":")
		w.report(t, closure.Open, 0, slices.Concat(rows(closure.Work, "it is planned, and", 4), rows(closure.Dropped, "a later release doesn't have it", 5), done)...)
		w.state(t, "INTEGRATED", 4)
		w.report(t, closure.Reduced, 0, slices.Concat(rows(closure.Dropped, "a later release doesn't have it", 5), rows(closure.Merged, "", 1, 2, 3, 4), done[3:])...)
	}
}

// Wherever the store fails, that is an error, and never a report that says less.
func TestAReportFailsWithTheStore(t *testing.T) {
	w, failed := released(t), 0
	w.state(t, "INTEGRATED", 2)
	if err := w.rig.Published.Read(func(v *store.View) error {
		one, parts, err := closure.Evaluate(ctx, v, initiative, 50)
		for n := int64(0); err == nil; n++ {
			e := &ending{Context: ctx}
			e.left.Store(n)
			got, some, wrong := closure.Evaluate(e, v, initiative, 50)
			if wrong != nil && some == nil {
				failed++
			} else if !reflect.DeepEqual(got, one) || !reflect.DeepEqual(some, parts) {
				t.Fatalf("after %d: %+v %+v %v", n, got, some, wrong)
			} else if e.left.Load() >= 0 {
				break
			}
		}
		return err
	}); err != nil || failed < 10 {
		t.Error("the store failed only", failed, err)
	}
}
