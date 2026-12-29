package saved

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx = context.Background()

func tid(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

var at = func(kind, prefix string) map[string]any { return map[string]any{"kind": kind, "id": tid(prefix, 1)} }

// port publishes, unless fail is set.
type port struct {
	fail atomic.Pointer[context.CancelFunc]
}

var errDown = errors.New("the storage fails")

func (p *port) Publish(context.Context, publication.Group) error {
	if f := p.fail.Load(); f != nil {
		(*f)()
		return errDown
	}
	return nil
}

type rig struct {
	*Keeper
	db   *store.DB
	port *port
	dir  string
}

// open opens a keeper on dir, whose published position is the copy named from.
func open(t *testing.T, dir, from string) *rig {
	t.Helper()
	db, err := store.Open(ctx, filepath.Join(dir, "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v, err := store.OpenView(ctx, filepath.Join(dir, from))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{db: db, port: &port{}, dir: dir}
	r.Keeper = &Keeper{Published: query.New(v)}
	if r.Lane, err = publication.New(ctx, db, r.port, r.Published, Types(), 7, dir); err != nil {
		t.Fatal(err)
	}
	return r
}

var start = time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC)

// fixture is the store's fixture n of a kind, with set. A nil leaves the member out.
func fixture(t *testing.T, kind string, n int, id string, set map[string]any) map[string]any {
	t.Helper()
	b, err := os.ReadFile("../../store/testdata/records/" + kind + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Valid []map[string]any }
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&f); err != nil {
		t.Fatal(err)
	}
	rec := f.Valid[n]
	delete(rec, "provenance")
	rec["id"], rec["revision"] = id, 1
	maps.Copy(rec, set)
	maps.DeleteFunc(rec, func(_ string, v any) bool { return v == nil })
	return rec
}

// begin is a published database with two attempts.
func begin(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "factory.db")
	if err := store.Create(ctx, path, tid("fac", 1), "v-test", time.Now); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	exact := func(kind, prefix string) map[string]any { m := at(kind, prefix); m["revision"] = 1; return m }
	none := []any{} // the writer refuses names of records that aren't saved
	attempt := map[string]any{"work_item": at("work_item", "wi"), "inputs": none, "outputs": none, "evidence": none}
	w := store.Write{Command: command(1), Records: []map[string]any{
		fixture(t, "project", 0, tid("prj", 1), map[string]any{"documentation_locations": none}),
		fixture(t, "repository", 0, tid("repo", 1), map[string]any{"project": at("project", "prj"), "capabilities": none, "protection_evidence": nil}),
		fixture(t, "requirement", 0, tid("req", 1), map[string]any{"project": at("project", "prj"), "edges": none}),
		fixture(t, "delivery_baseline", 0, tid("dbl", 1), map[string]any{"project": at("project", "prj"), "members": []any{exact("requirement", "req")}, "predecessor": nil, "evidence": none}),
		fixture(t, "work_item", 0, tid("wi", 1), map[string]any{"project": at("project", "prj"), "repository": at("repository", "repo"),
			"delivery_baseline": exact("delivery_baseline", "dbl"), "requirements": []any{exact("requirement", "req")}, "enables": []any{at("work_item", "wi")}}),
		fixture(t, "worker_attempt", 1, tid("att", 1), attempt), fixture(t, "worker_attempt", 1, tid("att", 2), attempt)}}
	w.Command.Type, w.Command.TypeVersion = "test.import", 1
	w.Proofs = w.Needs()
	for i, r := range w.Records {
		w.Events = append(w.Events, store.Event{ID: tid("evt", i), Type: "test.imported", TypeVersion: 1, Subject: store.Ref{Kind: r["kind"].(string), ID: r["id"].(string), Revision: 1}})
	}
	_, err = db.Write(ctx, w)
	if err := errors.Join(err, db.Copy(ctx, filepath.Join(dir, "seed")), db.Close()); err != nil {
		t.Fatal(err)
	}
	return open(t, dir, "seed")
}

func command(n int) store.Command {
	return store.Command{ID: tid("cmd", n), Type: "set by Bind", Actor: tid("act", 1), Correlation: "test", RequestDigest: strings.Repeat("a", 64)}
}

// who is what a binding of the attempt repeats. Its subject is the stored Work Item.
func (r *rig) who(t *testing.T, attempt int) attempts.Identity {
	t.Helper()
	var item []byte
	if err := r.Published.Read(func(v *store.View) (err error) { item, _, err = v.Record(ctx, tid("wi", 1)); return err }); err != nil {
		t.Fatal(err)
	}
	d := func(c string) string { return strings.Repeat(c, 64) }
	return attempts.Identity{Attempt: tid("att", attempt), Run: tid("run", 1), Generation: 7, Role: "implementer", Job: "implement.change/v1",
		Subject: attempts.Subject{ID: tid("wi", 1), Revision: 1, Digest: fmt.Sprintf("%x", sha256.Sum256(item))}, Manifests: attempts.Manifests{Prompt: d("2"), Tool: d("3"), Output: d("4")}}
}

func TestABindingSurvivesARestart(t *testing.T) {
	r := begin(t)
	secret, b := attempts.Bind(r.who(t, 1), start.Add(time.Hour+time.Nanosecond), attempts.Progress, attempts.Result)
	leaves, leave := context.WithCancel(ctx)
	r.port.fail.Store(&leave) // the binding is saved but not published when its caller leaves
	if a, err := r.Bind(leaves, command(2), "work_item", b); err != nil || a.Disposition != publication.Unresolved {
		t.Fatalf("bind: %+v %v", a, err)
	}
	if _, found, err := r.Load(ctx, tid("att", 1)); found || err != nil {
		t.Fatalf("a binding that is not published is there: %v", err)
	}
	for failed := error(nil); !errors.Is(failed, errDown); _, failed, _ = r.Lane.Pending() {
		time.Sleep(time.Millisecond) // the lane's own attempt may still run
	}
	r.port.fail.Store(nil)
	if err := r.Lane.Retry(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Bind(ctx, command(3), "work_item", b); err == nil {
		t.Fatal("an attempt has two bindings")
	}
	if alone := Types()[BindType]; alone.Shares() || alone.ForgetsRejections {
		t.Error("a binding may be published with others, or its rejection forgotten")
	}
	if err := errors.Join(r.db.Copy(ctx, filepath.Join(r.dir, "later")), r.db.Close()); err != nil {
		t.Fatal(err)
	}
	r = open(t, r.dir, "later")
	got, found, err := r.Load(ctx, tid("att", 1))
	if err != nil || !found || !reflect.DeepEqual(got, b) {
		t.Fatalf("loaded %+v %t %v, want %+v", got, found, err, b)
	}
	if _, found, err := r.Load(ctx, tid("att", 2)); found || err != nil {
		t.Fatalf("another attempt's binding: %t %v", found, err)
	}
	raw, _ := json.Marshal(attempts.Message{SchemaVersion: 1, Kind: attempts.Result, CommandID: tid("cmd", 10), Identity: r.who(t, 1), Status: "completed", Body: json.RawMessage("1")})
	for _, s := range []attempts.State{{Now: start, Generation: 7, Running: true}, {Now: b.Expires, Generation: 7, Running: true}, {Now: start, Generation: 8, Running: true}} {
		for _, p := range [][]byte{secret.Bytes(), []byte("wrong")} {
			if before, after := attempts.Decide(b, p, raw, s), attempts.Decide(got, p, raw, s); !reflect.DeepEqual(before, after) {
				t.Errorf("decided %+v before and %+v after", before, after)
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(r.dir, "*"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err != nil || bytes.Contains(b, secret.Bytes()) {
			t.Errorf("%s holds the secret (%v)", f, err)
		}
	}
}

// A caller that lost the answer, and perhaps the secret too, learns whether this binding is saved.
func TestARepeatedBindIsTheSameOrRefused(t *testing.T) {
	r := begin(t)
	_, b := attempts.Bind(r.who(t, 1), start, attempts.Result)
	_, secret := attempts.Bind(r.who(t, 1), start, attempts.Result)
	attempt := b
	attempt.Attempt = tid("att", 2)
	for n, sent := range []attempts.Binding{b, b, secret, attempt, b} {
		a, err := r.Bind(ctx, command(2), "work_item", sent)
		if same := n < 2 || n == 4; same != (err == nil && a.Disposition == publication.Released) || !same && !errors.Is(err, publication.ErrConflict) {
			t.Errorf("binding %d: %+v %v", n, a, err)
		}
	}
}

// A binding that isn't whole is an error, never a missing binding or one with an empty value.
func TestABrokenBindingIsAnError(t *testing.T) {
	r := begin(t)
	for n := range 2 {
		_, b := attempts.Bind(r.who(t, n+1), start.In(time.FixedZone("x", 3600)), attempts.Result)
		if _, err := r.Bind(ctx, command(n+10), "requirement", b); err == nil {
			t.Fatal("a Work Item is bound as another kind")
		}
		if a, err := r.Bind(ctx, command(n+2), "work_item", b); err != nil || a.Disposition != publication.Released {
			t.Fatalf("bind: %+v %v", a, err)
		}
	}
	review, _ := store.Canonical(fixture(t, "review_result", 0, tid("rvr", 1), map[string]any{"attempt": at("worker_attempt", "att"),
		"provenance": map[string]any{"actor": at("actor", "act"), "causation": at("command_result", "cmd"), "application_sequence": 1}}))
	const set, end = "UPDATE record_content SET bytes = CAST(", " AS BLOB) WHERE kind = 'attempt_binding'"
	for i, change := range []string{set + "substr(bytes, 1, 40)" + end, set + "json_remove(bytes, '$.expires')" + end, set + "json_set(bytes, '$.secret_digest', 'aa')" + end,
		set + "json_set(bytes, '$.attempt.id', '" + tid("att", 2) + "')" + end, set + "(SELECT bytes FROM record_content WHERE kind = 'work_item')" + end, set + "'" + string(review) + "'" + end,
		"DELETE FROM record_content WHERE kind = 'attempt_binding'", "DELETE FROM record_revision WHERE kind = 'attempt_binding'",
		"UPDATE attempt_binding SET revision = 2, result_command_id = 'lost', result_digest = 'lost', result_size = 1"} {
		path := filepath.Join(r.dir, fmt.Sprint("broken", i))
		if err := r.db.Copy(ctx, path); err != nil {
			t.Fatal(err)
		}
		file, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.Exec(change)
		v, e := store.OpenView(ctx, path)
		if err = errors.Join(err, file.Close(), e); err != nil {
			t.Fatal(err)
		}
		k := Keeper{Published: query.New(v)}
		raw, whole, _ := v.Binding(ctx, tid("att", 1))
		if got, found, err := k.Load(ctx, tid("att", 1)); err == nil || found || whole && raw == nil || !strings.Contains(err.Error(), tid("att", 1)) {
			t.Errorf("%s: %+v %t %v", change, got, found, err)
		}
		v.Discard()
		if _, _, err := k.Load(ctx, tid("att", 1)); err == nil {
			t.Error("a copy that can't be read has no binding")
		}
	}
}
