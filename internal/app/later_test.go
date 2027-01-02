//go:build linux

package app

import (
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

func TestWhichOneIsLater(t *testing.T) {
	db := attempttest.Admitted(t, map[string]publication.Type{})
	exact := func(kind, prefix string, n int) map[string]any {
		return map[string]any{"kind": kind, "id": attempttest.ID(prefix, n), "revision": 1}
	}
	base, n := []any{exact("delivery_baseline", "dbl", 1)}, 1000
	save := func(records ...map[string]any) store.Ref {
		t.Helper()
		n++
		_, err := db.Lane.Submit(t.Context(), attempttest.Command(n), func(*store.View) (w store.Write, _ error) {
			for i, rec := range records {
				w.Records = append(w.Records, rec)
				w.Events = append(w.Events, store.Event{ID: attempttest.ID("evt", 10*n+i), Type: "test.saved", TypeVersion: 1, Subject: store.Ref{Kind: rec["kind"].(string), ID: rec["id"].(string), Revision: 1}})
			}
			w.Proofs = w.Needs()
			return w, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return store.Ref{Kind: records[0]["kind"].(string), ID: records[0]["id"].(string), Revision: 1}
	}
	item := exact("work_item", "wi", 1)
	candidate := func(n int) store.Ref {
		return save(attempttest.Fixture(t, "candidate", 1, attempttest.ID("cnd", n), map[string]any{"work_item": item, "attempt": attempttest.At("worker_attempt", "att", n)}))
	}
	certificate := func(n int) store.Ref {
		return save(attempttest.Fixture(t, "acceptance_certificate", 0, attempttest.ID("crt", n), map[string]any{"work_item": item, "review": exact("review_result", "rvr", n), "candidate": exact("candidate", "cnd", 5)}),
			attempttest.Fixture(t, "review_result", 1, attempttest.ID("rvr", n), map[string]any{"round": n, "work_item": item, "baselines": base}))
	}
	evidence := attempttest.Fixture(t, "verification_evidence", 0, attempttest.ID("evd", 1), nil)
	of := evidence["subject"].(map[string]any)
	of["work_item"], of["verification_plan"], of["baselines"] = item, exact("verification_plan", "vpl", 1), base
	evidence["scope"].(map[string]any)["requirements"] = []any{exact("requirement", "req", 1)}
	save(evidence, attempttest.Fixture(t, "verification_plan", 0, attempttest.ID("vpl", 1), nil))
	later := func(a, b store.Ref) (is bool, err error) {
		err = db.Published.Read(func(v *store.View) (err error) { is, err = Later(t.Context(), v, a, b); return err })
		return is, err
	}
	var first store.Ref
	for _, save := range []func(int) store.Ref{candidate, certificate} {
		var second, third store.Ref
		first, second, third = save(5), save(3), save(9) // so neither order of the IDs is the right one
		for _, c := range []struct {
			a, b store.Ref
			want bool
		}{{second, first, true}, {first, second, false}, {third, second, true}, {second, third, false}, {first, first, false}} {
			if got, err := later(c.a, c.b); err != nil || got != c.want {
				t.Errorf("%s after %s: %v, %v", c.a.ID, c.b.ID, got, err)
			}
		}
	}
	missing := store.Ref{Kind: "candidate", ID: attempttest.ID("cnd", 7), Revision: 1}
	for _, c := range [][2]store.Ref{{missing, first}, {first, missing}} {
		if is, err := later(c[0], c[1]); err == nil || is {
			t.Error("one that isn't saved:", is, err)
		}
	}
}
