package admission

import (
	"errors"
	"fmt"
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
		if !slices.Contains(one.Reason, fmt.Sprintf("%s: %d", l.Name, l.Total)) && l.Name != closure.Merged {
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
	w.report(t, closure.Open, 1, append(none, rows(closure.Work, "it is planned, and the owner's release doesn't cover it", 1, 2, 3, 4, 5)...)...)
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
	w.report(t, closure.Open, 1, append(none, rows(closure.Work, "it is planned, and", 1, 2)...)...)
}

func TestAReleasedPlanIsNoReleasedWork(t *testing.T) {
	w := planned(t, bundletest.Set("rpk2", "proposed_release", "DELIVERY_PLANNING"))
	w.confirm(t, w.ask(t, Ask{w.pkg, "DELIVERY_PLANNING", Budget{10, 900}, ""}))
	w.report(t, closure.Open, 1, append([]string{closure.Release + " " + initiative + ": the owner released no work of it"}, rows(closure.Work, "it is planned, and", 1, 2, 3, 4, 5)...)...)
}

func TestEachItemIsMergedForItself(t *testing.T) {
	w := released(t)
	work, merged := rows(closure.Work, "", 1, 2, 3, 4, 5), rows(closure.Merged, "", 1, 2, 3, 4, 5)
	w.state(t, "INTEGRATED", 2, 3, 4)
	w.state(t, "MERGE_PENDING", 5)
	w.report(t, closure.Open, 0, slices.Concat([]string{work[0], work[4]}, merged[1:4])...)
	w.state(t, "INTEGRATED", 5)
	for _, state := range []string{"PROPOSED", "READY", "IMPLEMENTING", "IN_REVIEW", "ACCEPTED", "MERGE_PENDING", "CANCELLED"} {
		w.state(t, state, 1)
		w.report(t, closure.Open, 0, slices.Concat(work[:1], merged[1:])...)
	}
	w.state(t, "INTEGRATED", 1)
	w.report(t, closure.Review, 0, merged...)
}

// What only a package proposes that nobody released is no promise.
func TestTheReleasesInForceCount(t *testing.T) {
	for _, replaces := range []bool{false, true} {
		w := planned(t)
		first := w.confirm(t, w.ask(t, Ask{w.pkg, execution, Budget{10, 900}, ""})).Release
		pkg := w.newer(t, 2) // it holds 1 and 2 alone
		all := rows(closure.Work, "", 1, 2, 3, 4, 5)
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
		w.report(t, closure.Open, 1, all[:2]...)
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
