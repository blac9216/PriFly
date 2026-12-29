package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

func tid(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

// fixtureNumber is the kind's positive fixture number n.
func fixtureNumber(t *testing.T, kind string, n int) map[string]any {
	t.Helper()
	b, err := os.ReadFile("testdata/records/" + kind + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return get(decode(t, b), fmt.Sprintf("/valid/%d", n)).(map[string]any)
}

// sample is the kind's first positive fixture, as revision of record id, without its provenance.
func sample(t *testing.T, kind, id string, revision int64) map[string]any {
	t.Helper()
	return fixtureRecord(t, kind, 0, id, revision, nil)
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
	w := Write{Command: Command{ID: tid("cmd", n), Type: "project.change", TypeVersion: 3, Actor: tid("act", 1),
		Correlation: "test", RequestDigest: strings.Repeat("a", 64)}, Records: records}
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

func opened(t *testing.T) (*DB, string) {
	t.Helper()
	path := made(t, "")
	d, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, path
}

func must(t *testing.T, d *DB, w Write) Stored {
	t.Helper()
	s, err := d.Write(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// dump is every row the writer can write, and what SQLite's own checks say.
func dump(t *testing.T, db *sql.DB) string {
	t.Helper()
	var out strings.Builder
	for _, q := range []string{"PRAGMA integrity_check", "PRAGMA foreign_key_check",
		"SELECT sequence || ' ' || command_id FROM application_transaction ORDER BY 1",
		"SELECT record_id || ' ' || revision || ' ' || kind || ' ' || content || ' ' || application_sequence FROM record_revision ORDER BY 1",
		"SELECT digest || ' ' || kind || ' ' || schema_version || ' ' || bytes FROM record_content ORDER BY 1",
		"SELECT 'project ' || id || ' ' || revision FROM project ORDER BY 1",
		"SELECT 'repository ' || id || ' ' || revision || ' ' || project_id FROM repository ORDER BY 1",
		"SELECT id || ' ' || revision || ' ' || command_type || ' ' || command_type_version || ' ' || disposition FROM command_result ORDER BY 1",
		`SELECT id || ' ' || revision || ' ' || application_sequence || ' ' || event_index || ' ' || event_type || ' ' || event_type_version
			|| ' ' || subject_id || ' ' || subject_revision || ' ' || actor || ' ' || causation_id FROM ledger_event ORDER BY 1`} {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			out.WriteString(s + "\n")
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

func holds(t *testing.T, state string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(state, l+"\n") {
			t.Errorf("no row %q in\n%s", l, state)
		}
	}
}

func TestWriteReadsBack(t *testing.T) {
	d, _ := opened(t)
	first := change(1, project(t, 1), repository(t, 1))
	first.Command.Attempt, first.Command.Route = tid("att", 1), tid("rte", 1)
	first.Command.Cause, first.Command.Target = &Ref{Kind: "ledger_event", ID: tid("evt", 9)}, &Ref{"project", tid("prj", 1), 4}
	one := must(t, d, first)
	other, moved := sample(t, "project", tid("prj", 2), 1), repository(t, 2)
	moved["project"] = named("project", tid("prj", 2))
	two := must(t, d, change(2, project(t, 2), moved, other))
	rejected := change(3)
	rejected.Rejected = &Rejection{"STALE_REVISION", "revision 1 is not current", "read it again"}
	three := must(t, d, rejected)
	if one.Sequence != 1 || two.Sequence != 2 || three.Sequence != 3 {
		t.Fatalf("sequences %d, %d, %d", one.Sequence, two.Sequence, three.Sequence)
	}
	state := dump(t, d.db)
	holds(t, state, "ok", "1 "+tid("cmd", 1), "2 "+tid("cmd", 2), "3 "+tid("cmd", 3),
		"project "+tid("prj", 1)+" 2", "project "+tid("prj", 2)+" 1", "repository "+tid("repo", 1)+" 2 "+tid("prj", 2),
		tid("cmd", 1)+" 1 project.change 3 RELEASED", tid("cmd", 3)+" 1 project.change 3 REJECTED",
		tid("evt", 100)+" 1 1 0 record.changed 2 "+tid("prj", 1)+" 1 "+tid("act", 1)+" "+tid("cmd", 1),
		tid("evt", 101)+" 1 1 1 record.changed 2 "+tid("repo", 1)+" 1 "+tid("act", 1)+" "+tid("cmd", 1),
		tid("evt", 300)+" 1 3 0 record.changed 2 "+tid("cmd", 3)+" 1 "+tid("act", 1)+" "+tid("cmd", 3))
	if n := strings.Count(state, "\n"); n != 1+3+14+14+2+1+3+6 {
		t.Errorf("%d rows:\n%s", n, state)
	}
	// Every stored record is valid, is under its own digest, and has this command's provenance.
	rows, err := d.db.Query("SELECT r.record_id, r.revision, r.application_sequence, c.digest, c.bytes FROM record_revision r JOIN record_content c ON c.digest = r.content")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, under string
		var revision, seq int64
		var b []byte
		if err := rows.Scan(&id, &revision, &seq, &under, &b); err != nil {
			t.Fatal(err)
		}
		v := decode(t, b)
		if d.schemas.ValidateRecord(b) != nil || digest(b) != under || get(v, "/id") != id ||
			fmt.Sprintln(get(v, "/revision"), get(v, "/provenance/application_sequence")) != fmt.Sprintln(revision, seq) ||
			get(v, "/provenance/causation/id") != tid("cmd", int(seq)) || get(v, "/provenance/actor/id") != tid("act", 1) {
			t.Errorf("%s revision %d under %s: %s", id, revision, under, b)
		}
	}
	same := func(got, want any) {
		t.Helper()
		if g, w := canonical(t, got), canonical(t, want); !bytes.Equal(g, w) {
			t.Errorf("%s, not %s", g, w)
		}
	}
	r := decode(t, one.Result)
	same(get(r, "/causation"), named("ledger_event", tid("evt", 9)))
	same(get(r, "/target"), Ref{"project", tid("prj", 1), 4}.json())
	same([]any{get(r, "/provenance/worker_attempt/id"), get(r, "/provenance/route/id")}, []any{tid("att", 1), tid("rte", 1)})
	same(get(decode(t, two.Result), "/released/changed"), []any{Ref{"project", tid("prj", 1), 2}.json(), Ref{"repository", tid("repo", 1), 2}.json(), Ref{"project", tid("prj", 2), 1}.json(),
		Ref{"ledger_event", tid("evt", 200), 1}.json(), Ref{"ledger_event", tid("evt", 201), 1}.json(), Ref{"ledger_event", tid("evt", 202), 1}.json()})
	same(decode(t, three.Result), map[string]any{"kind": "command_result", "schema_version": 1, "id": tid("cmd", 3), "revision": 1,
		"command_type": "project.change", "command_type_version": 3, "correlation": "test", "request_digest": strings.Repeat("a", 64),
		"disposition": "REJECTED", "rejected": map[string]any{"reason": "STALE_REVISION", "detail": "revision 1 is not current", "next_action": "read it again"},
		"provenance": map[string]any{"actor": named("actor", tid("act", 1)), "causation": named("command_result", tid("cmd", 3)), "application_sequence": 3}})
	for n, want := range []Stored{one, two, three} {
		if got, found, err := d.Result(ctx, tid("cmd", n+1)); err != nil || !found || got.Sequence != want.Sequence || !bytes.Equal(got.Result, want.Result) {
			t.Errorf("command %d reads back %v %t %v", n+1, got, found, err)
		}
	}
	if _, found, err := d.Result(ctx, tid("cmd", 4)); found || err != nil {
		t.Errorf("an unknown command: %t %v", found, err)
	}
	if _, changed := first.Records[0]["provenance"]; changed {
		t.Error("the caller's own record was changed")
	}
	d.Close()
	if _, _, err := d.Result(ctx, tid("cmd", 1)); err == nil {
		t.Error("a lookup that cannot read says that there is no result")
	}
}

func TestWriteRefuses(t *testing.T) {
	d, _ := opened(t)
	must(t, d, change(1, project(t, 1)))
	must(t, d, change(2, project(t, 2)))
	before := dump(t, d.db)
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
	orphan := repository(t, 1)
	orphan["project"] = named("project", tid("prj", 7))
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
		"a rejection with a change":      {with(change(3, project(t, 3)), func(w *Write) { w.Rejected = &Rejection{"STALE_REVISION", "d", "n"} }), ErrRejected},
		"a reference to nothing":         {change(3, orphan), ErrReference},
		"an event about nothing":         {with(change(3), other(Ref{"project", tid("prj", 7), 1})), ErrReference},
		"an unknown field":               {change(3, extra), nil},
		"damaged text":                   {change(3, damaged), ErrNotCanonical},
		"a fraction":                     {change(3, fraction), nil},
		"a bad actor":                    {with(change(3), func(w *Write) { w.Command.Actor = "" }), nil},
		"a bad event":                    {with(change(3), func(w *Write) { w.Events[0].Type = "" }), nil},
		"a bad command":                  {with(change(3), func(w *Write) { w.Command.RequestDigest = "" }), nil},
	} {
		_, err := d.Write(ctx, c.w)
		if err == nil || c.want != nil && !errors.Is(err, c.want) || c.want == nil && !strings.Contains(err.Error(), "jsonschema") && !errors.Is(err, ErrNotCanonical) {
			t.Errorf("%s: %v", name, err)
		}
		if after := dump(t, d.db); after != before {
			t.Fatalf("%s left a trace:\n%s", name, after)
		}
	}
	if s := must(t, d, change(3, project(t, 3))); s.Sequence != 3 {
		t.Errorf("the next write has sequence %d", s.Sequence)
	}
}

// A save stops at the first row that cannot be written, or at a panic.
func TestWriteStopsPartWay(t *testing.T) {
	d, _ := opened(t)
	before := dump(t, d.db)
	for _, table := range []string{"application_transaction", "record_content", "record_revision", "project", "repository", "command_result", "ledger_event"} {
		if _, err := d.db.Exec("DROP TRIGGER IF EXISTS temp.stop; CREATE TEMP TRIGGER stop BEFORE INSERT ON main." + table + " BEGIN SELECT RAISE(ABORT, 'stopped here'); END"); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Write(ctx, change(1, project(t, 1), repository(t, 1))); err == nil || !strings.Contains(err.Error(), "stopped here") || dump(t, d.db) != before {
			t.Errorf("%s: %v", table, err)
		}
	}
	d, _ = opened(t)
	func() {
		defer func() { _ = recover() }()
		d.at = func(string) { panic("here") }
		_, _ = d.Write(ctx, change(1))
	}()
	d.at = func(string) {}
	must(t, d, change(1))
}

func TestAnUnclearCommit(t *testing.T) {
	d, path := opened(t)
	late, cancel := context.WithCancel(ctx)
	d.at = func(point string) {
		if point == "current row of a ledger_event" {
			cancel()
		}
	}
	if _, err := d.Write(late, change(1)); err != nil {
		t.Errorf("a caller that leaves as the commit starts: %v", err)
	}
	// A file that the process may not write opens, and refuses the write before it begins.
	p := approvedProfile(t)
	p.settings += "&mode=ro"
	if d, err := p.open(ctx, path); err != nil {
		t.Error(err)
	} else if _, err := d.Write(ctx, change(2)); err == nil || errors.Is(err, ErrUnclear) || d.Close() != nil {
		t.Errorf("a file that cannot be written: %v", err)
	}
	_, broken := d.db.Exec("INSERT INTO schema_migration (id) VALUES ('')") // SQLite's error, but not for a reference
	for _, took := range []bool{true, false} {
		d, _ := opened(t)
		d.commit = func(ctx context.Context, conn *sql.Conn) error {
			_, _ = conn.ExecContext(ctx, "PRAGMA cache_size = 7") // marks this connection
			if took {
				if err := commitNow(ctx, conn); err != nil {
					t.Fatal(err)
				}
			}
			return broken
		}
		if _, err := d.Write(ctx, change(1)); !errors.Is(err, ErrUnclear) || !errors.Is(err, broken) {
			t.Errorf("took effect %t: %v", took, err)
		}
		if _, found, err := d.Result(ctx, tid("cmd", 1)); found != took || err != nil {
			t.Errorf("took effect %t: the lookup says %t, %v", took, found, err)
		}
		var mark int // when it took effect, there is nothing to roll back, and that fails
		if err := d.db.QueryRow("PRAGMA cache_size").Scan(&mark); err != nil || (mark == 7) == took {
			t.Errorf("took effect %t: the pool's connection has the mark %d, %v", took, mark, err)
		}
		d.commit = commitNow
		if s := must(t, d, change(2)); s.Sequence != map[bool]int64{true: 2, false: 1}[took] {
			t.Errorf("took effect %t: the next sequence is %d", took, s.Sequence)
		}
	}
}

// A write that is killed at any point leaves everything or nothing.
func TestAKilledWrite(t *testing.T) {
	p := approvedProfile(t)
	second := change(2, project(t, 2), repository(t, 1))
	if path := os.Getenv("STORE_KILLED_WRITE"); path != "" {
		d, err := p.open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		d.at = func(point string) {
			if point == os.Getenv("STORE_KILL_AT") {
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
		}
		_, err = d.Write(ctx, second)
		t.Fatal("not killed: ", err)
	}
	points := []string{}
	d, _ := opened(t)
	must(t, d, change(1, project(t, 1)))
	d.at = func(point string) { points = append(points, point) }
	must(t, d, second)
	if len(points) != 13 || points[0] != "begin" || points[12] != "commit" {
		t.Fatalf("points %q", points)
	}
	killed := map[string]bool{}
	for _, point := range points {
		if killed[point] {
			continue
		}
		killed[point] = true
		d, path := opened(t)
		must(t, d, change(1, project(t, 1)))
		before := dump(t, d.db)
		d.Close()
		cmd := exec.Command(os.Args[0], "-test.run=^TestAKilledWrite$")
		cmd.Env = append(os.Environ(), "STORE_KILLED_WRITE="+path, "STORE_KILL_AT="+point)
		if out, err := cmd.CombinedOutput(); err == nil || err.Error() != "signal: killed" {
			t.Fatalf("at %s the child ended with %v: %s", point, err, out)
		}
		d, err := p.open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		_, found, err := d.Result(ctx, tid("cmd", 2))
		if err != nil || found != (point == "commit") {
			t.Errorf("killed at %s: found %t, %v", point, found, err)
		}
		if after := dump(t, d.db); !found && after != before {
			t.Errorf("killed at %s, a part is left:\n%s", point, after)
		} else if found {
			holds(t, after, "ok", "project "+tid("prj", 1)+" 2", "repository "+tid("repo", 1)+" 1 "+tid("prj", 1))
		}
		if !found {
			must(t, d, second)
		}
		d.Close()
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

// The five are the command, the sequence, a stored body, and a record's and an event's current revision.
func TestDecideStopsAtAFailedQuery(t *testing.T) {
	d, _ := opened(t)
	must(t, d, everyKind(t))
	for n := 1; n <= 6; n++ {
		left := n
		_, _, err := change(2, evidence(t, tid("evd", 4), body, len(body))).decide(ctx, failsAt{d.db, &left}, d.schemas)
		if n <= 5 && (err == nil || !strings.Contains(err.Error(), "incomplete input")) || n == 6 && (left != 1 || err != nil) {
			t.Errorf("query %d fails: %v, with %d left", n, err, left)
		}
	}
}
