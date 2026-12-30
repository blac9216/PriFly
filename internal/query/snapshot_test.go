package query

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/store"
)

var ctx = context.Background()

func tid(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

// save writes revision n of a project as command n, with two events. The later one has the lower ID.
func save(t *testing.T, db *store.DB, n int) store.Stored {
	t.Helper()
	rec := map[string]any{"kind": "project", "schema_version": 1, "id": tid("prj", 1), "revision": n, "name": "p", "system_boundary": "b",
		"owner": map[string]any{"kind": "actor", "id": tid("act", 1)}, "baseline_policy": map[string]any{"kind": "policy", "id": tid("pol", 1), "revision": 1},
		"allowed_routes": []any{}, "documentation_locations": []any{}, "validation_environments": []any{}, "standards_profiles": []any{}}
	w := store.Write{Command: store.Command{ID: tid("cmd", n), Type: "project.change", TypeVersion: 1, Actor: tid("act", 1),
		Correlation: "test", RequestDigest: strings.Repeat("a", 64)}, Records: []map[string]any{rec}}
	if n == 1 { // the project names a policy
		w.Records = append(w.Records, map[string]any{"kind": "policy", "schema_version": 1, "id": tid("pol", 1), "revision": 1, "project": map[string]any{"kind": "project", "id": tid("prj", 1)}, "statement": "no paid API"})
	}
	for i := range 2 {
		w.Events = append(w.Events, store.Event{ID: tid("evt", 100+10*n-i), Type: "project.changed", TypeVersion: 1,
			Subject: store.Ref{Kind: "project", ID: tid("prj", 1), Revision: int64(n)}})
	}
	s, err := db.Write(ctx, w)
	must(t, err)
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func copied(t *testing.T, db *store.DB, path string) *store.View {
	t.Helper()
	must(t, db.Copy(ctx, path))
	v, err := store.OpenView(ctx, path)
	must(t, err)
	return v
}

func database(t *testing.T) (*store.DB, string) {
	t.Helper()
	dir := t.TempDir()
	must(t, store.Create(ctx, filepath.Join(dir, "factory.db"), tid("fac", 1), "v-test", time.Now))
	db, err := store.Open(ctx, filepath.Join(dir, "factory.db"))
	must(t, err)
	t.Cleanup(func() { db.Close() })
	return db, dir
}

// shows is what a reader sees: the sequence, the project's revision, and the events in order.
func shows(t *testing.T, v *store.View, after int64, limit int) string {
	t.Helper()
	b, found, err := v.Record(ctx, tid("prj", 1))
	must(t, err)
	var rec struct{ Revision int }
	var e struct{ ID string }
	_ = json.Unmarshal(b, &rec)
	s := fmt.Sprintf("sequence %d, project %t %d, events", v.Sequence(), found, rec.Revision)
	events, err := v.Events(ctx, after, limit)
	must(t, err)
	for _, b := range events {
		_ = json.Unmarshal(b, &e)
		s += " " + strings.TrimLeft(strings.TrimPrefix(e.ID, "evt_"), "0")
	}
	return s
}

func TestReadersSeeOnlyTheSnapshot(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0o022))
	db, dir := database(t)
	s := New(copied(t, db, filepath.Join(dir, "0")))
	early := copied(t, db, filepath.Join(dir, "early"))
	first := save(t, db, 1)
	save(t, db, 2)
	is := func(want string, after int64, limit int) {
		t.Helper()
		must(t, s.Read(func(v *store.View) error {
			if got := shows(t, v, after, limit); got != want {
				t.Errorf("a reader sees %q, want %q", got, want)
			}
			return nil
		}))
	}
	is("sequence 0, project false 0, events", 0, 9) // two are committed, none is published
	next := copied(t, db, filepath.Join(dir, "2"))
	must(t, s.Read(func(v *store.View) error {
		must(t, s.Read(func(*store.View) error { return s.Swap(next) })) // it waits for no reader, and nor does the next one
		is("sequence 2, project true 2, events 6e 6d 78 77", 0, 9)
		if got := shows(t, v, 0, 9); got != "sequence 0, project false 0, events" {
			t.Errorf("a reader's copy changed: %s", got)
		}
		return nil
	}))
	is("sequence 2, project true 2, events 78 77", 1, 9)
	is("sequence 2, project true 2, events 6e", 0, 1)
	is("sequence 2, project true 2, events", 0, -1)
	must(t, s.Read(func(v *store.View) error {
		r, found, err := v.Result(ctx, tid("cmd", 1))
		_, other, _ := v.Result(ctx, tid("cmd", 3))
		if !found || other || r.Sequence != 1 || string(r.Result) != string(first.Result) {
			t.Errorf("result %+v %t %t", r, found, other)
		}
		return err
	}))
	for _, v := range []*store.View{early, copied(t, db, filepath.Join(dir, "same"))} {
		if s.Swap(v) == nil {
			t.Errorf("a copy at sequence %d is accepted after 2", v.Sequence())
		}
		is("sequence 2, project true 2, events 6e 6d 78 77", 0, 9)
		must(t, v.Discard())
		_, _, result := v.Result(ctx, tid("cmd", 1))
		_, _, record := v.Record(ctx, tid("prj", 1))
		_, events := v.Events(ctx, 0, 9)
		if result == nil || record == nil || events == nil || s.Read(func(*store.View) error { return events }) != events {
			t.Errorf("reading a discarded copy gives %v, %v and %v, or Read hides it", result, record, events)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "[^f]*")); len(left) != 1 || left[0] != filepath.Join(dir, "2") {
		t.Errorf("copies left: %v", left)
	}
	if f, err := os.Stat(filepath.Join(dir, "2")); err != nil || f.Mode() != 0o600 || db.Copy(ctx, filepath.Join(dir, "2")) == nil {
		t.Errorf("the copy's mode is %v %v, or another is written over it", f.Mode(), err)
	}
	must(t, os.Remove(filepath.Join(dir, "2")))
	save(t, db, 3)
	must(t, s.Swap(copied(t, db, filepath.Join(dir, "3")))) // a file that can't be deleted stops nothing
	is("sequence 3, project true 3, events 82 81", 2, 9)
	save(t, db, 4)
	must(t, s.Swap(copied(t, db, filepath.Join(dir, "4"))))
	if _, err := os.Stat(filepath.Join(dir, "3")); !os.IsNotExist(err) {
		t.Errorf("a copy that nobody read is kept: %v", err)
	}
	if p, err := db.After(ctx, 1); err != nil || len(p) != 3 || p[0] != (store.Pending{Command: tid("cmd", 2), Sequence: 2}) {
		t.Errorf("after 1: %v %v", p, err)
	}
}
