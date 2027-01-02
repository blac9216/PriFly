// Package attempttest gives tests a published database with Worker Attempts, and a lane that publishes to it.
package attempttest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx = context.Background()

// ID is record n of a kind.
func ID(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

// At names record n of a kind.
func At(kind, prefix string, n int) map[string]any {
	return map[string]any{"kind": kind, "id": ID(prefix, n)}
}

func exact(kind, prefix string) map[string]any {
	m := At(kind, prefix, 1)
	m["revision"] = 1
	return m
}

// Port publishes, unless Fail is set. It calls Before first.
type Port struct {
	Fail   atomic.Pointer[context.CancelFunc]
	Before atomic.Pointer[func()]
	Groups atomic.Int32 // that are published
	Full   atomic.Bool  // the storage limit is reached
}

// Admit refuses what isn't control work once Full is set.
func (p *Port) Admit(context.Context, *store.View) error {
	if p.Full.Load() {
		return publication.ErrStorageFull
	}
	return nil
}

// ErrDown is how it fails.
var ErrDown = errors.New("the storage fails")

func (*Port) Take(context.Context, *store.View, store.Size, *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error) {
	room := r2transport.Room{Bytes: 1 << 30, Writes: 4096, Requests: 10_000}
	a, err := (&r2transport.Adapter{Name: "x", Generation: 7}).Open(r2transport.Grant{ID: "g", Generation: 7, Adapter: "x", Class: r2transport.Ordinary, Prefixes: []string{"a/"}, Room: room, Until: time.Now().Add(time.Minute)})
	if err != nil {
		return nil, nil, err
	}
	t, err := a.Ticket(r2transport.Room{})
	return t, nil, err
}
func (*Port) Give(*r2transport.Ticket) {}

func (p *Port) Publish(context.Context, publication.Group, *r2transport.Ticket) error {
	if f := p.Before.Load(); f != nil {
		(*f)()
	}
	if f := p.Fail.Load(); f != nil {
		(*f)()
		return ErrDown
	}
	p.Groups.Add(1)
	return nil
}

// DB is a database, its published copy, and the lane between them, in generation 7.
type DB struct {
	Store     *store.DB
	Port      *Port
	Lane      *publication.Lane
	Published *query.Snapshot
	Dir       string
}

// Open opens dir, whose published position is the copy named from.
func Open(t *testing.T, dir, from string, types map[string]publication.Type) *DB {
	t.Helper()
	db, err := store.Open(ctx, filepath.Join(dir, "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	d := &DB{Store: db, Port: &Port{}, Dir: dir}
	t.Cleanup(func() {
		// What is committed is still published behind the test's back, into dir, which Go is about to remove.
		for end := time.Now().Add(5 * time.Second); d.Lane != nil && time.Now().Before(end); time.Sleep(time.Millisecond) {
			if _, failed, holds := d.Lane.Pending(); !holds || failed != nil {
				break
			}
		}
		db.Close()
	})
	v, err := store.OpenView(ctx, filepath.Join(dir, from))
	if err != nil {
		t.Fatal(err)
	}
	d.Published = query.New(v)
	types["test.import"] = publication.Type{}
	if d.Lane, err = publication.New(ctx, db, d.Port, d.Published, types, 7, dir, d.Port); err != nil {
		t.Fatal(err)
	}
	return d
}

// Start is a time for the tests' clocks.
var Start = time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC)

// Fixture is the store's fixture n of a kind, with set. A nil leaves the member out.
func Fixture(t *testing.T, kind string, n int, id string, set map[string]any) map[string]any {
	t.Helper()
	_, here, _, _ := runtime.Caller(0) // the callers are in folders of several depths
	b, err := os.ReadFile(filepath.Join(filepath.Dir(here), "../../store/testdata/records", kind+".json"))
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

// attempt is an attempt for the Work Item with its number, but 24 is for Work Item 3 too, and 25 and 26 are for none.
func attempt(t *testing.T, n int, state string) map[string]any {
	of, set := 1, map[string]any{"state": state, "terminal_result": nil, "cancellation": nil, "superseded_by": nil, "predecessor": nil,
		"route": At("route", "rte", 9), "inputs": []any{}, "outputs": []any{}, "evidence": []any{}} // the writer refuses names of records that aren't saved
	if n > 24 {
		of, set["subject"] = 5, exact("delivery_baseline", "dbl")
	} else if set["work_item"] = At("work_item", "wi", n); n == 24 {
		set["work_item"] = At("work_item", "wi", 3)
	}
	return Fixture(t, "worker_attempt", of, ID("att", n), set)
}

func item(t *testing.T, n int) map[string]any {
	return Fixture(t, "work_item", 0, ID("wi", n), map[string]any{"project": At("project", "prj", 1), "repository": At("repository", "repo", 1),
		"delivery_baseline": exact("delivery_baseline", "dbl"), "requirements": []any{exact("requirement", "req")}, "enables": []any{At("work_item", "wi", 1)}})
}

// Command is command n. Whoever saves something with it sets its type and digest.
func Command(n int) store.Command {
	return store.Command{ID: ID("cmd", n), Type: "test.import", TypeVersion: 1, Actor: ID("act", 1), Correlation: "test", RequestDigest: strings.Repeat("a", 64)}
}

// plan is the kinds of record that a project's and a Work Item's planning names, each with its prefix.
var plan = map[string]string{"policy": "pol", "planning_record": "plr", "phase_release": "phr", "review_package": "pkg",
	"constraint": "cst", "implementation_envelope": "ien", "execution_envelope": "xen"}

// planned is what each file of the plan holds.
var planned = []byte("a planned file")

// first makes v name each plan record's revision 1, and planned as each file.
func first(v any) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			first(one)
		}
	case map[string]any:
		kind, _ := v["kind"].(string)
		if prefix := plan[kind]; prefix != "" {
			v["id"], v["revision"] = ID(prefix, 1), 1
		}
		if digest, _ := v["digest"].(string); v["location"] != nil && digest != "" {
			v["digest"] = fmt.Sprintf("%x", sha256.Sum256(planned))
			v["location"], v["size"] = "sqlite:artifact_blob/"+v["digest"].(string), len(planned)
		}
		for _, one := range v {
			first(one)
		}
	}
}

// imported is a write of records as command n.
func imported(n int, records ...map[string]any) store.Write {
	w := store.Write{Command: Command(n), Records: records}
	for _, r := range w.Records {
		first(r)
	}
	w.Proofs = w.Needs()
	for i, r := range w.Records {
		w.Events = append(w.Events, store.Event{ID: ID("evt", 100*n+i), Type: "test.imported", TypeVersion: 1, Subject: store.Ref{Kind: r["kind"].(string), ID: r["id"].(string), Revision: 1}})
	}
	return w
}

// Begin is a published database with attempts 1 and 2, which run.
func Begin(t *testing.T, types map[string]publication.Type) *DB {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "factory.db")
	if err := store.Create(ctx, path, ID("fac", 1), "v-test", time.Now); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	none, project := []any{}, At("project", "prj", 1)
	w := imported(1,
		Fixture(t, "project", 0, ID("prj", 1), map[string]any{"documentation_locations": none}),
		Fixture(t, "repository", 0, ID("repo", 1), map[string]any{"project": project, "capabilities": none, "protection_evidence": nil}),
		Fixture(t, "requirement", 0, ID("req", 1), map[string]any{"project": project, "edges": none}),
		Fixture(t, "delivery_baseline", 0, ID("dbl", 1), map[string]any{"project": project, "members": []any{exact("requirement", "req")}, "predecessor": nil, "evidence": none,
			"thresholds": []any{map[string]any{"name": "change size limit", "value": 300, "unit": "net lines"}, map[string]any{"name": "change size limit", "value": 15, "unit": "files"}}}),
		Fixture(t, "policy", 0, ID("pol", 1), nil), Fixture(t, "planning_record", 0, ID("plr", 1), nil), Fixture(t, "phase_release", 0, ID("phr", 1), nil), Fixture(t, "review_package", 0, ID("pkg", 1), nil),
		Fixture(t, "constraint", 0, ID("cst", 1), nil), Fixture(t, "implementation_envelope", 0, ID("ien", 1), nil), Fixture(t, "execution_envelope", 0, ID("xen", 1), nil),
		item(t, 1), item(t, 2), attempt(t, 1, "RUNNING"), attempt(t, 2, "RUNNING"))
	w.Bodies = [][]byte{planned}
	_, err = db.Write(ctx, w)
	if err := errors.Join(err, db.Copy(ctx, filepath.Join(dir, "seed")), db.Close()); err != nil {
		t.Fatal(err)
	}
	return Open(t, dir, "seed", types)
}

// Admitted is Begin with attempts 3 to 26, which are ADMITTED. 23 is cancelled too.
func Admitted(t *testing.T, types map[string]publication.Type) *DB {
	t.Helper()
	d := Begin(t, types)
	var records []map[string]any
	for n := 3; n <= 26; n++ {
		if n <= 23 {
			records = append(records, item(t, n))
		}
		records = append(records, attempt(t, n, "ADMITTED"))
		if n == 23 {
			records[len(records)-1]["cancellation"] = map[string]any{"command": At("command_result", "cmd", 1), "reason": "test"}
		}
	}
	w := imported(2, records...)
	if a, err := d.Lane.Submit(ctx, w.Command, func(*store.View) (store.Write, error) { return w, nil }); err != nil || a.Disposition != publication.Released {
		t.Fatal(a, err)
	}
	return d
}

// Who is what a binding of the attempt repeats. Its subject is the stored Work Item 1, whatever the attempt works on.
func (d *DB) Who(t *testing.T, attempt int) attempts.Identity {
	t.Helper()
	var item []byte
	if err := d.Published.Read(func(v *store.View) (err error) { item, _, err = v.Record(ctx, ID("wi", 1)); return err }); err != nil {
		t.Fatal(err)
	}
	c := func(c string) string { return strings.Repeat(c, 64) }
	return attempts.Identity{Attempt: ID("att", attempt), Run: ID("run", 1), Generation: 7, Role: "implementer", Job: "implement.change/v1",
		Subject: attempts.Subject{ID: ID("wi", 1), Revision: 1, Digest: fmt.Sprintf("%x", sha256.Sum256(item))}, Manifests: attempts.Manifests{Prompt: c("2"), Tool: c("3"), Output: c("4")}}
}
