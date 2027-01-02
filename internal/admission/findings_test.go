package admission

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/findings"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

func fnd(n int) string { return bundletest.ID("fnd", n) }

// triage is a plan's work with something that tracks its Findings.
type triage struct {
	*work
	*findings.Tracker
}

func tracked(t *testing.T) *triage {
	w := planned(t)
	return &triage{w, &findings.Tracker{Lane: w.rig.Lane}}
}

// reported saves a Finding about a Work Item, with what more says.
func (r *triage) reported(t *testing.T, n int, about string, more object, others ...map[string]any) {
	t.Helper()
	f := r.finding(t, r.pkg, n, store.Ref{Kind: "work_item", ID: about, Revision: 1})
	f["proposal"], f["treatment"], f["claim"] = "PLANNING_CHANGE", findings.Awaiting, fmt.Sprintf("claim %d", n)
	maps.Copy(f, more)
	r.n++
	r.write(t, r.n, append(others, f)...)
}

func (r *triage) command() store.Command { r.n++; return command(r.n) }

// of names Findings as they are now.
func (r *triage) of(t *testing.T, n ...int) (out []findings.Of) {
	t.Helper()
	for _, i := range n {
		at, _ := r.published(t, fnd(i))["revision"].(json.Number).Int64()
		out = append(out, findings.Of{ID: fnd(i), Revision: at})
	}
	return out
}

// told fails unless the answer is a release, or a refusal that says want.
func told(t *testing.T, want string, a publication.Answer, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if want == "" && a.Disposition != publication.Released || want != "" && (a.Rejection == nil || !strings.Contains(a.Rejection.Reason+": "+a.Rejection.Detail, want)) {
		t.Fatalf("%s %+v, want %q", a.Disposition, a.Rejection, want)
	}
}

// holds fails unless exactly these Findings hold up the Work Item or target.
func (r *triage) holds(t *testing.T, id string, n ...int) {
	t.Helper()
	want, ids := []string{}, ""
	for _, i := range n {
		want = append(want, fnd(i))
	}
	if err := r.rig.Published.Read(func(v *store.View) (err error) {
		ids, err = v.Blocking(ctx, []any{object{"id": id, "revision": 1}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(ids); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("%v hold up %s, want %v", got, id, want)
	}
}

func TestAFindingStaysOpenWhateverIsDecided(t *testing.T) {
	r := tracked(t)
	r.reported(t, 1, wi(2), nil)
	r.reported(t, 2, wi(2), object{"proposal": "FOLLOW_UP", "blocks": []any{exact(store.Ref{Kind: "work_item", ID: wi(2), Revision: 1})}})
	step := func(want string) func(publication.Answer, error) {
		return func(a publication.Answer, err error) {
			t.Helper()
			told(t, want, a, err)
			r.holds(t, wi(2), 1, 2) // whatever was decided
		}
	}
	first := r.published(t, fnd(1))
	step("needs a reason")(r.Hold(ctx, r.command(), r.of(t, 1)[0], " ", "u"))
	step("needs a reason")(r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", ""))
	if f := r.published(t, fnd(1)); !reflect.DeepEqual(f, first) {
		t.Error("a refusal changed it:", f)
	}
	hold, of := r.command(), r.of(t, 1)[0]
	for range 2 { // the first reply was lost
		step("")(r.Hold(ctx, hold, of, "too small", "when more is known"))
	}
	if f := r.published(t, fnd(1)); f["treatment"] != findings.Held || f["hold_reason"] != "too small" || f["reconsideration"] != "when more is known" || f["claim"] != "claim 1" {
		t.Error(f)
	}
	if _, err := r.Hold(ctx, hold, of, "another", "when more is known"); !errors.Is(err, publication.ErrConflict) {
		t.Error("the same command with another reason:", err)
	}
	if _, err := r.Hold(ctx, hold, r.of(t, 2)[0], "too small", "when more is known"); !errors.Is(err, publication.ErrConflict) {
		t.Error("the same command for another Finding:", err)
	}
	step("can't follow")(r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", "u"))
	step("STALE_REVISION: " + fnd(1) + " is at revision 2, and not at 1")(r.Reconsider(ctx, r.command(), []findings.Of{of}, "r"))
	step("needs a reason")(r.Reconsider(ctx, r.command(), r.of(t, 1), " "))
	step("named twice")(r.Reconsider(ctx, r.command(), r.of(t, 1, 1), "r"))
	step("INVALID_CONTENT: no Finding is named")(r.Reconsider(ctx, r.command(), nil, "r"))
	step("can't follow")(r.Reconsider(ctx, r.command(), r.of(t, 1, 2), "r")) // all or none
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 1), "more is known"))
	if f := r.published(t, fnd(1)); f["treatment"] != findings.Awaiting || f["hold_reason"] != nil || f["reconsideration"] != nil || f["reconsidered"] != "more is known" {
		t.Error(f)
	}
	step("")(r.Hold(ctx, r.command(), r.of(t, 2)[0], "r", "u"))
	step("")(r.Hold(ctx, r.command(), r.of(t, 1)[0], "r", "u"))
	step("")(r.Reconsider(ctx, r.command(), r.of(t, 1, 2), "both")) // at revisions 4 and 2
	for _, now := range r.of(t, 1, 2) {
		if f := r.published(t, now.ID); f["reconsidered"] != "both" || f["treatment"] != findings.Awaiting || now.Revision != map[string]int64{fnd(1): 5, fnd(2): 3}[now.ID] {
			t.Error(f)
		}
	}
	step("there is no Finding")(r.Hold(ctx, r.command(), findings.Of{ID: wi(2), Revision: 1}, "r", "u"))
	step("there is no Finding")(r.Hold(ctx, r.command(), findings.Of{ID: fnd(9), Revision: 1}, "r", "u"))
	said := map[string]int{}
	for _, event := range r.said(t, "finding.") {
		said[event]++
	}
	if want := map[string]int{"finding.hold": 3, "finding.hold.refused": 5, "finding.reconsider": 3, "finding.reconsider.refused": 5}; !maps.Equal(said, want) {
		t.Errorf("events %v, want %v", said, want)
	}
	for name, one := range findings.Types("elsewhere") {
		if !slices.Equal(one.Needs, []string{findings.HoldType, findings.BackType, "elsewhere"}) {
			t.Error(name, "doesn't wait for each of the others:", one.Needs)
		}
	}
}
