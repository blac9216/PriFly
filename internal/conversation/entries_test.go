//go:build linux

package conversation

import (
	"context"
	"reflect"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx, tid = context.Background(), attempttest.ID

// rig is a published database, and commands that change it.
type rig struct {
	*testing.T
	*attempttest.DB
	n int
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func exact(kind, prefix string, n int) map[string]any {
	return map[string]any{"kind": kind, "id": tid(prefix, n), "revision": 1}
}

// put saves record n of a kind, made from the store's example of it.
func (r *rig) put(kind, prefix string, n, example int, set map[string]any) {
	r.Helper()
	r.n++
	rec := attempttest.Fixture(r.T, kind, example, tid(prefix, n), set)
	_, err := r.Lane.Submit(ctx, attempttest.Command(1000+r.n), func(*store.View) (w store.Write, _ error) {
		w.Records = []map[string]any{rec}
		w.Events = []store.Event{{ID: candidate.NewID("evt"), Type: "test.saved", TypeVersion: 1, Subject: store.Ref{Kind: kind, ID: tid(prefix, n), Revision: 1}}}
		return w, nil
	})
	r.ok(err)
}

func (r *rig) entries(item int) (all []Entry) {
	r.Helper()
	r.ok(r.Published.Read(func(v *store.View) (err error) { all, err = Entries(ctx, v, tid("wi", item)); return err }))
	return all
}

func TestEntriesComeInOrder(t *testing.T) {
	r := &rig{T: t, DB: attempttest.Admitted(t, map[string]publication.Type{})}
	for n, item := range []int{1, 1, 2} { // their IDs go down, so the order isn't theirs
		var before map[string]any
		if n == 1 {
			before = attempttest.At("conversation_entry", "cve", 9)
		}
		r.put("candidate", "cnd", n+1, 1, map[string]any{"work_item": exact("work_item", "wi", item), "attempt": attempttest.At("worker_attempt", "att", n+1)})
		set := map[string]any{"work_item": exact("work_item", "wi", item), "source": exact("candidate", "cnd", n+1), "predecessor": nil, "findings": []any{}, "evidence": []any{},
			"author": map[string]any{"role": "IMPLEMENTER", "attempt": attempttest.At("worker_attempt", "att", n+1)}}
		if before != nil {
			set["predecessor"] = before
		}
		r.put("conversation_entry", "cve", 9-n, 0, set)
	}
	all := r.entries(1)
	if len(all) != 2 || all[0].ID != tid("cve", 9) {
		t.Fatalf("%+v", all)
	}
	want := Entry{Ref: store.Ref{Kind: "conversation_entry", ID: tid("cve", 8), Revision: 1}, Item: store.Ref{Kind: "work_item", ID: tid("wi", 1), Revision: 1}, Entry: "CORRECTIONS_SUBMITTED", Round: 1,
		Source: store.Ref{Kind: "candidate", ID: tid("cnd", 2), Revision: 1}, Predecessor: store.Ref{Kind: "conversation_entry", ID: tid("cve", 9)},
		Before: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Findings: []store.Ref{}, Evidence: []store.Ref{}, Renderer: 1, Destinations: []string{"PULL_REQUEST", "ISSUE"}}
	want.Author.Role, want.Author.Attempt = "IMPLEMENTER", store.Ref{Kind: "worker_attempt", ID: tid("att", 2)}
	if !reflect.DeepEqual(all[1], want) {
		t.Errorf("%+v\nis not\n%+v", all[1], want)
	}
	gone, stop := context.WithCancel(ctx)
	stop()
	if err := r.Published.Read(func(v *store.View) error { _, err := Entries(gone, v, tid("wi", 1)); return err }); err == nil {
		t.Error("an exchange that couldn't be read looks empty")
	}
}
