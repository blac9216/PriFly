package admission

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/scheduler"
	"github.com/blac9216/PriFly/internal/store"
)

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
	pkg   string
}

func planned(t *testing.T, more ...func(bundletest.Draft)) *work {
	d := five(t)
	for _, change := range more {
		change(d)
	}
	r, pkg := releasable(t, d)
	w := &work{releases: r, pkg: pkg}
	w.judge = &scheduler.Judge{}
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
	if !slices.Equal(kinds, []string{"phase_release"}) || v.Plan[0].ID != first || !errors.Is(v.Err(), scheduler.ErrHeld) {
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
