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

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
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
	w.n++
	w.write(t, w.n, like(t, kind, 0, n, more))
}

// like is the store's example of a kind, as revision 1 of number n, with other members.
func like(t *testing.T, kind string, example, n int, more object) object {
	t.Helper()
	b, err := os.ReadFile("../store/testdata/records/" + kind + ".json")
	var file struct{ Valid []object }
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if err = errors.Join(err, d.Decode(&file)); err != nil {
		t.Fatal(err)
	}
	rec := file.Valid[example]
	delete(rec, "provenance")
	rec["id"], rec["revision"] = bundletest.ID(strings.Split(rec["id"].(string), "_")[0], n), json.Number("1")
	maps.Copy(rec, more)
	for name, value := range more {
		if value == nil {
			delete(rec, name)
		}
	}
	return rec
}

func (w *work) look(t *testing.T, item string) (v scheduler.Verdict) {
	t.Helper()
	if err := w.rig.Published.Read(func(view *store.View) (err error) { v, err = w.judge.Look(ctx, view, item); return err }); err != nil {
		t.Fatal(err)
	}
	return v
}

// waits fails unless the item waits for exactly these, each given as "why: part of the words".
func (w *work) waits(t *testing.T, n int, want ...string) {
	t.Helper()
	got := w.look(t, wi(n)).Waits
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
	if got := w.look(t, wi(n)).Waits; len(got) != 1 || !slices.Equal(got[0].About, want) {
		t.Errorf("%d waits for %v, want it about %q", n, got, want)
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

func TestAnActiveBlockerHoldsOnlyItsItem(t *testing.T) {
	w := released(t)
	block := object{"work_item": named("work_item", wi(2)), "reason": "too big", "clear_condition": "a new plan", "cause": exact(store.Ref{Kind: "work_item", ID: wi(2), Revision: 1})}
	w.save(t, "work_item_blocker", 1, block)
	w.waits(t, 2, "blocker: too big. It ends when: a new plan")
	w.names(t, 2, bundletest.ID("blk", 1))
	w.waits(t, 4)
	w.set(t, bundletest.ID("blk", 1), object{"state": "CLEARED"})
	w.waits(t, 2)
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

func TestAnAttemptHoldsItsItemUntilItEnded(t *testing.T) {
	w := released(t)
	w.save(t, "worker_attempt", 5, object{"work_item": named("work_item", wi(2)), "inputs": []any{}, "outputs": []any{}, "input_artifacts": []any{}, "manifest": w.published(t, w.pkg)["manifest"], "state": "RUNNING", "cancellation": nil, "evidence": []any{}, "predecessor": nil})
	for _, state := range []string{"ADMITTED", "RUNNING", "DRAINING"} {
		w.set(t, bundletest.ID("att", 5), object{"state": state})
		w.waits(t, 2, "attempt: is "+state)
		w.names(t, 2, bundletest.ID("att", 5))
	}
	w.set(t, bundletest.ID("att", 5), object{"state": "TERMINATED", "terminal_result": "FAILED"})
	w.waits(t, 2)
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
		if a, b := w.asOf(t, wi(2), then), w.asOf(t, wi(4), then); a != first || b != first || w.asOf(t, wi(2), 0) != "" {
			t.Error("which one covered them then:", a, b)
		}
		if replaces {
			w.waits(t, 4, "release: no open")
		} else {
			w.waits(t, 4)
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

// asOf is the release that covered an item at a sequence.
func (w *work) asOf(t *testing.T, item string, at int64) (id string) {
	t.Helper()
	if err := w.rig.Published.Read(func(v *store.View) error { r, err := v.ReleaseOf(ctx, item, at); id = r.Ref.ID; return err }); err != nil {
		t.Fatal(err)
	}
	return id
}
