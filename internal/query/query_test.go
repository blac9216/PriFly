package query

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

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

// prefix is that of a kind's IDs, or "" if the store has no sample of it.
func prefix(kind string) (of string) {
	b, _ := os.ReadFile("../store/testdata/records/" + kind + ".json")
	var f struct{ Valid []struct{ ID string } }
	if json.Unmarshal(b, &f) == nil {
		of, _, _ = strings.Cut(f.Valid[0].ID, "_")
	}
	return of
}

// first makes every reference to a record of a kind with a sample name number 1, at revision 1 if it names one, and keeps every artifact outside.
func first(v any) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			first(one)
		}
	case map[string]any:
		if kind, _ := v["kind"].(string); prefix(kind) != "" {
			if v["id"] = tid(prefix(kind), 1); v["revision"] != nil {
				v["revision"] = 1
			}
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

// damaged reads a copy in which this record can't be read.
func (r *rig) damaged(t *testing.T, id string) *Reader {
	path := filepath.Join(t.TempDir(), "damaged")
	must(t, r.db.Copy(ctx, path))
	raw, err := sql.Open("sqlite", path)
	must(t, err)
	_, err = raw.Exec("UPDATE record_content SET bytes = x'7b' WHERE digest = (SELECT content FROM record_revision WHERE record_id = ?)", id)
	must(t, errors.Join(err, raw.Close()))
	v, err := store.OpenView(ctx, path)
	must(t, err)
	return &Reader{New(v), 4, r.Now}
}

func ref(kind, id string) map[string]any { return map[string]any{"kind": kind, "id": id} }
func exact(kind, id string, n int) map[string]any {
	return map[string]any{"kind": kind, "id": id, "revision": n}
}

// whole is these records with a sample of each one that they name and that isn't among them, or saved with the project.
func whole(t *testing.T, records ...map[string]any) []map[string]any {
	there := map[string]bool{tid("prj", 1): true, tid("pol", 1): true}
	for _, rec := range records {
		there[rec["id"].(string)] = true
	}
	for i := 0; i < len(records); i++ {
		b, _ := json.Marshal(records[i])
		for _, m := range regexp.MustCompile(`"id":"(\w+)","kind":"(\w+)"`).FindAllStringSubmatch(string(b), -1) {
			if id, kind := m[1], m[2]; prefix(kind) != "" && !there[id] {
				there[id], records = true, append(records, fixture(t, kind, 0, id, nil))
			}
		}
	}
	return records
}

// begin is a published database with two Work Items, and an attempt, a blocker, a Finding, evidence and a target.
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
	r := &rig{&Reader{New(copied(t, db, filepath.Join(dir, "copy"))), 4, func() time.Time { return time.Date(2026, 12, 29, 4, 4, 5, 0, time.UTC) }}, db, dir, 0}
	proof := fixture(t, "verification_evidence", 0, tid("evd", 1), nil)
	proof["producer"].(map[string]any)["worker_attempt"] = ref("worker_attempt", tid("att", 1))
	proof["subject"].(map[string]any)["work_item"] = exact("work_item", tid("wi", 2), 1)
	r.write(t, whole(t, proof, fixture(t, "repository", 0, tid("repo", 1), map[string]any{"project": prj, "capabilities": none, "protection_evidence": nil}),
		fixture(t, "requirement", 0, tid("req", 1), map[string]any{"project": prj, "edges": none}),
		fixture(t, "delivery_baseline", 0, tid("dbl", 1), map[string]any{"project": prj, "members": []any{exact("requirement", tid("req", 1), 1)}, "predecessor": nil, "evidence": none}),
		item(1, map[string]any{"goal": "first"}), item(2, map[string]any{"goal": "second", "state": "PROPOSED"}),
		fixture(t, "work_item_dependency", 0, tid("dep", 1), map[string]any{"work_item": ref("work_item", tid("wi", 1)), "prerequisite": exact("work_item", tid("wi", 2), 1)}),
		fixture(t, "work_item_blocker", 0, tid("blk", 1), map[string]any{"work_item": ref("work_item", tid("wi", 1)), "reason": "it waits", "cause": nil}),
		fixture(t, "worker_attempt", 1, tid("att", 1), map[string]any{"state": "TERMINATED", "terminal_result": "FAILED", "route": ref("route", tid("rte", 9)), "work_item": ref("work_item", tid("wi", 1)), "inputs": none, "outputs": none, "evidence": []any{exact("verification_evidence", tid("evd", 1), 1)}}),
		attention(t, tid("atn", 1), "it is odd"))...)
	return r
}

func TestAnswersComeFromPublishedStateAlone(t *testing.T) {
	r := begin(t)
	work := Ask{Kind: "work_item"}
	if a, err := r.Ask(ctx, work); err != nil || !reflect.DeepEqual(a, Answer{Sequence: 1, Generation: 4, Rows: []Row{}}) {
		t.Errorf("before the publication: %+v %v", a, err)
	}
	one := Ask{Kind: "work_item", ID: tid("wi", 1)}
	if a, err := r.Ask(ctx, one); !errors.Is(err, ErrNone) || !reflect.DeepEqual(a, Answer{Sequence: 1, Generation: 4}) {
		t.Errorf("before the publication: %+v %v", a, err)
	}
	r.publish(t)
	first := Row{Kind: "work_item", ID: tid("wi", 1), Revision: 1, State: "READY", What: "first", Reason: []string{"it waits"}}
	second := Row{Kind: "work_item", ID: tid("wi", 2), Revision: 1, State: "PROPOSED", What: "second", Evidence: []Ref{{Kind: "verification_evidence", ID: tid("evd", 1), Revision: 1}}}
	if a, err := r.Ask(ctx, work); err != nil || !reflect.DeepEqual(a, Answer{Sequence: 2, Generation: 4, Rows: []Row{second, first}}) {
		t.Errorf("%+v %v", a, err)
	}
	if a, err := r.Ask(ctx, Ask{Kind: "work_item", State: "PROPOSED"}); err != nil || !reflect.DeepEqual(a.Rows, []Row{second}) {
		t.Errorf("%+v %v", a, err)
	}
	want := []Links{{"attempt", 1, []Row{{Kind: "worker_attempt", ID: tid("att", 1), Revision: 1, State: "TERMINATED", What: "IMPLEMENTER", Reason: []string{"FAILED"}, Evidence: second.Evidence}}},
		{"blocker", 1, []Row{{Kind: "work_item_blocker", ID: tid("blk", 1), Revision: 1, State: "ACTIVE", What: "it waits"}}}, {"prerequisite", 1, []Row{{Kind: "work_item", ID: tid("wi", 2), Revision: 1, State: "PROPOSED", What: "second"}}}}
	if a, err := r.Ask(ctx, one); err != nil || !reflect.DeepEqual(a.Links, want) || !reflect.DeepEqual(a.Rows, []Row{first}) || a.Sequence != 2 || !strings.Contains(string(a.Record), `"goal":"first"`) {
		t.Errorf("%+v %v", a, err)
	}
	place := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, c := range []struct {
		ask  Ask
		want error
		says string
	}{
		{Ask{Kind: "work_item", State: "OPEN"}, ErrUnknown, `kind "work_item", ID "", state "OPEN"`},
		{Ask{Kind: "project"}, ErrUnknown, `kind "project"`},
		{Ask{Kind: "project", ID: tid("prj", 1)}, ErrUnknown, `kind "project"`},
		{Ask{}, ErrUnknown, `kind ""`},
		{Ask{Kind: "work_item", ID: tid("wi", 1), State: "READY"}, ErrUnknown, `state "READY"`},
		{Ask{Kind: "work_item", ID: tid("wi", 1), After: "x"}, ErrUnknown, tid("wi", 1)},
		{Ask{Kind: "work_item", ID: tid("wi", 9)}, ErrNone, `work_item "` + tid("wi", 9)},
		{Ask{Kind: "work_item", ID: tid("prj", 1)}, ErrNone, tid("prj", 1)},
		{Ask{Kind: "work_item", ID: tid("repo", 1)}, ErrNone, tid("repo", 1)},
		{Ask{Kind: "work_item", ID: tid("evt", 1000)}, ErrNone, tid("evt", 1000)},
		{Ask{Kind: "attention_item", ID: tid("wi", 1)}, ErrNone, "attention_item"},
		{Ask{Kind: "work_item", After: "?"}, ErrRestart, "no place in a list"},
		{Ask{Kind: "work_item", After: place(`{"Kind":`)}, ErrRestart, "no place in a list"},
		{Ask{Kind: "work_item", After: place(`{"Sequence":2,"Generation":4,"Kind":"work_item","After":"wi_9"}`)}, ErrRestart, "sequence 2"},
	} {
		if a, err := r.Ask(ctx, c.ask); !errors.Is(err, c.want) || !strings.Contains(fmt.Sprint(err), c.says) || !reflect.DeepEqual(a, Answer{Sequence: 2, Generation: 4}) {
			t.Errorf("%+v: %+v %v", c.ask, a, err)
		}
	}
	at, hour := time.Date(2026, 12, 29, 3, 4, 5, 0, time.UTC), int64(3600)
	if a, err := r.Ask(ctx, Ask{Kind: "attention_item", State: "OPEN"}); err != nil || !reflect.DeepEqual(a.Rows, []Row{{Kind: "attention_item", ID: tid("atn", 1), Revision: 1, State: "OPEN", What: "it is odd",
		Reason: []string{"The owner is travelling"}, Source: "WORKER_RESULT", Urgency: "BLOCKING", Scope: []Ref{{Kind: "project", ID: tid("prj", 1)}}, Raised: &at, Age: &hour, Evidence: []Ref{{Kind: "project", ID: tid("prj", 1), Revision: 1}}}}) {
		t.Errorf("%+v %v", a, err)
	}
	early := *r.Reader
	early.Now = func() time.Time { return at.Add(-time.Hour) }
	if a, err := early.Ask(ctx, Ask{Kind: "attention_item", State: "OPEN"}); err != nil || *a.Rows[0].Age != 0 {
		t.Errorf("a clock that is behind: %+v %v", a, err)
	}
	if a, err := r.Ask(ctx, Ask{Kind: "worker_attempt", State: "TERMINATED"}); err != nil || len(a.Rows) != 1 || a.Rows[0].What == "" {
		t.Errorf("%+v %v", a, err)
	}
	if a, err := r.Ask(ctx, Ask{Kind: "validation_target"}); err != nil || a.Rows == nil || len(a.Rows) > 0 { // empty, and not missing
		t.Errorf("%+v %v", a, err)
	}
	if a, err := r.Ask(ctx, Ask{Kind: "worker_attempt", ID: tid("att", 1)}); err != nil || len(a.Links) != 1 || !slices.Equal(a.Rows[0].Evidence, second.Evidence) { // named twice, shown once
		t.Errorf("%+v %v", a, err)
	}
	for revision := range 52 {
		later := attention(t, tid("atn", 1), "it is odd")
		later["revision"], later["next_action"] = 2+revision, fmt.Sprint(revision)
		r.write(t, later)
	}
	r.publish(t)
	if a, err := r.Ask(ctx, Ask{Kind: "attention_item", ID: tid("atn", 1)}); err != nil || a.Rows[0].Revision != 53 || len(a.Links) != 1 || a.Links[0].Relation != "earlier" || a.Links[0].Total != 52 || len(a.Links[0].Rows) != 50 || a.Links[0].Rows[49].Revision != 3 {
		t.Errorf("%.2000s %v", fmt.Sprintf("%+v", a), err)
	}
}

// An open Finding blocks a Work Item, and a failed target names it.
func TestAFindingThatBlocksIsTheReason(t *testing.T) {
	r := begin(t)
	prj, id := ref("project", tid("prj", 1)), ref("finding", tid("fnd", 1))
	target := fixture(t, "validation_target", 2, tid("vt", 1), map[string]any{"project": prj, "basis": nil, "evidence": nil, "requirements": []any{exact("requirement", tid("req", 1), 1)}, "blockers": []any{id}})
	finding := fixture(t, "finding", 0, tid("fnd", 1), map[string]any{"project": prj, "producer": map[string]any{"worker_attempt": ref("worker_attempt", tid("att", 1)), "role": "REVIEWER"}, "proposal": "PLANNING_CHANGE", "work_item": ref("work_item", tid("wi", 2)),
		"subject": exact("work_item", tid("wi", 2), 1), "validation_targets": nil, "claim": "it is empty", "blocks": []any{exact("work_item", tid("wi", 2), 1)}})
	r.write(t, target, finding)
	r.publish(t)
	for kind, id := range map[string]string{"validation_target": tid("vt", 1), "work_item": tid("wi", 2)} {
		list, err := r.Ask(ctx, Ask{Kind: kind})
		must(t, err)
		if one := list.Rows[0]; one.ID != id || !slices.Equal(one.Reason, []string{"it is empty"}) {
			t.Errorf("%+v", list)
		}
		a, err := r.Ask(ctx, Ask{Kind: kind, ID: id})
		must(t, err)
		if i := slices.IndexFunc(a.Links, func(l Links) bool { return l.Relation == "blocker" }); !slices.Equal(a.Rows[0].Reason, []string{"it is empty"}) || i < 0 || a.Links[i].Rows[0].ID != tid("fnd", 1) || a.Links[i].Rows[0].State != "AWAITING_TRIAGE" {
			t.Errorf("%+v", a)
		}
		if i := slices.IndexFunc(a.Links, func(l Links) bool { return l.Relation == "finding" }); kind == "work_item" && (i < 0 || a.Links[i].Total != 1) { // about it in two ways, shown once
			t.Errorf("%+v", a)
		}
	}
	damaged := r.damaged(t, tid("fnd", 1)) // so what blocks can't be asked at all
	for _, ask := range []Ask{{Kind: "work_item"}, {Kind: "work_item", ID: tid("wi", 1)}} {
		if a, err := damaged.Ask(ctx, ask); err == nil || !reflect.DeepEqual(a, Answer{Sequence: 3, Generation: 4}) {
			t.Errorf("%+v %v", a, err)
		}
	}
	next := func(rec map[string]any, revision int, names string, all []any) map[string]any {
		rec["revision"], rec[names] = revision, all
		return rec
	}
	other := maps.Clone(finding)
	other["id"], other["claim"] = tid("fnd", 2), "it is late"
	delete(other, "blocks")
	r.write(t, other, next(finding, 2, "blocks", []any{exact("work_item", tid("wi", 1), 1)}), next(target, 2, "blockers", []any{ref("finding", tid("fnd", 2))}))
	r.publish(t)
	for of, want := range map[[2]string][]string{{"validation_target", tid("vt", 1)}: {"it is late"}, {"work_item", tid("wi", 1)}: {"it is empty", "it waits"}, {"work_item", tid("wi", 2)}: nil} {
		list, err := r.Ask(ctx, Ask{Kind: of[0]})
		a, err2 := r.Ask(ctx, Ask{Kind: of[0], ID: of[1]})
		must(t, errors.Join(err, err2))
		one := list.Rows[slices.IndexFunc(list.Rows, func(r Row) bool { return r.ID == of[1] })]
		if !slices.Equal(one.Reason, want) || !slices.Equal(a.Rows[0].Reason, want) { // as the current revisions say, and all of it
			t.Errorf("%s: %q in the list, %q alone", of, one.Reason, a.Rows[0].Reason)
		}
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
		if a, err := r.Ask(ctx, Ask{Kind: "attention_item"}); err != nil || len(a.Rows) != 50 || (a.Next != "") != more {
			t.Errorf("%d %q %v", len(a.Rows), a.Next, err)
		}
		r.write(t, attention(t, tid("atn", 501+i), fmt.Sprint("more", i)))
	}
}

func TestAListGoesOnOnlyWhereItBegan(t *testing.T) {
	r := begin(t)
	ids, records := []string{tid("atn", 1)}, []map[string]any{}
	for i := range 2*most - 1 {
		ids = append(ids, tid("atn", 500-i))
		records = append(records, attention(t, ids[i+1], fmt.Sprint("c", i)))
	}
	for i := range records { // one write each, so that they are in this order
		r.write(t, records[i])
		if i%9 == 0 { // others between them, on both pages
			closed := attention(t, tid("atn", 600+i), fmt.Sprint("closed", i))
			closed["state"], closed["closed"] = "CLOSED", map[string]any{"at": closed["first_raised_at"], "reason": "done"}
			r.write(t, closed)
		}
	}
	r.publish(t)
	ask, got, pages := Ask{Kind: "attention_item", State: "OPEN"}, []string{}, []int{}
	for len(pages) == 0 || ask.After != "" && len(pages) < 4 {
		a, err := r.Ask(ctx, ask)
		must(t, err)
		for _, one := range a.Rows {
			got = append(got, one.ID)
		}
		pages, ask.After = append(pages, len(a.Rows)), a.Next
	}
	slices.Reverse(ids) // the newest first
	if !slices.Equal(got, ids) || !slices.Equal(pages, []int{50, 50}) {
		t.Errorf("%v %v", pages, got)
	}
	begun, err := r.Ask(ctx, Ask{Kind: "attention_item"})
	must(t, err)
	next := Ask{Kind: "attention_item", After: begun.Next}
	if _, err := r.Ask(ctx, next); err != nil {
		t.Error(err)
	}
	if _, err := r.Ask(ctx, Ask{Kind: "attention_item", State: "OPEN", After: begun.Next}); !errors.Is(err, ErrRestart) {
		t.Errorf("another state: %v", err)
	}
	if _, err := r.Ask(ctx, Ask{Kind: "work_item", After: begun.Next}); !errors.Is(err, ErrRestart) {
		t.Errorf("another kind: %v", err)
	}
	r.Generation++
	if _, err := r.Ask(ctx, next); !errors.Is(err, ErrRestart) {
		t.Errorf("another generation: %v", err)
	}
	r.Generation--
	save(t, r.db, 2)
	if _, err := r.Ask(ctx, next); err != nil {
		t.Errorf("nothing new is published: %v", err)
	}
	r.n++
	r.publish(t)
	if a, err := r.Ask(ctx, next); !errors.Is(err, ErrRestart) || a.Sequence != begun.Sequence+1 || a.Rows != nil {
		t.Errorf("a later sequence: %+v %v", a, err)
	}
}

// A read that fails is an error, and never an empty or a shorter list, or a record that isn't there.
func TestAFailedReadIsNoList(t *testing.T) {
	r := begin(t)
	r.publish(t)
	damaged, linked := r.damaged(t, tid("wi", 1)), r.damaged(t, tid("blk", 1))
	cancelled, stop := context.WithCancel(ctx)
	stop()
	place, err := json.Marshal(cursor{2, 4, "work_item", "", tid("wi", 2)})
	must(t, err)
	next := base64.RawURLEncoding.EncodeToString(place)
	for name, ask := range map[string]func() (Answer, error){
		"the list fails":                  func() (Answer, error) { return r.Ask(cancelled, Ask{Kind: "work_item"}) },
		"going on fails":                  func() (Answer, error) { return r.Ask(cancelled, Ask{Kind: "work_item", After: next}) },
		"the one record fails":            func() (Answer, error) { return r.Ask(cancelled, Ask{Kind: "work_item", ID: tid("wi", 1)}) },
		"one of a list can't be read":     func() (Answer, error) { return damaged.Ask(ctx, Ask{Kind: "work_item"}) },
		"the one can't be read":           func() (Answer, error) { return damaged.Ask(ctx, Ask{Kind: "work_item", ID: tid("wi", 1)}) },
		"a link in a list can't be read":  func() (Answer, error) { return linked.Ask(ctx, Ask{Kind: "work_item"}) },
		"a link of the one can't be read": func() (Answer, error) { return linked.Ask(ctx, Ask{Kind: "work_item", ID: tid("wi", 1)}) },
	} {
		a, err := ask()
		if err == nil || errors.Is(err, ErrUnknown) || errors.Is(err, ErrNone) || errors.Is(err, ErrRestart) || !reflect.DeepEqual(a, Answer{Sequence: 2, Generation: 4}) {
			t.Errorf("%s: %+v %v", name, a, err)
		}
	}
	if a, err := damaged.Ask(ctx, Ask{Kind: "attention_item"}); err != nil || len(a.Rows) != 1 { // the rest is still read
		t.Errorf("%+v %v", a, err)
	}
}

// The states of a kind are those of its schemas, and every sample of its records has a state and all that a row shows of it.
func TestEveryKindMeetsItsSchemas(t *testing.T) {
	r := &Reader{Now: time.Now}
	reasons := map[string]string{} // by kind and place among its samples, with the pieces of evidence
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
				one, err := r.row(raw)
				if err != nil || one.Kind != kind || one.ID == "" || one.Revision == 0 || one.What == "" || !slices.Contains(states, one.State) {
					t.Errorf("%s %d: %+v %v", path, n, one, err)
				}
				if len(one.Reason)+len(one.Evidence) > 0 {
					reasons[fmt.Sprint(kind, n)] = fmt.Sprint(one.Reason, len(one.Evidence))
				}
			}
		}
	}
	if want := map[string]string{"worker_attempt0": "[The owner paused the Work Item] 1", "worker_attempt1": "[COMPLETED] 1", "worker_attempt2": "[FAILED] 1", "worker_attempt3": "[CANCELLED] 1",
		"worker_attempt4": "[INTERRUPTED] 1", "worker_attempt5": "[The owner paused the Work Item] 1", "attention_item0": "[The owner is travelling] 1", "attention_item1": "[It ran in time again] 0",
		"validation_target1": "[Project policy: documentation-only targets need no run] 0", "validation_target2": "[Release policy requires a restore run] 1", "validation_target3": "[] 1"}; !maps.Equal(reasons, want) {
		t.Errorf("%q", reasons)
	}
	for _, raw := range []string{`{"revision":"1"}`, `{"kind":"attention_item","scope":1}`, `{"kind":"attention_item","revision":"1","scope":[]}`} {
		if _, err := r.row([]byte(raw)); err == nil {
			t.Error("this can't be read:", raw)
		}
	}
}

// What has to do with a record can be of other kinds, and each says what it is about.
func TestLinkedKindsHaveARow(t *testing.T) {
	r, want := &Reader{Now: time.Now}, map[string]string{"work_item_blocker": "reason", "finding": "claim", "verification_evidence": "origin"}
	for kind, member := range want {
		b, err := os.ReadFile("../store/testdata/records/" + kind + ".json")
		must(t, err)
		var f struct{ Valid []json.RawMessage }
		must(t, json.Unmarshal(b, &f))
		for n, raw := range f.Valid {
			var rec map[string]json.RawMessage
			must(t, json.Unmarshal(raw, &rec))
			what := ""
			must(t, json.Unmarshal(rec[member], &what))
			if one, err := r.row(raw); err != nil || what == "" || one.What != what || one.Kind != kind || one.ID == "" || (one.State == "") != (kind == "verification_evidence") {
				t.Errorf("%s %d: %+v %v", kind, n, one, err)
			}
		}
	}
}
