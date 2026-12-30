package query

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/store"
)

// fixture is the store's sample number n of a kind, as revision 1 of id, with other values. A nil value removes one.
func fixture(t *testing.T, kind string, n int, id string, set map[string]any) map[string]any {
	t.Helper()
	b, err := os.ReadFile("../store/testdata/records/" + kind + ".json")
	must(t, err)
	var f struct{ Valid []map[string]any }
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	must(t, d.Decode(&f))
	rec := f.Valid[n]
	delete(rec, "provenance")
	first(rec)
	rec["id"], rec["revision"] = id, 1
	maps.Copy(rec, set)
	maps.DeleteFunc(rec, func(_ string, v any) bool { return v == nil })
	return rec
}

// plan are the kinds that the samples of the others name.
var plan = map[string]string{"policy": "pol", "planning_record": "plr", "requirement": "req", "delivery_baseline": "dbl", "phase_release": "phr", "review_package": "pkg"}

// first makes every reference to a plan's record name number 1, at revision 1, and to a repository number 1, and keeps every artifact outside.
func first(v any) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			first(one)
		}
	case map[string]any:
		if kind, _ := v["kind"].(string); plan[kind] != "" {
			v["id"], v["revision"] = tid(plan[kind], 1), 1
		} else if kind == "repository" {
			v["id"] = tid("repo", 1)
		}
		if v["location"] != nil {
			v["location"] = fmt.Sprintf("r2://%s/%s", v["digest"], v["size"])
		}
		for _, one := range v {
			first(one)
		}
	}
}

type rig struct {
	*Reader
	db  *store.DB
	dir string
	n   int
}

func (r *rig) write(t *testing.T, records ...map[string]any) {
	t.Helper()
	r.n++
	w := store.Write{Command: store.Command{ID: tid("cmd", 100+r.n), Type: "test", TypeVersion: 1, Actor: tid("act", 1), Correlation: "test", RequestDigest: strings.Repeat("a", 64)}, Records: records}
	for i, rec := range records {
		w.Events = append(w.Events, store.Event{ID: tid("evt", 1000*r.n+i), Type: "test", TypeVersion: 1, Subject: store.Ref{Kind: rec["kind"].(string), ID: rec["id"].(string), Revision: int64(rec["revision"].(int))}})
	}
	w.Proofs = w.Needs()
	_, err := r.db.Write(ctx, w)
	must(t, err)
}

// attention is an open item with one part.
func attention(t *testing.T, id, condition string) map[string]any {
	return fixture(t, "attention_item", 0, id, map[string]any{"scope": []any{ref("project", tid("prj", 1))}, "condition": condition,
		"parts": map[string]any{"what_happened": map[string]any{"author": map[string]any{"producer": "p"}, "facts": "f", "evidence": []any{exact("project", tid("prj", 1), 1)}}}})
}

func (r *rig) publish(t *testing.T) {
	t.Helper()
	must(t, r.Published.Swap(copied(t, r.db, filepath.Join(r.dir, fmt.Sprint("copy", r.n)))))
}

func ref(kind, id string) map[string]any { return map[string]any{"kind": kind, "id": id} }
func exact(kind, id string, n int) map[string]any {
	return map[string]any{"kind": kind, "id": id, "revision": n}
}

// begin is a published database with two Work Items, an attempt and an attention item.
func begin(t *testing.T) *rig {
	t.Helper()
	db, dir := database(t)
	save(t, db, 1)
	prj, none := ref("project", tid("prj", 1)), []any{}
	item := func(n int, set map[string]any) map[string]any {
		set["project"], set["repository"], set["delivery_baseline"] = prj, ref("repository", tid("repo", 1)), exact("delivery_baseline", tid("dbl", 1), 1)
		set["requirements"], set["enables"], set["constraints"] = []any{exact("requirement", tid("req", 1), 1)}, []any{ref("work_item", tid("wi", 1))}, none
		return fixture(t, "work_item", 0, tid("wi", n), set)
	}
	r := &rig{&Reader{New(copied(t, db, filepath.Join(dir, "copy"))), 4}, db, dir, 0}
	r.write(t, fixture(t, "repository", 0, tid("repo", 1), map[string]any{"project": prj, "capabilities": none, "protection_evidence": nil}),
		fixture(t, "planning_record", 0, tid("plr", 1), nil), fixture(t, "phase_release", 0, tid("phr", 1), nil), fixture(t, "review_package", 0, tid("pkg", 1), nil),
		fixture(t, "requirement", 0, tid("req", 1), map[string]any{"project": prj, "edges": none}),
		fixture(t, "delivery_baseline", 0, tid("dbl", 1), map[string]any{"project": prj, "members": []any{exact("requirement", tid("req", 1), 1)}, "predecessor": nil, "evidence": none}),
		item(1, map[string]any{"goal": "first"}), item(2, map[string]any{"goal": "second", "state": "PROPOSED"}),
		fixture(t, "worker_attempt", 1, tid("att", 1), map[string]any{"state": "TERMINATED", "terminal_result": "FAILED", "route": ref("route", tid("rte", 9)), "work_item": ref("work_item", tid("wi", 1)), "inputs": none, "outputs": none, "evidence": none}),
		attention(t, tid("atn", 1), "it is odd"))
	return r
}

func TestAnswersComeFromPublishedStateAlone(t *testing.T) {
	r := begin(t)
	work := Ask{Kind: "work_item"}
	if a, err := r.Ask(ctx, work); err != nil || !reflect.DeepEqual(a, Answer{Sequence: 1, Generation: 4, Rows: []Row{}}) {
		t.Errorf("before the publication: %+v %v", a, err)
	}
	r.publish(t)
	first := Row{Kind: "work_item", ID: tid("wi", 1), Revision: 1, State: "READY", What: "first"}
	second := Row{Kind: "work_item", ID: tid("wi", 2), Revision: 1, State: "PROPOSED", What: "second"}
	if a, err := r.Ask(ctx, work); err != nil || !reflect.DeepEqual(a, Answer{Sequence: 2, Generation: 4, Rows: []Row{second, first}}) {
		t.Errorf("%+v %v", a, err)
	}
	if a, err := r.Ask(ctx, Ask{Kind: "work_item", State: "PROPOSED"}); err != nil || !reflect.DeepEqual(a.Rows, []Row{second}) {
		t.Errorf("%+v %v", a, err)
	}
	for _, c := range []struct {
		ask  Ask
		says string
	}{{Ask{Kind: "work_item", State: "OPEN"}, `kind "work_item", state "OPEN"`}, {Ask{Kind: "project"}, `kind "project"`}, {Ask{}, `kind ""`}} {
		if a, err := r.Ask(ctx, c.ask); !errors.Is(err, ErrUnknown) || !strings.Contains(err.Error(), c.says) || !reflect.DeepEqual(a, Answer{Sequence: 2, Generation: 4}) {
			t.Errorf("%+v: %+v %v", c.ask, a, err)
		}
	}
	if a, err := r.Ask(ctx, Ask{Kind: "attention_item", State: "OPEN"}); err != nil || !reflect.DeepEqual(a.Rows, []Row{{Kind: "attention_item", ID: tid("atn", 1), Revision: 1, State: "OPEN", What: "it is odd"}}) {
		t.Errorf("%+v %v", a, err)
	}
	if a, err := r.Ask(ctx, Ask{Kind: "worker_attempt", State: "TERMINATED"}); err != nil || len(a.Rows) != 1 || a.Rows[0].What == "" {
		t.Errorf("%+v %v", a, err)
	}
	if a, err := r.Ask(ctx, Ask{Kind: "validation_target"}); err != nil || a.Rows == nil || len(a.Rows) > 0 { // empty, and not missing
		t.Errorf("%+v %v", a, err)
	}
}

func TestAFullListSaysIfThereIsMore(t *testing.T) {
	r := begin(t)
	records := []map[string]any{}
	for i := range most - 1 {
		records = append(records, attention(t, tid("atn", 500-i), fmt.Sprint("c", i)))
	}
	r.write(t, records...)
	for i, more := range []bool{false, true} {
		r.publish(t)
		if a, err := r.Ask(ctx, Ask{Kind: "attention_item"}); err != nil || len(a.Rows) != 50 || a.More != more {
			t.Errorf("%d %v %v", len(a.Rows), a.More, err)
		}
		r.write(t, attention(t, tid("atn", 501+i), fmt.Sprint("more", i)))
	}
}

// A read that fails is an error, and never an empty or a shorter list.
func TestAFailedReadIsNoList(t *testing.T) {
	r := begin(t)
	path := filepath.Join(r.dir, "damaged")
	must(t, r.db.Copy(ctx, path))
	raw, err := sql.Open("sqlite", path)
	must(t, err)
	_, err = raw.Exec("UPDATE record_content SET bytes = x'7b' WHERE digest = (SELECT content FROM record_revision WHERE record_id = ?)", tid("wi", 1))
	must(t, errors.Join(err, raw.Close()))
	r.publish(t)
	v, err := store.OpenView(ctx, path)
	must(t, err)
	damaged := &Reader{New(v), 4}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	for name, ask := range map[string]func() (Answer, error){
		"the list fails":           func() (Answer, error) { return r.Ask(cancelled, Ask{Kind: "work_item"}) },
		"one record can't be read": func() (Answer, error) { return damaged.Ask(ctx, Ask{Kind: "work_item"}) },
	} {
		if a, err := ask(); err == nil || errors.Is(err, ErrUnknown) || !reflect.DeepEqual(a, Answer{Sequence: 2, Generation: 4}) {
			t.Errorf("%s: %+v %v", name, a, err)
		}
	}
	if a, err := damaged.Ask(ctx, Ask{Kind: "attention_item"}); err != nil || len(a.Rows) != 1 { // the rest is still read
		t.Errorf("%+v %v", a, err)
	}
}

// The states of a kind are those of its schemas, and every sample of its records has a state and says what it is about.
func TestEveryKindMeetsItsSchemas(t *testing.T) {
	for kind, states := range kinds {
		schemas, _ := filepath.Glob("../store/schemas/" + kind + ".*json") // every version
		samples, _ := filepath.Glob("../store/testdata/records/" + kind + ".*json")
		if len(schemas) == 0 || len(samples) != len(schemas) {
			t.Fatal(kind, schemas, samples)
		}
		for i, path := range append(schemas, samples...) {
			b, err := os.ReadFile(path)
			must(t, err)
			var f struct {
				Properties struct{ State struct{ Enum []string } }
				Valid      []json.RawMessage
			}
			must(t, json.Unmarshal(b, &f))
			if i < len(schemas) && !slices.Equal(f.Properties.State.Enum, states) || i >= len(schemas) && len(f.Valid) == 0 {
				t.Errorf("%s has the states %v, and %d samples", path, f.Properties.State.Enum, len(f.Valid))
			}
			for n, raw := range f.Valid {
				if one, err := row(raw); err != nil || one.Kind != kind || one.ID == "" || one.Revision == 0 || one.What == "" || !slices.Contains(states, one.State) {
					t.Errorf("%s %d: %+v %v", path, n, one, err)
				}
			}
		}
	}
	if _, err := row([]byte(`{"revision":"1"}`)); err == nil {
		t.Error("a record that can't be read is read")
	}
}
