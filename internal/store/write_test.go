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
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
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

// project and repository name nothing but each other.
func project(t *testing.T, revision int64) map[string]any {
	return fixtureRecord(t, "project", 0, tid("prj", 1), revision, map[string]any{"documentation_locations": []any{}})
}

func repository(t *testing.T, revision int64) map[string]any {
	return fixtureRecord(t, "repository", 0, tid("repo", 1), revision, map[string]any{"capabilities": []any{}, "protection_evidence": nil})
}

// basis is what a first write needs besides record r: the policy that a project names, or the Planning Record that a requirement does.
func basis(r map[string]any) []map[string]any {
	rec := map[string]any{"schema_version": 1, "revision": int64(1), "project": named("project", tid("prj", 1))}
	switch r["id"] {
	case tid("prj", 1):
		rec["kind"], rec["id"], rec["statement"] = "policy", tid("pol", 1), "no paid API"
	case tid("req", 1):
		rec["kind"], rec["id"], rec["phase"], rec["need"], rec["scope"], rec["edges"] = "planning_record", tid("plr", 1), "INTAKE", "n", "s", []any{}
		rec["nodes"] = []any{map[string]any{"key": "G1", "kind": "GOAL", "statement": "s", "applicability": "UNKNOWN", "provenance": "p"}}
		rec["concerns"] = []any{map[string]any{"concern": "c", "applicability": "UNKNOWN", "disposition": "d"}}
	default:
		return nil
	}
	return []map[string]any{rec}
}

// change is a write by command n of the records, with one event for each. With no record, its
// event is about its own result.
func change(n int, records ...map[string]any) Write {
	w := Write{Command: Command{ID: tid("cmd", n), Type: "project.change", TypeVersion: 3, Actor: tid("act", 1),
		Correlation: "test", RequestDigest: strings.Repeat("a", 64)}, Records: records}
	about := []Ref{}
	for _, r := range records {
		if n == 1 {
			w.Records = append(w.Records, basis(r)...)
		}
		if recordKinds[r["kind"].(string)].exempt && r["kind"] != "verification_evidence" {
			continue
		}
		about = append(about, Ref{r["kind"].(string), r["id"].(string), r["revision"].(int64)})
	}
	if len(about) == 0 {
		about = []Ref{{"command_result", w.Command.ID, 1}}
	}
	for i, ref := range about {
		w.Events = append(w.Events, Event{tid("evt", 100*n+i), "record.changed", 2, ref})
	}
	w.Proofs = w.Needs()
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
		"SELECT 'receipt ' || update_id || ' ' || generation || ' ' || published_sequence || ' ' || body || ' ' || application_sequence FROM publication_receipt ORDER BY 1",
		"SELECT 'audit ' || finished_at || ' ' || position || ' ' || image_digest || ' ' || coalesce(held_since, 'none') || ' ' || application_sequence FROM publication_audit ORDER BY 1",
		"SELECT 'name ' || name || ' ' || revision || ' ' || digest || ' ' || record_id || ' ' || application_sequence FROM record_name ORDER BY 1",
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
	one := must(t, d, first)
	other, moved := project(t, 1), repository(t, 2)
	other["id"] = tid("prj", 2)
	moved["project"] = named("project", tid("prj", 2))
	two := must(t, d, change(2, project(t, 2), moved, other))
	rejected := change(3)
	rejected.Rejected = &Rejection{"STALE_REVISION", "revision 1 is not current", "read it again"}
	three := must(t, d, rejected)
	if one.Sequence != 1 || two.Sequence != 2 || three.Sequence != 3 {
		t.Fatalf("sequences %d, %d, %d", one.Sequence, two.Sequence, three.Sequence)
	}
	state := dump(t, d.read)
	holds(t, state, "ok", "1 "+tid("cmd", 1), "2 "+tid("cmd", 2), "3 "+tid("cmd", 3),
		"project "+tid("prj", 1)+" 2", "project "+tid("prj", 2)+" 1", "repository "+tid("repo", 1)+" 2 "+tid("prj", 2),
		tid("cmd", 1)+" 1 project.change 3 RELEASED", tid("cmd", 3)+" 1 project.change 3 REJECTED",
		tid("evt", 100)+" 1 1 0 record.changed 2 "+tid("prj", 1)+" 1 "+tid("act", 1)+" "+tid("cmd", 1),
		tid("evt", 101)+" 1 1 1 record.changed 2 "+tid("repo", 1)+" 1 "+tid("act", 1)+" "+tid("cmd", 1),
		tid("evt", 300)+" 1 3 0 record.changed 2 "+tid("cmd", 3)+" 1 "+tid("act", 1)+" "+tid("cmd", 3))
	if n := strings.Count(state, "\n"); n != 1+3+15+15+2+1+3+6 {
		t.Errorf("%d rows:\n%s", n, state)
	}
	// Every stored record is valid, is under its own digest, and has this command's provenance.
	rows, err := d.read.Query("SELECT r.record_id, r.revision, r.application_sequence, c.digest, c.bytes FROM record_revision r JOIN record_content c ON c.digest = r.content")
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
	before := dump(t, d.read)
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
		"a rejection with a name": {with(change(3), func(w *Write) {
			w.Rejected, w.Names = &Rejection{"STALE_REVISION", "d", "n"}, []Name{{"file x", 1, "", tid("pol", 1)}}
		}), ErrRejected},
		"a rejection with a change":    {with(change(3, project(t, 3)), func(w *Write) { w.Rejected = &Rejection{"STALE_REVISION", "d", "n"} }), ErrRejected},
		"a reference to nothing":       {change(3, orphan), ErrReference},
		"a cause that is not stored":   {with(change(3), func(w *Write) { w.Command.Cause = &Ref{Kind: "command_result", ID: tid("cmd", 9)} }), ErrReference},
		"a target at another revision": {with(change(3), func(w *Write) { w.Command.Target = &Ref{"project", tid("prj", 1), 3} }), ErrReference},
		"a Worker Attempt not stored":  {with(change(3), func(w *Write) { w.Command.Attempt = tid("att", 1) }), ErrReference},
		"a documentation repository":   {change(3, sample(t, "project", tid("prj", 1), 3)), ErrReference},
		"evidence deep in a list":      {change(3, fixtureRecord(t, "repository", 0, tid("repo", 1), 1, map[string]any{"protection_evidence": nil})), ErrReference},
		"an event about nothing":       {with(change(3), other(Ref{"project", tid("prj", 7), 1})), ErrReference},
		"an unknown field":             {change(3, extra), nil},
		"damaged text":                 {change(3, damaged), ErrNotCanonical},
		"a fraction":                   {change(3, fraction), nil},
		"a bad actor":                  {with(change(3), func(w *Write) { w.Command.Actor = "" }), nil},
		"a bad event":                  {with(change(3), func(w *Write) { w.Events[0].Type = "" }), nil},
		"a bad command":                {with(change(3), func(w *Write) { w.Command.RequestDigest = "" }), nil},
	} {
		_, err := d.Write(ctx, c.w)
		if err == nil || c.want != nil && !errors.Is(err, c.want) || c.want == nil && !strings.Contains(err.Error(), "jsonschema") && !errors.Is(err, ErrNotCanonical) {
			t.Errorf("%s: %v", name, err)
		}
		if after := dump(t, d.read); after != before {
			t.Fatalf("%s left a trace:\n%s", name, after)
		}
	}
	// Two records of one write may name each other, and a command an earlier revision.
	each := change(3, sample(t, "project", tid("prj", 1), 3), repository(t, 1))
	each.Command.Target = &Ref{"project", tid("prj", 1), 1}
	if s := must(t, d, each); s.Sequence != 3 {
		t.Errorf("the next write has sequence %d", s.Sequence)
	}
}

// A policy and a Planning Record need no event, and a project can't be saved before the policy that it names.
func TestAPlansBasisReadsBack(t *testing.T) {
	d, _ := opened(t)
	alone := change(1, project(t, 1))
	alone.Records = alone.Records[:1]
	if _, err := d.Write(ctx, alone); !errors.Is(err, ErrReference) {
		t.Errorf("a project whose policy isn't stored: %v", err)
	}
	first, second := change(1, project(t, 1), sample(t, "planning_record", tid("plr", 1), 1)), change(2, sample(t, "planning_record", tid("plr", 1), 2))
	for _, w := range []Write{first, second} {
		w.Records[len(w.Records)-1]["project"] = named("project", tid("prj", 1))
		must(t, d, w)
		asSent(t, d, w)
	}
	if got := short(each(t, d, "id, revision, project_id", "planning_record") + "\n" + each(t, d, "id, revision, project_id", "policy")); got != "plr1 2 prj1\npol1 1 prj1" {
		t.Errorf("the rows are\n%s", got)
	}
}

// An attempt, a Finding, an event, a Delivery Baseline or a dependency that names a record of a kind that has no table is refused with that reason, each
// time. Elsewhere such a kind may be named.
func TestASubjectNeedsATable(t *testing.T) {
	d, _ := opened(t)
	must(t, d, everyKind(t))
	about := exact("change_request", tid("chr", 1), 1)
	attempt := func(subject any) map[string]any {
		return fixtureRecord(t, "worker_attempt", 5, tid("att", 3), 1, map[string]any{"subject": subject, "inputs": []any{about}})
	}
	event := change(2)
	event.Events[0].Subject = Ref{"change_request", tid("chr", 1), 1}
	before := dump(t, d.read)
	for name, w := range map[string]Write{"attempt": change(2, attempt(about)), "event": event,
		"baseline":   change(2, fixtureRecord(t, "delivery_baseline", 0, tid("dbl", 3), 1, map[string]any{"members": []any{exact("requirement", tid("req", 1), 1), about}})),
		"dependency": change(2, fixtureRecord(t, "work_item_dependency", 0, tid("dep", 3), 1, map[string]any{"prerequisite": about})),
		"finding":    change(2, fixtureRecord(t, "finding", 1, tid("fnd", 4), 1, map[string]any{"subject": about, "producer/worker_attempt": named("worker_attempt", tid("att", 1))}))} {
		for range 2 {
			if _, err := d.Write(ctx, w); !errors.Is(err, ErrReference) || errors.Is(err, ErrUnclear) || !strings.Contains(err.Error(), "a change_request, a kind that has no table") {
				t.Errorf("an %s about a Change Request: %v", name, err)
			}
		}
	}
	if dump(t, d.read) != before {
		t.Error("a refused subject left a trace")
	}
	bound := binding(t, d, 1, map[string]any{"subject": map[string]any{"kind": "change_request", "id": tid("chr", 1), "revision": 1, "digest": digest(body)}})
	must(t, d, change(2, attempt(exact("validation_target", tid("vt", 1), 1)), bound))
}

func TestANameIsSavedOnce(t *testing.T) {
	d, _ := opened(t)
	must(t, d, change(1))
	w := change(2)
	w.Names = []Name{{"file x", 1, "d1", tid("pol", 1)}, {"file x", 3, "d3", tid("pol", 3)}, {"file y", 9, "d9", tid("pol", 9)}}
	must(t, d, w)
	if got := each(t, d, "application_sequence", "record_name"); got != "2\n2\n2" {
		t.Errorf("the names were saved at %s", got)
	}
	again := change(3)
	again.Names = []Name{{"file z", 1, "", tid("pol", 4)}, {"file x", 3, "d3", tid("pol", 4)}}
	if _, err := d.Write(ctx, again); err == nil || !strings.Contains(err.Error(), "file x") {
		t.Errorf("a second record under one name: %v", err)
	}
	at := filepath.Join(t.TempDir(), "copy")
	if err := d.Copy(ctx, at); err != nil {
		t.Fatal(err)
	}
	v, err := OpenView(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Discard()
	for want, newest := range map[Name]int64{w.Names[0]: 3, w.Names[1]: 3, {"file x", 2, "", ""}: 3, {"file z", 1, "", ""}: 0} {
		if n, last, err := v.Named(ctx, want.Name, want.Revision); err != nil || n != want || last != newest {
			t.Errorf("%+v, newest %d, %v; want %+v and %d", n, last, err, want, newest)
		}
	}
}

// A save stops at the first row that cannot be written, or at a panic.
func TestWriteStopsPartWay(t *testing.T) {
	d, _ := opened(t)
	before := dump(t, d.read)
	for _, table := range []string{"application_transaction", "record_content", "record_revision", "project", "repository", "command_result", "ledger_event"} {
		if _, err := d.write.Exec("DROP TRIGGER IF EXISTS temp.stop; CREATE TEMP TRIGGER stop BEFORE INSERT ON main." + table + " BEGIN SELECT RAISE(ABORT, 'stopped here'); END"); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Write(ctx, change(1, project(t, 1), repository(t, 1))); err == nil || !strings.Contains(err.Error(), "stopped here") || dump(t, d.read) != before {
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

func TestWritesRunOneAtATime(t *testing.T) {
	d, _ := opened(t)
	var wg sync.WaitGroup
	seqs := make([]bool, 21)
	var mu sync.Mutex
	for n := 1; n <= 20; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := d.Write(ctx, change(n))
			mu.Lock()
			defer mu.Unlock()
			if err != nil || s.Sequence < 1 || s.Sequence > 20 || seqs[s.Sequence] {
				t.Errorf("command %d: sequence %d, %v", n, s.Sequence, err)
				return
			}
			seqs[s.Sequence] = true
		}()
	}
	wg.Wait()
	if n := d.write.Stats().MaxOpenConnections; n != 1 {
		t.Errorf("%d writing connections", n)
	}
}

func TestWriteWaitsForTheLock(t *testing.T) {
	d, path := opened(t)
	other := unchecked(t, path)
	defer other.Close()
	other.SetMaxOpenConns(1)
	lock := func(stmt string) {
		if _, err := other.Exec(stmt); err != nil {
			t.Error(err)
		}
	}
	lock("BEGIN IMMEDIATE; DELETE FROM project")
	time.AfterFunc(300*time.Millisecond, func() { lock("COMMIT") })
	start := time.Now()
	must(t, d, change(1))
	if waited := time.Since(start); waited < 200*time.Millisecond {
		t.Errorf("the write did not wait: %v", waited)
	}
	before := dump(t, d.read)
	lock("BEGIN IMMEDIATE")
	if _, err := d.write.Exec("PRAGMA busy_timeout = 200"); err != nil {
		t.Fatal(err)
	}
	d.at = func(point string) { t.Errorf("under a lock, the write reaches %s", point) }
	if _, err := d.Write(ctx, change(2)); err == nil || !strings.Contains(err.Error(), "locked") || errors.Is(err, ErrUnclear) {
		t.Errorf("under a lock that stays: %v", err)
	}
	d.at = func(string) {}
	lock("ROLLBACK")
	if after := dump(t, d.read); after != before {
		t.Errorf("a failed wait left a trace:\n%s", after)
	}
	must(t, d, change(2))
}

func TestAnUnclearCommit(t *testing.T) {
	d, path := opened(t)
	late, cancel := context.WithCancel(ctx)
	d.at = func(point string) {
		if point == "references" {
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
	_, broken := d.write.Exec("INSERT INTO schema_migration (id) VALUES ('')") // an error of SQLite's own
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
		if err := d.write.QueryRow("PRAGMA cache_size").Scan(&mark); err != nil || (mark == 7) == took {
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
	second.Receipt = &Receipt{tid("upd", 1), 7, 1, []byte("{}")}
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
	if len(points) != 15 || points[0] != "begin" || points[14] != "commit" {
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
		before := dump(t, d.read)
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
		if after := dump(t, d.read); !found && after != before {
			t.Errorf("killed at %s, a part is left:\n%s", point, after)
		} else if found {
			holds(t, after, "ok", "receipt "+tid("upd", 1)+" 7 1 {} 2", "project "+tid("prj", 1)+" 2", "repository "+tid("repo", 1)+" 1 "+tid("prj", 1))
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

// The thirteen are the command, the sequence, a stored body, two records' and two events' current
// revisions, and then what the two need: that body again, and five artifacts.
func TestDecideStopsAtAFailedQuery(t *testing.T) {
	d, _ := opened(t)
	must(t, d, everyKind(t))
	for n := 1; n <= 14; n++ {
		left := n
		_, _, err := change(2, evidence(t, tid("evd", 4), body, len(body)), fixtureRecord(t, "verification_evidence", 0, tid("evd", 5), 1, nil)).decide(ctx, failsAt{d.write, &left}, d.schemas)
		if n <= 13 && (err == nil || !strings.Contains(err.Error(), "incomplete input")) || n == 14 && (left != 1 || err != nil) {
			t.Errorf("query %d fails: %v, with %d left", n, err, left)
		}
	}
	left := 1
	if err := refers(ctx, failsAt{d.write, &left}, project(t, 1)); err == nil || errors.Is(err, ErrReference) {
		t.Errorf("a failed query for a reference gives %v", err)
	}
}

// Another package gets no handle that can write, and those meant for reading cannot.
func TestOnlyThisPackageCanWrite(t *testing.T) {
	d, _ := opened(t)
	copied := filepath.Join(t.TempDir(), "copy")
	err := d.Copy(ctx, copied)
	v, unopened := OpenView(ctx, copied)
	if err != nil || unopened != nil {
		t.Fatal(err, unopened)
	}
	defer v.Discard()
	for of, want := range map[reflect.Type]string{reflect.TypeOf(d): "After Close Copy Factory Now Result Write Wrote ", reflect.TypeOf(v): "ActiveBlockers Admitted Artifacts Attention Binding Blockers Blocking Body Candidate Certificate Close Commits Copy Discard EndedBlocked Events Factory Filed GrantPrefixes History LastAudit Later Launch Launches Links List Named Obligations Open OpenGrants OpenedByWorkers Owned Pieces Prerequisites Proved Published Raised Record ReleaseOf Releases Reports Repository Result Revision Roots SameRows Sequence Size Sizes Stopped Storage StuckOver Testing Unjudged Unsettled UserHeld WayBack Whole WorkerContainers "} {
		names := ""
		for i := range of.NumMethod() {
			names += of.Method(i).Name + " "
		}
		for i := range of.Elem().NumField() {
			if f := of.Elem().Field(i); f.IsExported() {
				names += "field " + f.Name
			}
		}
		if names != want {
			t.Errorf("%s gives out %s", of, names)
		}
	}
	for name, db := range map[string]*sql.DB{"reading": d.read, "copy": v.db} {
		db.SetMaxOpenConns(1)
		for _, stmt := range []string{"DELETE FROM project", "PRAGMA query_only = 0; DELETE FROM project"} {
			if _, err := db.Exec(stmt); err == nil {
				t.Errorf("the %s handle ran %s", name, stmt)
			}
		}
	}
}

// An image is copied too, and still nobody can write it. A copy that opens may be damaged.
func TestACopyOfAnImage(t *testing.T) {
	d, path := opened(t)
	d.Close()
	v, err := OpenImage(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	v.db.SetMaxOpenConns(1)
	copied := filepath.Join(t.TempDir(), "copy")
	if err := v.Copy(ctx, copied); err != nil {
		t.Fatal(err)
	}
	if _, err := v.db.Exec("DELETE FROM project"); err == nil {
		t.Error("the image can be written after it was copied")
	}
	page := 0
	for _, torn := range []bool{false, true} {
		if b, _ := os.ReadFile(copied); torn { // a page that nothing reads when it opens
			clear(b[(page-1)*4096 : page*4096])
			os.WriteFile(copied, b, 0o600)
		}
		c, err := OpenView(ctx, copied)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Whole(ctx); (err != nil) != torn {
			t.Errorf("torn %t: %v", torn, err)
		}
		c.db.QueryRow("SELECT rootpage FROM sqlite_schema WHERE name = 'finding'").Scan(&page)
		c.Close()
	}
}

func grant(t *testing.T, n int, bytes int64) map[string]any {
	return fixtureRecord(t, "storage_grant", 0, tid("stg", n), 1, map[string]any{"bytes": bytes, "prefixes": []any{"all/", fmt.Sprint(n, "/")}})
}

func retired(t *testing.T, n int, bytes int64, by string, counts int64) map[string]any {
	return fixtureRecord(t, "storage_grant", 1, tid("stg", n), 2, map[string]any{"bytes": bytes, "prefixes": []any{"all/", fmt.Sprint(n, "/")}, "retired": map[string]any{"by": by, "bytes": counts}})
}

// TestWhatCountsAgainstTheStorage covers P12b's sum: a grant counts in full until it is retired.
func TestWhatCountsAgainstTheStorage(t *testing.T) {
	d, _ := opened(t)
	for i, step := range []struct {
		records      []map[string]any
		stored, open int64
		grants       string
	}{
		{nil, 0, 0, ""},
		{[]map[string]any{grant(t, 1, 100)}, 0, 100, "stg1"},
		{[]map[string]any{grant(t, 3, 30), grant(t, 2, 50)}, 0, 180, "stg1 stg2 stg3"},
		{[]map[string]any{retired(t, 1, 100, "FINAL_SUM", 7), grant(t, 4, 1)}, 7, 81, "stg2 stg3 stg4"},
		{[]map[string]any{retired(t, 2, 50, "FINAL_SUM", 0), retired(t, 4, 1, "FINAL_SUM", 1)}, 8, 30, "stg3"},
		{[]map[string]any{retired(t, 3, 30, "INVENTORY", 500)}, 500, 0, ""}, // for those that were retired before it too
		{[]map[string]any{grant(t, 5, 9), grant(t, 6, 9), grant(t, 7, 9), grant(t, 8, 9)}, 500, 36, "stg5 stg6 stg7 stg8"},
		{[]map[string]any{retired(t, 8, 9, "FINAL_SUM", 1)}, 501, 27, "stg5 stg6 stg7"},
		// One inventory for two grants. The third was retired with it, not before it.
		{[]map[string]any{retired(t, 5, 9, "INVENTORY", 400), retired(t, 6, 9, "INVENTORY", 400), retired(t, 7, 9, "FINAL_SUM", 3)}, 403, 0, ""},
	} {
		if step.records != nil {
			must(t, d, change(i, step.records...))
		}
		path := filepath.Join(t.TempDir(), "copy.db")
		if err := d.Copy(ctx, path); err != nil {
			t.Fatal(err)
		}
		v, err := OpenView(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		stored, open, err := v.Storage(ctx)
		if errors.Is(err, ErrNoGrants) != (i == 0) || i > 0 && err != nil || stored != step.stored || open != step.open {
			t.Errorf("step %d: %d stored, %d open, %v", i, stored, open, err)
		}
		grants, err := v.OpenGrants(ctx)
		var ids []string
		for _, b := range grants {
			ids = append(ids, at(decode(t, b), "id").(string))
		}
		if got := short(strings.Join(ids, " ")); err != nil || got != step.grants {
			t.Errorf("step %d: open are %s, %v", i, got, err)
		}
		prefixes, err := v.GrantPrefixes(ctx)
		// At step 3 one grant is retired and three are open. At the last all are retired.
		if want, look := map[int]string{0: "", 1: "1/ all/", 3: "1/ 2/ 3/ 4/ all/", 8: "1/ 2/ 3/ 4/ 5/ 6/ 7/ 8/ all/"}[i]; err != nil || look && strings.Join(prefixes, " ") != want {
			t.Errorf("step %d: grants were for %q, %v", i, prefixes, err)
		}
		v.Discard()
	}
}

func TestAGrantIsRetiredOnceAndNeverChanged(t *testing.T) {
	d, _ := opened(t)
	must(t, d, change(1, grant(t, 1, 100)))
	refuse := func(name string, rec map[string]any, want error) {
		t.Helper()
		before := dump(t, d.read) + each(t, d, "id, revision, bytes, retired_by, retired_bytes", "storage_grant")
		if _, err := d.Write(ctx, change(9, rec)); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
		}
		if dump(t, d.read)+each(t, d, "id, revision, bytes, retired_by, retired_bytes", "storage_grant") != before {
			t.Fatalf("%s left a trace", name)
		}
	}
	for name, v := range map[string]any{"generation": 8, "adapter": "adapter-2", "class": "CONTROL", "prefixes": []any{"artifacts/"}, "bytes": 99, "writes": 1, "requests": 1, "seconds": 599} {
		rec := retired(t, 1, 100, "FINAL_SUM", 1)
		rec[name] = v
		refuse("another "+name, rec, ErrBound)
	}
	refuse("more charged than it held", retired(t, 1, 100, "FINAL_SUM", 101), nil)
	bare := grant(t, 1, 100)
	bare["revision"] = int64(2)
	refuse("a second revision that retires nothing", bare, nil)
	must(t, d, change(2, retired(t, 1, 100, "FINAL_SUM", 100)))
	refuse("retired again", retired(t, 1, 100, "INVENTORY", 1), ErrRevision)
	third := retired(t, 1, 100, "FINAL_SUM", 100)
	third["revision"] = int64(3)
	refuse("a third revision", third, nil)
}

// The receipt of the publication before a command is stored with it, also if it is rejected, and once.
func TestTheReceiptBefore(t *testing.T) {
	d, _ := opened(t)
	first, second := &Receipt{tid("upd", 1), 7, 4, []byte(`{"a":1}`)}, &Receipt{tid("upd", 2), 7, 6, []byte(`{"a":2}`)}
	for i, r := range []*Receipt{nil, first, first, second} {
		w := change(i+1, project(t, int64(i+1)))
		if w.Receipt = r; i == 1 {
			w = change(2)
			w.Rejected, w.Receipt = &Rejection{"STALE_REVISION", "d", "n"}, r
		} else if i > 1 {
			w.Records[0]["revision"], w.Events[0].Subject.Revision = int64(i), int64(i)
		}
		if s := must(t, d, w); strings.Contains(string(s.Result), "upd_") {
			t.Errorf("the result names it: %s", s.Result)
		}
	}
	state := dump(t, d.read)
	holds(t, state, "receipt "+tid("upd", 1)+` 7 4 {"a":1} 2`, "receipt "+tid("upd", 2)+` 7 6 {"a":2} 4`)
	if n := strings.Count(state, "receipt upd_"); n != 2 {
		t.Errorf("%d receipts", n)
	}
	w := change(5)
	w.Receipt = &Receipt{tid("upd", 3), 7, 7, []byte("no JSON")}
	if _, err := d.Write(ctx, w); err == nil {
		t.Error("a receipt that is no JSON was stored")
	}
}

// The audit that ended before a command is stored with it, also if the command is rejected, and once.
func TestTheLastAudit(t *testing.T) {
	d, _ := opened(t)
	last := func() *Audit {
		a, err := (&View{db: d.read}).LastAudit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	at := time.Date(2026, 12, 30, 1, 2, 3, 0, time.FixedZone("", 3600))
	first, second := &Audit{4, strings.Repeat("a", 64), at, time.Time{}}, &Audit{6, strings.Repeat("b", 64), at.Add(time.Nanosecond), at.Add(-time.Hour)}
	back := &Audit{7, second.Image, at.Add(-time.Minute), at} // the clock was put back during the hold
	for i, a := range []*Audit{nil, first, first, second, back} {
		w := change(i + 1)
		if w.Audit = a; i < 2 {
			w.Rejected = &Rejection{"STALE_REVISION", "d", "n"}
		}
		must(t, d, w)
		if got := last(); (got == nil) != (a == nil) || a != nil && (got.Position != a.Position || got.Image != a.Image || !got.At.Equal(a.At) || !got.Held.Equal(a.Held)) {
			t.Errorf("%d: %+v, not %+v", i, got, a)
		}
	}
	state := dump(t, d.read)
	holds(t, state, "audit 2026-12-30T00:02:03.000000000Z 4 "+first.Image+" none 2", "audit 2026-12-30T00:02:03.000000001Z 6 "+second.Image+" 2026-12-29T23:02:03.000000000Z 4")
	if n := strings.Count(state, "audit 2026"); n != 3 {
		t.Errorf("%d audits", n)
	}
}

func TestTheRecoveryRoots(t *testing.T) {
	d, _ := opened(t)
	v := &View{db: d.read}
	root := func(n int, lineage string, position int64) map[string]any {
		b := strings.Repeat(fmt.Sprint(n), 64)
		r := fixtureRecord(t, "recovery_root", 0, tid("rrm", n), 1, map[string]any{"lineage": lineage, "position": position, "image_digest": b})
		r["manifest"].(map[string]any)["location"], r["manifest"].(map[string]any)["digest"] = "r2:roots/"+b, b
		return r
	}
	for i, r := range []map[string]any{root(1, "a/", 10000), root(2, "a/", 30000), root(3, "b/", 90000), root(4, "a/", 20000)} {
		w := change(i+1, r)
		body := func(txid, image string) []byte {
			return fmt.Appendf(nil, `{"lineage":"l%d","txid":%q,"image_sha256":%q}`, i, txid, image)
		}
		w.Receipt = &Receipt{tid("upd", i+1), 7, int64(i + 10), body([]string{"000000000000001f", "00000000000000ff", "000000000000001f", "0000000000000100"}[i], []string{"x", "x", "y", "x"}[i])}
		unproved := w
		unproved.Proofs = nil
		if _, err := d.Write(ctx, unproved); !errors.Is(err, ErrUnproved) {
			t.Errorf("a manifest that is nowhere: %v", err)
		}
		must(t, d, w)
	}
	again := change(5, root(5, "b/", 1)) // the same position and image in a new lineage
	again.Receipt = &Receipt{tid("upd", 5), 8, 14, []byte(`{"lineage":"l4","txid":"0000000000000100","image_sha256":"x"}`)}
	must(t, d, again)
	roots, err := v.Roots(ctx, "a/")
	if len(roots) != 3 || roots[0] != (Root{30000, 1, strings.Repeat("2", 64)}) || roots[1].Position != 20000 || roots[2].Position != 10000 || err != nil {
		t.Errorf("%v, %v", roots, err)
	}
	for _, c := range []struct {
		lineage      string
		at, snapshot uint64
		want         WayBack
		warns        string
	}{
		{"a/", 30500, 30100, WayBack{500, 500, 30500}, ""},
		{"a/", 30500, 30000, WayBack{500, 10500, 30500}, "one ticket has 8192"}, // the newest root is restored from the same snapshot
		{"b/", 98192, 98000, WayBack{8192, 8192, 98192}, ""},
		{"b/", 98193, 98000, WayBack{8193, 8193, 98193}, "one ticket has 8192"},
		{"c/", 24576, 24000, WayBack{24576, 24576, 24576}, "one ticket has 8192"},
		{"a/", 30000, 29000, WayBack{0, 10000, 30000}, "one ticket has 8192"},
		{"a/", 25000, 24900, WayBack{5000, 5000, 25000}, ""}, // not over a later root
		{"b/", 90001, 0, WayBack{1, 90001, 90001}, "the control grant has 24576"},
		{"c/", 24577, 24000, WayBack{24577, 24577, 24577}, "the control grant has 24576"},
	} {
		w, err := v.WayBack(ctx, c.lineage, c.at, c.snapshot)
		if warn := w.Warn(); err != nil || w != c.want || (warn == nil) != (c.warns == "") || warn != nil && (!errors.Is(warn, ErrFar) || !strings.Contains(warn.Error(), c.warns)) {
			t.Errorf("%+v: %+v, %v, %v", c, w, warn, err)
		}
	}
	all, err := v.Artifacts(ctx, 2)
	if one := strings.Repeat("1", 64); len(all) != 2 || all[0] != (Artifact{one, "r2:roots/" + one, 300}) || all[1].Location != "r2:roots/"+strings.Repeat("2", 64) || err != nil {
		t.Errorf("%v, %v", all, err)
	}
	for _, c := range []struct {
		position uint64
		image    string
		lineage  string
		sequence int64
	}{{31, "x", "l0", 10}, {31, "y", "l2", 12}, {255, "x", "l1", 11}, {32, "x", "", 0}, {255, "y", "", 0}, {256, "x", "l4", 14}} {
		if lineage, sequence, found, err := v.Published(ctx, c.position, c.image); lineage != c.lineage || sequence != c.sequence || found != (c.lineage != "") || err != nil {
			t.Errorf("%+v: %q, %d, %t, %v", c, lineage, sequence, found, err)
		}
	}
	second := root(1, "a/", 100)
	second["revision"] = int64(2)
	later := root(6, "a/", 400)
	later["application_sequence"] = int64(9)
	for name, r := range map[string]map[string]any{"a second revision": second, "a sequence that doesn't exist": later} {
		if _, err := d.Write(ctx, change(9, r)); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
}
