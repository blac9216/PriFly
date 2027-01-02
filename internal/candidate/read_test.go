//go:build linux

package candidate

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	ctx = context.Background()
	tid = attempttest.ID
)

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

func (r *rig) command() store.Command { r.n++; return attempttest.Command(1000 + r.n) }

func (r *rig) now(id string) (rec map[string]any) {
	r.Helper()
	r.ok(r.Published.Read(func(v *store.View) (err error) { rec, err = Record(ctx, v, id); return err }))
	return rec
}

func (r *rig) put(rec map[string]any) {
	r.Helper()
	_, err := r.Lane.Submit(ctx, r.command(), func(*store.View) (w store.Write, _ error) { Save(&w, rec); w.Proofs = w.Needs(); return w, nil })
	r.ok(err)
}

// change saves a record with one member changed.
func (r *rig) change(id, member string, value any) {
	r.Helper()
	rec := r.now(id)
	rec[member] = value
	r.put(rec)
}

// handed has attempt n hand in body and end, for its Work Item, which is being implemented.
func (r *rig) handed(n int, body object) string {
	r.Helper()
	k := &saved.Keeper{Lane: r.Lane, Published: r.Published, Generation: 7, Actor: tid("act", 1), Now: func() time.Time { return attempttest.Start }}
	id, who := tid("att", n), r.Who(r.T, n)
	secret, b := attempts.Bind(who, attempttest.Start.Add(time.Hour), attempts.Result)
	_, err := k.Bind(ctx, r.command(), "work_item", b)
	raw, err2 := json.Marshal(body)
	msg, err3 := json.Marshal(attempts.Message{SchemaVersion: 1, Kind: attempts.Result, CommandID: r.command().ID, Identity: who, Status: "completed", Body: raw})
	r.ok(errors.Join(err, err2, err3))
	if reply, why, err := k.Accept(ctx, id, secret.Bytes(), msg, true, 0); err != nil || reply.Outcome != attempts.Released {
		r.Fatal(reply, why, err)
	}
	a := r.now(id)
	a["state"], a["terminal_result"] = "TERMINATED", "COMPLETED"
	r.put(a)
	if item := a["work_item"].(object)["id"].(string); r.now(item)["state"] != "IMPLEMENTING" {
		r.change(item, "state", "IMPLEMENTING")
	}
	return id
}

// reviews makes a Reviewer's attempt of one.
func (r *rig) reviews(attempt string) {
	r.Helper()
	a := r.now(attempt)
	a["role"], a["role_contract"], a["job_contract"] = "REVIEWER", "role.reviewer/v2", "review.candidate/v2"
	r.put(a)
}

func start(t *testing.T, types map[string]publication.Type) *rig {
	maps.Copy(types, saved.Types())
	return &rig{T: t, DB: attempttest.Admitted(t, types)}
}

func (r *rig) waiting(want ...string) {
	r.Helper()
	if all, err := Waiting(ctx, r.Published); err != nil || !slices.Equal(all, want) {
		r.Errorf("%q %v, want %q", all, err, want)
	}
}

func TestWhatWaitsForAVerdict(t *testing.T) {
	t.Parallel()
	r := start(t, map[string]publication.Type{})
	first, second, failed, elsewhere, reviewer := r.handed(3, nil), r.handed(24, nil), r.handed(4, nil), r.now(r.handed(5, nil)), r.handed(6, nil)
	r.change(failed, "terminal_result", "FAILED")
	r.change(elsewhere["work_item"].(object)["id"].(string), "state", "CANCELLED")
	r.reviews(reviewer)
	r.waiting(first, second) // of one Work Item
	if c, known, err := Of(ctx, r.Published, first); known || err != nil || c.ID != "" {
		t.Error(c, known, err)
	}
	r.put(attempttest.Fixture(t, "candidate", 2, tid("cnd", 1), map[string]any{"attempt": attempttest.At("worker_attempt", "att", 3), "missing": []any{"a", "b"},
		"revision": json.Number("0"), "work_item": map[string]any{"kind": "work_item", "id": tid("wi", 3), "revision": 2}}))
	r.waiting(second)
	for _, other := range []string{second, tid("att", 1)} { // one after it, of the same Work Item, and one before it
		if c, known, err := Of(ctx, r.Published, other); known || err != nil || c.ID != "" {
			t.Error(other, c, known, err)
		}
	}
	// The same after a restart.
	r.ok(errors.Join(r.Store.Copy(ctx, filepath.Join(r.Dir, "later")), r.Store.Close()))
	r.DB = attempttest.Open(t, r.Dir, "later", map[string]publication.Type{})
	r.waiting(second)
	c, known, err := Of(ctx, r.Published, first)
	if !known || err != nil || c.ID != tid("cnd", 1) || c.Verdict != Unchecked || c.Item != (store.Ref{Kind: "work_item", ID: tid("wi", 3), Revision: 2}) || strings.Join(c.Missing, " ") != "a b" {
		t.Errorf("%+v %v %v", c, known, err)
	}
}
