package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func tid(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

// sample is the kind's first positive fixture without its provenance.
func sample(t *testing.T, kind, id string, revision int64) map[string]any {
	t.Helper()
	b, err := os.ReadFile("testdata/records/" + kind + ".json")
	if err != nil {
		t.Fatal(err)
	}
	rec := get(decode(t, b), "/valid/0").(map[string]any)
	delete(rec, "provenance")
	rec["id"], rec["revision"] = id, revision
	return rec
}

func project(t *testing.T, revision int64) map[string]any {
	return sample(t, "project", tid("prj", 1), revision)
}

func repository(t *testing.T, revision int64) map[string]any {
	rec := sample(t, "repository", tid("repo", 1), revision)
	rec["project"] = named("project", tid("prj", 1))
	return rec
}

// change is a write by command n of the records, with one event for each. With no record, its
// event is about its own result.
func change(n int, records ...map[string]any) Write {
	w := Write{Command: Command{ID: tid("cmd", n), Actor: tid("act", 1), Attempt: tid("att", 1), Route: tid("rte", 1)}, Records: records}
	about := []Ref{}
	for _, r := range records {
		about = append(about, Ref{r["kind"].(string), r["id"].(string), r["revision"].(int64)})
	}
	if len(about) == 0 {
		about = []Ref{{"command_result", w.Command.ID, 1}}
	}
	for i, ref := range about {
		w.Events = append(w.Events, Event{tid("evt", 100*n+i), "record.changed", 2, ref})
	}
	return w
}

func opened(t *testing.T) *DB {
	t.Helper()
	d, err := Open(ctx, made(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// storedProject puts two commands in the database, each with one revision of a project, and
// returns the first one's result.
func storedProject(t *testing.T, d *DB) string {
	t.Helper()
	for n := 1; n <= 2; n++ {
		verb := []string{"INSERT INTO project VALUES ('%s', %d);", "UPDATE project SET id = '%s', revision = %d;"}[n-1]
		if err := commit(d.db, revision(tid("cmd", n), 1, n)+revision(tid("prj", 1), n, n)+revision(tid("evt", 100*n), 1, n)+fmt.Sprintf(verb+`
			INSERT INTO command_result VALUES ('%[3]s', 1, 'project.change', 1, 'RELEASED');
			INSERT INTO application_transaction VALUES (%[2]d, '%[3]s');`, tid("prj", 1), n, tid("cmd", n))); err != nil {
			t.Fatal(err)
		}
	}
	return fmt.Sprintf(`{"kind":"command_result","id":%q,"revision":1}`, tid("cmd", 1))
}

func TestDecideRefuses(t *testing.T) {
	d := opened(t)
	stored := storedProject(t, d)
	schemas := schemas(t)
	with := func(w Write, f func(*Write)) Write { f(&w); return w }
	extra := project(t, 3)
	extra["surprise"] = true
	fraction := project(t, 3)
	fraction["name"] = json.Number("1.5")
	damaged := project(t, 3)
	damaged["name"] = "a\xffb"
	brought := project(t, 3)
	brought["provenance"] = map[string]any{"causation": named("command_result", tid("cmd", 8))}
	event := change(3)
	event.Records = []map[string]any{sample(t, "ledger_event", tid("evt", 9), 1)}
	other := func(ref Ref) func(*Write) { return func(w *Write) { w.Events[0].Subject = ref } }
	for name, c := range map[string]struct {
		w    Write
		want error // nil: the schema refuses it
	}{
		"a stored command, same bytes":   {change(1, project(t, 1)), ErrStoredCommand},
		"a stored command, other bytes":  {change(1, project(t, 3)), ErrStoredCommand},
		"no event":                       {with(change(3, project(t, 3)), func(w *Write) { w.Events = nil }), ErrNoEvent},
		"no event and no record":         {with(change(3), func(w *Write) { w.Events = nil }), ErrNoEvent},
		"an event about the result only": {with(change(3, project(t, 3)), other(Ref{"command_result", tid("cmd", 3), 1})), ErrUnnamed},
		"an event at another revision":   {with(change(3, project(t, 3)), other(Ref{"project", tid("prj", 1), 2})), ErrUnnamed},
		"an event at a later revision":   {with(change(3, project(t, 3)), other(Ref{"project", tid("prj", 1), 4})), ErrUnnamed},
		"an event with another kind":     {with(change(3, project(t, 3)), other(Ref{"repository", tid("prj", 1), 3})), nil},
		"one of two records unnamed":     {with(change(3, project(t, 3), repository(t, 1)), func(w *Write) { w.Events = w.Events[:1] }), ErrUnnamed},
		"a revision again":               {change(3, project(t, 2)), ErrRevision},
		"a revision skipped":             {change(3, project(t, 4)), ErrRevision},
		"a first revision numbered 2":    {change(3, repository(t, 2)), ErrRevision},
		"one revision twice":             {change(3, project(t, 3), project(t, 3)), ErrRevision},
		"a stored event again":           {with(change(3), func(w *Write) { w.Events[0].ID = tid("evt", 100) }), ErrImmutable},
		"one event twice":                {with(change(3), func(w *Write) { w.Events = append(w.Events, w.Events[0]) }), ErrImmutable},
		"its own provenance":             {change(3, brought), ErrProvenance},
		"an event as a record":           {event, ErrKind},
		"a result as a record":           {change(3, sample(t, "command_result", tid("cmd", 9), 1)), ErrKind},
		"no record":                      {with(change(3), func(w *Write) { w.Records = []map[string]any{nil} }), ErrUnknownSchema},
		"another kind":                   {change(3, sample(t, "requirement", tid("req", 1), 1)), ErrKind},
		"an unknown field":               {change(3, extra), nil},
		"damaged text":                   {change(3, damaged), ErrNotCanonical},
		"a fraction":                     {change(3, fraction), nil},
		"a bad actor":                    {with(change(3), func(w *Write) { w.Command.Actor = "" }), nil},
		"a bad event":                    {with(change(3), func(w *Write) { w.Events[0].Type = "" }), nil},
	} {
		_, _, err := c.w.decide(ctx, d.db, schemas)
		if err == nil || c.want != nil && !errors.Is(err, c.want) || c.want == nil && !strings.Contains(err.Error(), "jsonschema") && !errors.Is(err, ErrNotCanonical) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if s, found, err := d.Result(ctx, tid("cmd", 1)); err != nil || !found || s.Sequence != 1 || string(s.Result) != stored {
		t.Errorf("the stored result is %v %t %v", s, found, err)
	}
	if _, found, err := d.Result(ctx, tid("cmd", 3)); err != nil || found {
		t.Errorf("an unknown command: %t %v", found, err)
	}
}

func TestDecideAccepts(t *testing.T) {
	d := opened(t)
	storedProject(t, d)
	seq, rows, err := change(3, project(t, 3), repository(t, 1)).decide(ctx, d.db, schemas(t))
	if err != nil || seq != 3 || len(rows) != 4 {
		t.Fatalf("%d, %d rows, %v", seq, len(rows), err)
	}
	for i, id := range []string{tid("prj", 1), tid("repo", 1), tid("evt", 300), tid("evt", 301)} {
		v := decode(t, rows[i].bytes)
		if rows[i].ID != id || rows[i].digest != digest(rows[i].bytes) || get(v, "/provenance/causation/id") != tid("cmd", 3) || get(v, "/provenance/actor/id") != tid("act", 1) ||
			get(v, "/provenance/application_sequence") != json.Number("3") || get(v, "/provenance/worker_attempt/id") != tid("att", 1) || get(v, "/provenance/route/id") != tid("rte", 1) {
			t.Errorf("row %d: %s", i, rows[i].bytes)
		}
		if i > 1 && (get(v, "/event_index") != json.Number(fmt.Sprint(i-2)) || get(v, "/event_type_version") != json.Number("2")) {
			t.Errorf("event %s", rows[i].bytes)
		}
	}
	if _, _, err := change(3).decide(ctx, d.db, schemas(t)); err != nil {
		t.Errorf("a write of its result alone: %v", err)
	}
	// The first write of a database, by a command that no Worker Attempt sent.
	d, w := opened(t), change(1, project(t, 1))
	w.Command.Attempt, w.Command.Route = "", ""
	seq, rows, err = w.decide(ctx, d.db, schemas(t))
	if err != nil || seq != 1 || len(rows) != 2 || get(decode(t, rows[0].bytes), "/provenance/application_sequence") != json.Number("1") {
		t.Errorf("the first write: %d, %d rows, %v", seq, len(rows), err)
	}
	if _, changed := w.Records[0]["provenance"]; changed {
		t.Error("the caller's own record was changed")
	}
	d.Close()
	if _, _, err := d.Result(ctx, tid("cmd", 1)); err == nil {
		t.Error("a lookup that cannot read says that there is no result")
	}
}

// failsAt fails its nth query.
type failsAt struct {
	queryer
	n *int
}

func (f failsAt) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if *f.n--; *f.n == 0 {
		query = "SELECT"
	}
	return f.queryer.QueryRowContext(ctx, query, args...)
}

// The four are the command, the sequence, and a record's and an event's current revision.
func TestDecideStopsAtAFailedQuery(t *testing.T) {
	d, schemas := opened(t), schemas(t)
	for n := 1; n <= 5; n++ {
		left := n
		_, _, err := change(1, project(t, 1)).decide(ctx, failsAt{d.db, &left}, schemas)
		if n <= 4 && (err == nil || !strings.Contains(err.Error(), "incomplete input")) || n == 5 && (left != 1 || err != nil) {
			t.Errorf("query %d fails: %v, with %d left", n, err, left)
		}
	}
}
