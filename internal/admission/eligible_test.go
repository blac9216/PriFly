package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/scheduler"
	"github.com/blac9216/PriFly/internal/store"
)

var head = strings.Repeat("7", 40)

func wi(n int) string { return bundletest.ID("wi", n) }

// five is a plan of five Work Items. 1 waits for 2. 2 and 3 change the same folder, and 4 and 5 have the same key.
func five(t *testing.T) bundletest.Draft {
	d := bundletest.Plan(t)
	for n, more := range map[int]object{1: {"predicted_footprint": []any{"a/"}, "collision_keys": []any{}, "dependencies": []any{object{"work_item": "#wi2", "condition": "PR integrated"}}},
		2: {"predicted_footprint": []any{"internal/b/"}}, 3: {"predicted_footprint": []any{"internal/b/x.go"}},
		4: {"predicted_footprint": []any{"docs/x.md"}, "collision_keys": []any{"k"}}, 5: {"predicted_footprint": []any{"docs/y.md"}, "collision_keys": []any{"j", "k"}}} {
		name := fmt.Sprintf("wi%d", n)
		if n > 2 {
			d[name], d[fmt.Sprintf("xen%d", n)] = maps.Clone(d["wi2"]), d["xen2"]
			d[name]["execution_envelope"] = fmt.Sprintf("#xen%d", n)
		}
		maps.Copy(d[name], more)
	}
	for _, list := range []struct{ name, member string }{{"rpk2", "inputs"}, {"est1", "work_items"}} {
		d[list.name][list.member] = append(d[list.name][list.member].([]any), "@wi3", "@wi4", "@wi5")
	}
	return d
}

type work struct {
	*releases
	judge *scheduler.Judge
	says  map[string]string // what a function says of a Work Item, by "function item"
	pkg   string
}

func planned(t *testing.T, more ...func(bundletest.Draft)) *work {
	d := five(t)
	for _, change := range more {
		change(d)
	}
	r, pkg := releasable(t, d)
	w := &work{releases: r, says: map[string]string{}, pkg: pkg}
	say := func(name string) func(context.Context, *store.View, string) (string, error) {
		return func(_ context.Context, _ *store.View, item string) (string, error) {
			if s := w.says[name+" "+item]; s == "broken" {
				return "", errors.New(s)
			} else {
				return s, nil
			}
		}
	}
	w.judge = &scheduler.Judge{Limits: say("limits"), Place: say("place"), Verdict: say("verdict"),
		Head: func(_ context.Context, _ *store.View, repository, branch string) (string, error) {
			if repository != bundletest.ID("repo", 1) || branch != "main" {
				t.Error(repository, branch)
			}
			if w.says["head"] == "broken" {
				return "", errors.New("broken")
			}
			return strings.TrimPrefix(head, w.says["head"]), nil
		}}
	return w
}

func released(t *testing.T) *work {
	w := planned(t)
	w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""}))
	return w
}

// set saves the next revision of a record, with these members.
func (w *work) set(t *testing.T, id string, more object) {
	t.Helper()
	rec := w.published(t, id)
	at, _ := rec["revision"].(json.Number).Int64()
	delete(rec, "provenance")
	maps.Copy(rec, more)
	rec["revision"] = json.Number(fmt.Sprint(at + 1))
	w.n++
	w.write(t, w.n, rec)
}

func (w *work) save(t *testing.T, kind string, n int, more object) {
	t.Helper()
	b, err := os.ReadFile("../store/testdata/records/" + kind + ".json")
	var file struct{ Valid []object }
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if err = errors.Join(err, d.Decode(&file)); err != nil {
		t.Fatal(err)
	}
	rec := file.Valid[0]
	delete(rec, "provenance")
	rec["id"], rec["revision"] = bundletest.ID(strings.Split(rec["id"].(string), "_")[0], n), json.Number("1")
	maps.Copy(rec, more)
	for name, value := range more {
		if value == nil {
			delete(rec, name)
		}
	}
	w.n++
	w.write(t, w.n, rec)
}

func (w *work) look(t *testing.T, item string) (v scheduler.Verdict) {
	t.Helper()
	if err := w.rig.Published.Read(func(view *store.View) (err error) { v, err = w.judge.Look(ctx, view, item); return err }); err != nil {
		t.Fatal(err)
	}
	return v
}

// reasons are what the item waits for. Without its last one, that it isn't READY, which every PROPOSED item has to have.
func (w *work) reasons(t *testing.T, n int) []scheduler.Reason {
	t.Helper()
	v := w.look(t, wi(n))
	last := len(v.Waits) - 1
	if v.State != "PROPOSED" {
		return v.Waits
	} else if last < 0 || v.Waits[last].Why != scheduler.Unready {
		t.Fatalf("%d isn't READY, and nothing says so: %v", n, v.Waits)
	}
	return v.Waits[:last]
}

// waits fails unless the item waits for exactly these, each given as "why: part of the words".
func (w *work) waits(t *testing.T, n int, want ...string) {
	t.Helper()
	got := w.reasons(t, n)
	if len(got) != len(want) {
		t.Errorf("%d waits for %v, want %q", n, got, want)
		return
	}
	for i, one := range want {
		why, words, _ := strings.Cut(one, ": ")
		if got[i].Why != why || !strings.Contains(got[i].Detail, words) {
			t.Errorf("%d waits for %v, want %q", n, got[i], one)
		}
	}
}

// names fails unless the only thing that the item waits for is about exactly these records.
func (w *work) names(t *testing.T, n int, want ...string) {
	t.Helper()
	if got := w.reasons(t, n); len(got) != 1 || !slices.Equal(got[0].About, want) {
		t.Errorf("%d waits for %v, want it about %q", n, got, want)
	}
}

func (w *work) makeReady(t *testing.T, n int) error {
	t.Helper()
	w.n++
	a, err := w.judge.Ready(ctx, w.rig.Lane, command(w.n), wi(n))
	if err == nil && a.Disposition != publication.Released {
		t.Errorf("%+v", a)
	}
	return err
}

func (w *work) next(t *testing.T) (next []string, waits int) {
	t.Helper()
	if err := w.rig.Published.Read(func(view *store.View) error {
		can, other, err := w.judge.Next(ctx, view, bundletest.ID("prj", 1))
		for _, v := range can {
			next = append(next, strings.TrimLeft(v.Item, "wi_0"))
		}
		waits = len(other)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return next, waits
}

func (w *work) order(t *testing.T, want ...string) {
	t.Helper()
	if got, _ := w.next(t); !slices.Equal(got, want) {
		t.Errorf("next %v, want %v", got, want)
	}
}

func TestTheReleaseSaysWhatItCovers(t *testing.T) {
	w := planned(t)
	w.waits(t, 2, "release: no open execution release covers it")
	if err := w.look(t, wi(2)).Err(); !errors.Is(err, scheduler.ErrHeld) || !strings.Contains(err.Error(), "no open execution release") {
		t.Error(err)
	}
	first := w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""})).Release
	// One that a bundle brought is history, whatever it names.
	brought := w.published(t, first)
	maps.DeleteFunc(brought, func(name string, _ any) bool {
		return slices.Contains([]string{"provenance", "owner_action", "initiative"}, name)
	})
	brought["id"], brought["source"] = bundletest.ID("phr", 9), object{"id": bundletest.ID("rel", 9), "revision": 1, "digest": strings.Repeat("9", 64)}
	w.n++
	w.write(t, w.n, brought)
	w.waits(t, 2)
	v := w.look(t, wi(2))
	kinds := []string{}
	for _, p := range v.Plan {
		kinds = append(kinds, p.Kind)
		if saved := w.published(t, p.ID); saved["kind"] != p.Kind || saved["revision"] != json.Number(fmt.Sprint(p.Revision)) {
			t.Error(p, saved["revision"])
		}
	}
	if !slices.Equal(kinds, []string{"phase_release", "verification_plan", "delivery_baseline"}) || v.Base != head || v.Plan[0].ID != first || !errors.Is(v.Err(), scheduler.ErrHeld) {
		t.Errorf("%+v", v)
	}
	// Another budget is another release of the same package. The old one covers nothing any more.
	second := w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{20, 1800}, first})).Release
	if got := w.look(t, wi(2)).Plan[0].ID; got != second {
		t.Error(got, "isn't the release in force", second)
	}
	// What the owner released is this revision. A changed plan needs its own release, unless the work was ready.
	w.set(t, wi(3), object{"goal": "another"})
	w.waits(t, 3, "release: the release covers revision 1 of it, and the plan has 2 now")
	w.names(t, 3, second)
	w.set(t, wi(3), object{"state": "READY"})
	w.waits(t, 3)
	w.set(t, wi(2), object{"state": "IN_REVIEW"})
	w.waits(t, 2, "state: it is IN_REVIEW")
}

func TestOnlyTheOwnersReleaseMakesWorkReady(t *testing.T) {
	w := planned(t)
	if err := w.makeReady(t, 2); !errors.Is(err, scheduler.ErrHeld) || w.published(t, wi(2))["state"] != "PROPOSED" {
		t.Error(err)
	}
	w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""}))
	if err := w.makeReady(t, 1); !errors.Is(err, scheduler.ErrHeld) || !strings.Contains(err.Error(), "dependency: ") {
		t.Error("its dependency isn't met:", err)
	}
	if err := w.makeReady(t, 2); err != nil {
		t.Fatal(err)
	}
	if rec := w.published(t, wi(2)); rec["state"] != "READY" || rec["goal"] != "g" {
		t.Error(rec)
	}
	if err := w.makeReady(t, 2); !errors.Is(err, scheduler.ErrHeld) || !strings.Contains(err.Error(), "it is READY") {
		t.Error("ready twice:", err)
	}
	// What only keeps an attempt from starting doesn't keep the work from being ready. A spent limit does.
	for says, n := range map[string]int{"limits": 3, "place": 4, "verdict": 5} {
		w.says[says+" "+wi(n)] = "none left"
		if err := w.makeReady(t, n); errors.Is(err, scheduler.ErrHeld) != (says == "limits") {
			t.Error(says, err)
		}
	}
}

// A release of the planning lets nobody build, also if the package holds the Work Items.
func TestAPlanningReleaseStartsNothing(t *testing.T) {
	w := planned(t, bundletest.Set("rpk2", "proposed_release", "DELIVERY_PLANNING"))
	w.confirm(t, w.ask(t, Ask{w.pkg, "DELIVERY_PLANNING", Budget{10, 900}, ""}))
	w.waits(t, 2, "release: no open")
}

// on sets the condition of the one dependency that item 1 has, and fails unless item 1 waits for just this, or for nothing.
func (w *work) on(t *testing.T, condition, want string, more object) {
	t.Helper()
	for _, d := range w.owned(t, "work_item_dependency", wi(1)) {
		set := object{"condition": condition}
		maps.Copy(set, more)
		w.set(t, text(d["id"]), set)
	}
	if want == "" {
		w.waits(t, 1)
	} else {
		w.waits(t, 1, "dependency: "+want)
	}
}

func TestADependencyNamesItsCondition(t *testing.T) {
	w := released(t)
	w.waits(t, 1, "dependency: PR integrated has to be met by "+wi(2)+": it is PROPOSED")
	w.names(t, 1, text(w.owned(t, "work_item_dependency", wi(1))[0]["id"]), wi(2))
	w.set(t, wi(2), object{"state": "MERGE_PENDING"})
	w.on(t, "PR integrated", "it is MERGE_PENDING", nil)
	w.set(t, wi(2), object{"state": "CANCELLED"})
	w.on(t, "PR integrated", "the plan has to change", nil)
	w.set(t, wi(2), object{"state": "INTEGRATED"})
	w.on(t, "PR integrated", "", nil)
	w.on(t, "done", "nobody can judge this condition", nil)
	w.on(t, "PR integrated; done", "done has to be met", nil)
}

func TestMergedIsNeitherQualifiedNorValidated(t *testing.T) {
	w := released(t)
	vt := bundletest.ID("vt", 1)
	w.set(t, wi(2), object{"state": "INTEGRATED", "validation_targets": []any{}})
	w.on(t, "profile qualified", "no record can say yet", nil)
	w.on(t, "target validated", "names no Validation Target", nil)
	w.set(t, wi(2), object{"validation_targets": []any{named("validation_target", vt)}})
	w.on(t, "target validated", vt+" is PENDING_VALIDATION", nil)
	w.validated(t, vt)
	w.on(t, "target validated", "", nil)
	w.another(t, 2)
	w.set(t, wi(2), object{"validation_targets": []any{named("validation_target", vt), named("validation_target", bundletest.ID("vt", 2))}})
	w.on(t, "target validated", bundletest.ID("vt", 2)+" is PENDING_VALIDATION", nil)
	w.set(t, wi(2), object{"validation_targets": []any{named("validation_target", vt)}})
	w.set(t, wi(2), object{"state": "ACCEPTED"})
	w.on(t, "target validated", "it is ACCEPTED", nil)
	w.on(t, "target validated", "", object{"prerequisite": exact(store.Ref{Kind: "validation_target", ID: vt, Revision: 1})})
	w.on(t, "PR integrated", "nobody can judge", nil)
}

func (w *work) owned(t *testing.T, kind, by string) (out []object) {
	t.Helper()
	if err := w.rig.Published.Read(func(v *store.View) error {
		all, err := v.Owned(ctx, kind, by)
		for _, b := range all {
			var rec object
			err = errors.Join(err, json.Unmarshal(b, &rec))
			out = append(out, rec)
		}
		_, none := v.Owned(ctx, "project", by)
		if none == nil {
			t.Error("a project belongs to nothing")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// another saves a copy of the plan's Validation Target.
func (w *work) another(t *testing.T, n int) {
	t.Helper()
	target := w.published(t, bundletest.ID("vt", 1))
	target["id"], target["revision"], target["state"] = bundletest.ID("vt", n), json.Number("1"), "PENDING_VALIDATION"
	maps.DeleteFunc(target, func(member string, _ any) bool {
		return slices.Contains([]string{"provenance", "basis", "policy"}, member)
	})
	w.n++
	w.write(t, w.n, target)
}

func (w *work) validated(t *testing.T, vt string) {
	t.Helper()
	w.set(t, vt, object{"state": "NOT_REQUIRED", "basis": "b", "policy": exact(store.Ref{Kind: "policy", ID: bundletest.ID("pol", 1), Revision: 1})})
}

func TestAnActiveBlockerHoldsOnlyItsItem(t *testing.T) {
	w := released(t)
	block := object{"work_item": named("work_item", wi(2)), "reason": "too big", "clear_condition": "a new plan", "cause": exact(store.Ref{Kind: "work_item", ID: wi(2), Revision: 1})}
	w.save(t, "work_item_blocker", 1, block)
	w.waits(t, 2, "blocker: too big. It ends when: a new plan")
	w.names(t, 2, bundletest.ID("blk", 1))
	w.waits(t, 4)
	if err := w.makeReady(t, 2); !errors.Is(err, scheduler.ErrHeld) {
		t.Error(err)
	}
	w.set(t, bundletest.ID("blk", 1), object{"state": "CLEARED"})
	w.waits(t, 2)
}

func TestAnOpenFindingHoldsWhatItIsAbout(t *testing.T) {
	w := released(t)
	base := store.Ref{Kind: "delivery_baseline", ID: text(w.published(t, wi(2))["delivery_baseline"].(object)["id"]), Revision: 1}
	release := w.look(t, wi(2)).Plan[0]
	graph := w.published(t, release.ID)["planning_record"].(object)
	envelope := store.Ref{Kind: "implementation_envelope", ID: text(w.published(t, wi(2))["implementation_envelope"].(object)["id"]), Revision: 1}
	abouts := []store.Ref{{Kind: "work_item", ID: wi(2), Revision: 1}, base, release, w.look(t, wi(2)).Plan[1], envelope, {Kind: "review_package", ID: w.pkg, Revision: 1}, {Kind: "planning_record", ID: text(graph["id"]), Revision: 1}}
	for _, own := range []string{"requirements", "constraints"} {
		one := w.published(t, wi(2))[own].([]any)[0].(object)
		abouts = append(abouts, store.Ref{Kind: text(one["kind"]), ID: text(one["id"]), Revision: 1})
	}
	for i, about := range abouts {
		w.found(t, 70+i, about, nil)
		id := bundletest.ID("fnd", 70+i)
		w.waits(t, 2, "finding: "+text(w.published(t, id)["claim"]))
		if i == 0 {
			w.waits(t, 4)
		}
		w.set(t, id, object{"proposal": "FOLLOW_UP"})
		w.waits(t, 2)
	}
	w.found(t, 79, store.Ref{Kind: "work_item_dependency", ID: text(w.owned(t, "work_item_dependency", wi(1))[0]["id"]), Revision: 1}, nil)
	w.waits(t, 1, "finding: ", "dependency: ")
}

// repair links a Finding to the Work Item whose work is to settle it.
func repair(n int) object {
	return object{"proposal": "PLANNING_CHANGE", "treatment": "WORK_IN_PROGRESS", "links": []any{exact(store.Ref{Kind: "work_item", ID: wi(n), Revision: 1})}}
}

// found saves an open Finding that asks for a change of the plan.
func (w *work) found(t *testing.T, n int, about store.Ref, more object) {
	t.Helper()
	f := w.finding(t, w.pkg, n, about)
	f["proposal"], f["treatment"] = "PLANNING_CHANGE", "AWAITING_TRIAGE"
	delete(f, "work_item")
	maps.Copy(f, more)
	w.n++
	w.write(t, w.n, f)
}

// A repair is one also if it doesn't rest on what it repairs.
func TestARepairOfOtherWorkIsNoLessOne(t *testing.T) {
	w := released(t)
	base := store.Ref{Kind: "delivery_baseline", ID: text(w.published(t, wi(2))["delivery_baseline"].(object)["id"]), Revision: 1}
	w.found(t, 80, base, repair(5))
	w.waits(t, 4, "finding: ")
	w.found(t, 81, store.Ref{Kind: "work_item", ID: wi(3), Revision: 1}, repair(4))
	w.waits(t, 4)
	w.waits(t, 5)
	w.waits(t, 3, "finding: ", "finding: ")
	w.found(t, 82, store.Ref{Kind: "work_item", ID: wi(4), Revision: 1}, repair(4))
	w.waits(t, 4) // or nobody could ever settle it
	w.set(t, bundletest.ID("fnd", 82), object{"treatment": "RESOLVED", "closure": object{"authority": named("actor", command(1).Actor), "rationale": "r", "evidence": []any{w.published(t, w.pkg)["manifest"]}}})
	w.set(t, bundletest.ID("fnd", 81), object{"proposal": "FOLLOW_UP"}) // a later improvement, which blocks nothing, makes nobody a repair
	w.waits(t, 4, "finding: ")
	w.set(t, bundletest.ID("fnd", 81), object{"proposal": "PLANNING_CHANGE"})
	w.waits(t, 4)
	blocks := repair(3)
	blocks["blocks"] = []any{exact(store.Ref{Kind: "work_item", ID: wi(4), Revision: 1})}
	w.found(t, 83, store.Ref{Kind: "work_item", ID: wi(3), Revision: 1}, blocks)
	w.waits(t, 4, "finding: ") // about 3, but it names 4 as blocked
}

func TestWorkOfOneReleaseGoesAsItsPlanListsIt(t *testing.T) {
	w := planned(t, func(d bundletest.Draft) { slices.Reverse(d["rpk2"]["inputs"].([]any)) })
	w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""}))
	w.readyAll(t, "")
	w.order(t, "5", "4", "3", "2")
}

func TestWorkThatMayChangeTheSameWaits(t *testing.T) {
	w := released(t)
	for n := range 4 {
		if err := w.makeReady(t, n+2); err != nil {
			t.Fatal(err)
		}
	}
	w.order(t, "2", "3", "4", "5")
	for _, state := range []string{"IMPLEMENTING", "IN_REVIEW", "ACCEPTED", "MERGE_PENDING"} {
		w.set(t, wi(2), object{"state": state})
		w.waits(t, 3, "collision: "+wi(2)+" is "+state+", and may change the same: internal/b/x.go")
		w.order(t, "4", "5")
	}
	w.set(t, wi(4), object{"state": "IMPLEMENTING"})
	w.waits(t, 5, "collision: the key k")
	w.order(t)
	w.set(t, wi(2), object{"state": "INTEGRATED"})
	w.order(t, "3")
	// Nobody knows the keys of a lane that no plan made.
	w.set(t, wi(4), object{"lane": named("lane", bundletest.ID("lan", 9))})
	w.waits(t, 3, "collision: nobody knows")
	w.set(t, wi(4), object{"state": "CANCELLED"})
	w.order(t, "3", "5")
	// A colliding item can become READY: it only may not start.
	w = released(t)
	w.set(t, wi(3), object{"state": "IMPLEMENTING"})
	w.readyAll(t, "")
	w.is(t, "1 PROPOSED", "2 READY", "3 IMPLEMENTING")
	w.waits(t, 2, "collision: internal/b/")
	for path, same := range map[string]bool{".": true, "internal/*/x.go": true, "internal/b": true, "internal/b/": true, "internal/b/x": false, "internal/b/x/": false, "internal/c*": false,
		"internal/*_test.go": true, "internal/?/x.go": false, "internal/[ab]/x.go": false} {
		for _, both := range [][]string{{path, "internal/b/x.go"}, {"internal/b/x.go", path}} {
			w.set(t, wi(3), object{"predicted_footprint": []any{"q", both[0], "r"}}) // each of them counts
			w.set(t, wi(2), object{"predicted_footprint": []any{"y", both[1], "z"}})
			if got := len(w.reasons(t, 2)) > 0; got != same {
				t.Error(both, got)
			}
		}
	}
	// The same path in another repository is another file.
	second := w.published(t, bundletest.ID("repo", 1))
	second["id"], second["repository_name"] = bundletest.ID("repo", 9), "Second"
	delete(second, "provenance")
	w.n++
	w.write(t, w.n, second)
	w.set(t, wi(2), object{"predicted_footprint": []any{"internal/b/"}})
	w.set(t, wi(3), object{"predicted_footprint": []any{"internal/b/"}, "repository": named("repository", bundletest.ID("repo", 9))})
	w.waits(t, 2)
}

func (w *work) readyAll(t *testing.T, want string) {
	t.Helper()
	err := w.judge.ReadyAll(ctx, w.rig.Lane, w.rig.Published, bundletest.ID("prj", 1), bundletest.ID("act", 7))
	if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
		t.Errorf("%v, want %q", err, want)
	}
}

func (w *work) is(t *testing.T, want ...string) {
	t.Helper()
	for i, one := range want {
		n, state, _ := strings.Cut(one, " ")
		if got := w.published(t, "wi_"+strings.Repeat("0", 31)+n)["state"]; got != state {
			t.Errorf("%d: %s is %v, want %s", i, n, got, state)
		}
	}
}

// Every one that can be is made READY, in the owner's order, and one that breaks holds up no other.
func TestAllThatIsReleasedBecomesReady(t *testing.T) {
	w := planned(t)
	w.readyAll(t, "")
	w.is(t, "2 PROPOSED")
	w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""}))
	w.says["limits "+wi(3)], w.says["place "+wi(4)] = "broken", "none"
	w.readyAll(t, "broken")
	w.is(t, "1 PROPOSED", "2 READY", "3 PROPOSED", "4 READY", "5 READY")
	before := w.published(t, wi(2))["revision"]
	delete(w.says, "limits "+wi(3))
	w.readyAll(t, "")
	w.is(t, "3 READY")
	if got := w.published(t, wi(2))["revision"]; got != before {
		t.Error("made READY again", got)
	}
}

// All five were looked at, and then each fails.
func TestReadyAllTellsWhatFailsLater(t *testing.T) {
	w := released(t)
	c, stop := context.WithCancel(ctx)
	for _, one := range []struct {
		want  string
		later func() error
	}{{"broken later", func() error { return errors.New("broken later") }},
		// The caller goes before the item is read once more, and waits until the store has noticed.
		{"making " + wi(2) + " READY: OUTCOME_UNRESOLVED", func() error { stop(); time.Sleep(50 * time.Millisecond); return nil }}} {
		asked := 0
		w.judge.Limits = func(context.Context, *store.View, string) (string, error) {
			if asked++; asked > 5 {
				return "", one.later()
			}
			return "", nil
		}
		if err := w.judge.ReadyAll(c, w.rig.Lane, w.rig.Published, bundletest.ID("prj", 1), bundletest.ID("act", 7)); err == nil || !strings.Contains(err.Error(), one.want) {
			t.Error(err)
		}
		w.is(t, "2 PROPOSED", "4 PROPOSED")
	}
}

func TestAFailedTargetHoldsWhatItMayConcern(t *testing.T) {
	w := released(t)
	vt := bundletest.ID("vt", 1)
	for n := range 4 {
		if err := w.makeReady(t, n+2); err != nil {
			t.Fatal(err)
		}
	}
	w.another(t, 2)
	names := func(n, target int) {
		w.set(t, wi(n), object{"validation_targets": []any{named("validation_target", bundletest.ID("vt", target))}})
	}
	names(2, 1)
	names(3, 2)
	w.set(t, wi(4), object{"validation_targets": []any{}})
	names(5, 1)
	target1, base := store.Ref{Kind: "validation_target", ID: vt, Revision: 1}, store.Ref{Kind: "delivery_baseline", ID: text(w.published(t, wi(3))["delivery_baseline"].(object)["id"]), Revision: 1}
	w.found(t, 80, target1, repair(5))
	w.found(t, 84, base, object{"proposal": "FOLLOW_UP", "blocks": []any{exact(target1)}}) // it says nothing of work that doesn't name the target
	w.set(t, vt, object{"state": "VALIDATION_FAILED", "blockers": []any{named("finding", bundletest.ID("fnd", 80))},
		"version_set": []any{object{"repository": named("repository", bundletest.ID("repo", 1)), "commit": head, "tree": head}}})
	w.waits(t, 2, "finding: ", "finding: ", "validation: this work adds to it")
	w.waits(t, 3)
	w.waits(t, 4, "validation: nothing says whether")
	w.waits(t, 5) // it is the repair, and goes first
	w.order(t, "5", "3")
	// Work that is built on what adds to the target waits too, however far below that is.
	depend := func(n, on, by int) {
		w.save(t, "work_item_dependency", n, object{"work_item": named("work_item", wi(by)), "prerequisite": exact(store.Ref{Kind: "work_item", ID: wi(on), Revision: 1}), "condition": "PR integrated"})
	}
	names(1, 2)
	w.set(t, wi(1), object{"state": "READY"})
	w.set(t, wi(2), object{"state": "INTEGRATED"})
	w.waits(t, 1, "validation: "+vt+" failed, and this work is built on "+wi(2))
	on := text(w.owned(t, "work_item_dependency", wi(1))[0]["id"])
	w.set(t, on, object{"condition": "target validated"})
	w.waits(t, 1, "dependency: target validated has to be met by "+wi(2)+": "+vt+" is VALIDATION_FAILED", "validation: ")
	w.set(t, on, object{"condition": "PR integrated"})
	names(4, 2)
	depend(90, 1, 4)
	w.set(t, wi(1), object{"state": "INTEGRATED"})
	w.waits(t, 4, "validation: "+vt+" failed, and this work is built on "+wi(2))
	depend(92, 1, 5)
	depend(91, 2, 5)
	if got := w.owned(t, "work_item_dependency", wi(5)); len(got) != 2 || got[0]["id"] != bundletest.ID("dep", 91) {
		t.Error("not by ID:", got)
	}
	w.waits(t, 5) // but the repair goes on
	// A second Finding on the target, without a repair yet, and then with one that doesn't name the target.
	names(3, 2)
	w.found(t, 81, target1, nil)
	w.waits(t, 5)
	w.set(t, bundletest.ID("fnd", 81), repair(3))
	w.waits(t, 3)
	w.waits(t, 5)
	w.order(t, "3", "5")
	w.set(t, wi(5), object{"state": "INTEGRATED"}) // its Finding is still open
	w.waits(t, 3)
	// Nor do repairs wait for each other's Findings on anything else that they rest on.
	w.found(t, 82, base, object{"links": w.finding(t, w.pkg, 82, base)["scopes"]}) // a plan, and no work yet
	w.waits(t, 3, "finding: ")
	w.waits(t, 4, "finding: ", "validation: ")
	w.set(t, bundletest.ID("fnd", 82), repair(4))
	w.waits(t, 3)
	w.waits(t, 4, "validation: ") // it repairs, but not the target
	w.found(t, 83, store.Ref{Kind: "work_item", ID: wi(3), Revision: 1}, repair(4))
	w.waits(t, 3, "finding: ")
}

func TestWhatKeepsAnAttemptFromStarting(t *testing.T) {
	w := released(t)
	for says, want := range map[string]string{"limits": "limits: none left", "place": "place: none left", "verdict": "attempt: none left"} {
		w.says[says+" "+wi(2)] = "none left"
		w.waits(t, 2, want)
		w.waits(t, 4)
		w.says[says+" "+wi(2)] = "broken"
		w.fails(t, wi(2))
		delete(w.says, says+" "+wi(2))
	}
	w.says["head"] = "broken"
	w.fails(t, wi(2))
	w.says["head"] = head
	w.waits(t, 2, "base commit: nobody knows")
	w.says["head"] = ""
	w.judge.Limits, w.judge.Place, w.judge.Verdict, w.judge.Head = nil, nil, nil, nil
	w.waits(t, 2, "base commit: ", "limits: nothing can say yet", "place: nothing can say yet", "attempt: nothing can say yet")
}

// ending is a context that is over for one of those who ask it and for nobody after, so that one read of the store fails.
type ending struct {
	context.Context
	left atomic.Int64
}

func (e *ending) Done() <-chan struct{} {
	if e.left.Add(-1) == -1 {
		over := make(chan struct{})
		close(over)
		return over
	}
	return nil
}

func (e *ending) Err() error {
	if e.left.Load() == -1 {
		return context.Canceled
	}
	return nil
}

// Wherever the store fails, that is an error, and never an item that waits for something else or for nothing.
func TestTheStoreFails(t *testing.T) {
	w := released(t)
	w.found(t, 80, store.Ref{Kind: "work_item", ID: wi(1), Revision: 1}, nil)
	w.found(t, 81, store.Ref{Kind: "work_item", ID: wi(3), Revision: 1}, repair(1))
	whole, failed := w.look(t, wi(1)), 0
	for n := int64(0); ; n++ {
		e := &ending{Context: ctx}
		e.left.Store(n)
		var got scheduler.Verdict
		if err := w.rig.Published.Read(func(v *store.View) (err error) { got, err = w.judge.Look(e, v, wi(1)); return err }); err != nil {
			failed++
		} else if !reflect.DeepEqual(got, whole) {
			t.Fatalf("after %d: %+v, want %+v", n, got, whole)
		} else if e.left.Load() >= 0 {
			break
		}
	}
	if failed < 5 {
		t.Error("the store failed only", failed)
	}
}

// A list that couldn't be read for one item isn't empty for the next one.
func TestAFailedReadLetsNothingStart(t *testing.T) {
	w := released(t)
	w.readyAll(t, "")
	vt := bundletest.ID("vt", 1)
	for n := range 4 {
		w.set(t, wi(n+2), object{"validation_targets": []any{}}) // so each is held by the list of failed targets alone
	}
	w.found(t, 80, store.Ref{Kind: "validation_target", ID: vt, Revision: 1}, nil)
	w.set(t, vt, object{"state": "VALIDATION_FAILED", "blockers": []any{named("finding", bundletest.ID("fnd", 80))},
		"version_set": []any{object{"repository": named("repository", bundletest.ID("repo", 1)), "commit": head, "tree": head}}})
	w.order(t)
	_, whole := w.next(t)
	failed := 0
	for n := int64(0); ; n++ {
		e := &ending{Context: ctx}
		e.left.Store(n)
		err := w.rig.Published.Read(func(v *store.View) error {
			next, waits, err := w.judge.Next(e, v, bundletest.ID("prj", 1))
			if err == nil && len(waits) != whole {
				t.Errorf("after %d, only %d are left, and nobody was told", n, len(waits))
			}
			if len(next) > 0 {
				t.Fatalf("after %d, held work may start: %+v %v", n, next, err)
			}
			return err
		})
		if err != nil {
			failed++
		} else if e.left.Load() >= 0 {
			break
		}
	}
	if failed < 5 {
		t.Error("the store failed only", failed)
	}
}

func TestAnAttemptHoldsItsItemUntilItEnded(t *testing.T) {
	w := released(t)
	if err := w.makeReady(t, 2); err != nil {
		t.Fatal(err)
	}
	w.save(t, "worker_attempt", 5, object{"work_item": named("work_item", wi(2)), "inputs": []any{}, "outputs": []any{}, "input_artifacts": []any{}, "manifest": w.published(t, w.pkg)["manifest"], "state": "RUNNING", "cancellation": nil, "evidence": []any{}, "predecessor": nil})
	for _, state := range []string{"ADMITTED", "RUNNING", "DRAINING"} {
		w.set(t, bundletest.ID("att", 5), object{"state": state})
		w.waits(t, 2, "attempt: is "+state)
		w.names(t, 2, bundletest.ID("att", 5))
	}
	w.order(t)
	w.set(t, bundletest.ID("att", 5), object{"state": "TERMINATED", "terminal_result": "FAILED"})
	w.order(t, "2")
}

// One item that can't be judged holds up no other, and the error is told.
func TestOneBrokenItemHoldsUpNoOther(t *testing.T) {
	w := released(t)
	for _, n := range []int{2, 4} {
		if err := w.makeReady(t, n); err != nil {
			t.Fatal(err)
		}
	}
	w.says["limits "+wi(2)] = "broken"
	err := w.rig.Published.Read(func(v *store.View) error {
		next, waits, err := w.judge.Next(ctx, v, bundletest.ID("prj", 1))
		if len(next) != 1 || next[0].Item != wi(4) || len(waits) != 3 {
			t.Errorf("%+v %+v", next, waits)
		}
		return err
	})
	if err == nil {
		t.Error("nobody was told")
	}
}

// Every item that a plan brings has a verification plan, and one without it doesn't start.
func TestAnItemWithoutAVerificationPlan(t *testing.T) {
	w := released(t)
	rec := w.published(t, wi(2))
	rec["id"], rec["revision"] = wi(9), json.Number("1")
	delete(rec, "provenance")
	w.n++
	w.write(t, w.n, rec)
	w.waits(t, 9, "release: ", "plan: it has no verification plan")
}

// The bundle may hold more than the package proposes. The owner released only that.
func TestAnItemThatThePackageDoesntPropose(t *testing.T) {
	w := planned(t, func(d bundletest.Draft) {
		d["rpk2"]["inputs"] = slices.DeleteFunc(slices.Clone(d["rpk2"]["inputs"].([]any)), func(v any) bool { return v == "@wi4" })
	})
	w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""}))
	w.waits(t, 4, "release: ")
	w.waits(t, 2)
}

// Two packages may be released at once. Once another package replaces a release, what only the old one held isn't released any more.
func TestTheReleaseInForceCounts(t *testing.T) {
	for _, replaces := range []bool{false, true} {
		w := planned(t)
		first := w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""})).Release
		pkg := w.newer(t, 2) // it holds 1 and 2 alone, and both have changed
		w.waits(t, 2, "release: covers revision 1 of it, and the plan has 2 now")
		then := w.now()
		ask := Ask{pkg, execution, Budget{10, 900}, ""}
		if replaces {
			ask.Replaces = first
		}
		second := w.confirm(t, w.ask(t, ask)).Release
		w.waits(t, 2)
		if got := w.look(t, wi(2)).Plan[0].ID; got != second {
			t.Error(got)
		}
		if a, b := w.covers(t, wi(2), then).Ref.ID, w.covers(t, wi(4), then).Ref.ID; a != first || b != first || w.covers(t, wi(2), 0).Ref.ID != "" {
			t.Error("which one covered them then:", a, b)
		}
		if replaces {
			w.waits(t, 4, "release: no open")
		} else {
			w.waits(t, 4)
			w.readyAll(t, "")
			w.order(t, "3", "4", "5", "2") // the older release first
			for n, want := range map[int]scheduled{1: {second, 10, 2}, 2: {second, 10, 3}, 3: {first, 5, 4}, 4: {first, 5, 5}} {
				r := w.covers(t, wi(n), w.now())
				if got := (scheduled{r.Ref.ID, r.Sequence, r.Place}); got != want {
					t.Errorf("%d: %+v, want %+v", n, got, want)
				}
			}
		}
	}
}

func TestOnlyAWorkItemIsLookedAt(t *testing.T) {
	w := planned(t)
	w.fails(t, wi(8))
	w.fails(t, bundletest.ID("repo", 1))
}

func (w *work) fails(t *testing.T, item string) {
	t.Helper()
	if err := w.rig.Published.Read(func(v *store.View) error { _, err := w.judge.Look(ctx, v, item); return err }); err == nil {
		t.Error("it failed, and nobody was told")
	}
}

func (w *work) now() (at int64) {
	w.rig.Published.Read(func(v *store.View) error { at = v.Sequence(); return nil })
	return at
}

// scheduled is the release that covers an item, when that was saved, and the item's place in the plan.
type scheduled struct {
	release   string
	at, place int64
}

// covers is the release that covered an item at a sequence.
func (w *work) covers(t *testing.T, item string, at int64) (r store.Release) {
	t.Helper()
	if err := w.rig.Published.Read(func(v *store.View) (err error) { r, err = v.ReleaseOf(ctx, item, at); return err }); err != nil {
		t.Fatal(err)
	}
	return r
}
