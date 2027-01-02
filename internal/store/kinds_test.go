package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// first makes every reference in v to a kind that has a table name the kind's record 1, at revision 1.
func first(v any) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			first(one)
		}
	case map[string]any:
		kind, _ := v["kind"].(string)
		if _, tabled := recordKinds[kind]; tabled {
			v["id"] = tid(strings.Split(v["id"].(string), "_")[0], 1)
			if v["revision"] != nil {
				v["revision"] = 1
			}
		}
		for _, one := range v {
			first(one)
		}
	}
}

// fixtureRecord is the kind's positive fixture number n, as revision of record id, without its
// provenance, with first's references, and with the values that set names by path. A nil value
// removes one.
func fixtureRecord(t *testing.T, kind string, n int, id string, revision int64, set map[string]any) map[string]any {
	t.Helper()
	rec := fixtureNumber(t, kind, n)
	delete(rec, "provenance")
	first(rec)
	rec["id"], rec["revision"] = id, revision
	for path, v := range set {
		m, name := rec, path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			m, name = at(rec, path[:i]).(map[string]any), path[i+1:]
		}
		if m[name] = v; v == nil {
			delete(m, name)
		}
	}
	return rec
}

func exact(kind, id string, revision int64) map[string]any { return Ref{kind, id, revision}.json() }

// each is every row of a table, its columns joined, in order.
func each(t *testing.T, d *DB, columns, table string) string {
	t.Helper()
	var s string
	q := "SELECT coalesce(group_concat(r, char(10)), '') FROM (SELECT concat_ws(' ', " + columns + ") AS r FROM " + table + " ORDER BY 1)"
	if err := d.read.QueryRow(q).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// short writes tid's IDs as in "wi1", so that the expected rows can be read.
func short(s string) string {
	for i := range 10 {
		s = strings.ReplaceAll(s, tid("", i), fmt.Sprint(i))
	}
	return s
}

// asSent checks that every record of w is stored as it was handed in, but for its provenance.
func asSent(t *testing.T, d *DB, w Write) {
	t.Helper()
	for _, rec := range w.Records {
		var b []byte
		if err := d.read.QueryRow("SELECT c.bytes FROM record_revision r JOIN record_content c ON c.digest = r.content WHERE r.record_id = ? AND r.revision = ?", rec["id"], rec["revision"]).Scan(&b); err != nil {
			t.Fatal(err)
		}
		if got := canonical(t, patch(t, decode(t, b), "/provenance", nil, true)); !bytes.Equal(got, canonical(t, rec)) {
			t.Errorf("%s is\n%s\nwant\n%s", rec["id"], got, canonical(t, rec))
		}
	}
}

var body = []byte("an evidence body\x00")

func evidence(t *testing.T, id string, b []byte, size int) map[string]any {
	return fixtureRecord(t, "verification_evidence", 1, id, 1, map[string]any{"subject/work_item": exact("work_item", tid("wi", 2), 1),
		"artifact/digest": digest(b), "artifact/size": size, "artifact/location": blobs + digest(b)})
}

// report is an attempt report of the type that the fixture n has, with message b.
func report(t *testing.T, n int, id string, attempt int, b []byte) map[string]any {
	return fixtureRecord(t, "attempt_report", n, id, 1, map[string]any{"worker_attempt": named("worker_attempt", tid("att", attempt)),
		"message": map[string]any{"digest": digest(b), "size": len(b)}})
}

// everyKind is one write of the kinds that this file tests.
func everyKind(t *testing.T) Write {
	prj, repo := named("project", tid("prj", 1)), named("repository", tid("repo", 1))
	item := func(n int) map[string]any { return exact("work_item", tid("wi", n), 1) }
	attempt := func(n int) map[string]any { return named("worker_attempt", tid("att", n)) }
	pkg := sample(t, "review_package", tid("pkg", 1), 1)
	for _, list := range []string{"files", "evaluations"} {
		pkg[list].([]any)[0].(map[string]any)["artifact"] = evidence(t, tid("evd", 2), body, len(body))["artifact"]
	}
	pkg["manifest"] = evidence(t, tid("evd", 2), body, len(body))["artifact"]
	w := change(1, project(t, 1), repository(t, 1), pkg, sample(t, "phase_release", tid("phr", 1), 1), sample(t, "design_baseline", tid("dsb", 1), 1), sample(t, "constraint", tid("cst", 1), 1),
		sample(t, "verification_plan", tid("vpl", 1), 1), sample(t, "implementation_envelope", tid("ien", 1), 1), sample(t, "execution_envelope", tid("xen", 1), 1),
		fixtureRecord(t, "requirement", 0, tid("req", 1), 1, nil), fixtureRecord(t, "requirement", 0, tid("req", 2), 1, nil),
		fixtureRecord(t, "delivery_baseline", 0, tid("dbl", 1), 1, map[string]any{"predecessor": nil, "members": []any{exact("requirement", tid("req", 1), 1)}}),
		fixtureRecord(t, "delivery_baseline", 0, tid("dbl", 2), 1, map[string]any{"predecessor": exact("delivery_baseline", tid("dbl", 1), 1),
			"members": []any{exact("requirement", tid("req", 2), 1), item(1)}}),
		fixtureRecord(t, "work_item", 0, tid("wi", 1), 1, map[string]any{"project": prj, "repository": repo, "delivery_baseline": exact("delivery_baseline", tid("dbl", 2), 1),
			"requirements": []any{exact("requirement", tid("req", 1), 1), exact("requirement", tid("req", 2), 1)}}),
		fixtureRecord(t, "work_item", 1, tid("wi", 2), 1, map[string]any{"project": prj, "repository": repo, "delivery_baseline": exact("delivery_baseline", tid("dbl", 1), 1),
			"requirements": []any{exact("requirement", tid("req", 1), 1)}}),
		fixtureRecord(t, "work_item_dependency", 0, tid("dep", 1), 1, map[string]any{"work_item": named("work_item", tid("wi", 1)), "prerequisite": item(2)}),
		fixtureRecord(t, "work_item_blocker", 0, tid("blk", 1), 1, map[string]any{"work_item": named("work_item", tid("wi", 2))}),
		fixtureRecord(t, "worker_attempt", 1, tid("att", 1), 1, map[string]any{"job": named("worker_job", tid("job", 7)), "work_item": named("work_item", tid("wi", 1))}),
		fixtureRecord(t, "worker_attempt", 0, tid("att", 2), 1, map[string]any{"job": named("worker_job", tid("job", 8)), "work_item": named("work_item", tid("wi", 1)), "predecessor": attempt(1)}),
		fixtureRecord(t, "finding", 0, tid("fnd", 1), 1, map[string]any{"subject": item(1), "producer/worker_attempt": attempt(2), "work_item": named("work_item", tid("wi", 2))}),
		fixtureRecord(t, "finding", 5, tid("fnd", 2), 1, map[string]any{"subject": exact("work_item", tid("wi", 2), 1), "producer/source_event": named("ledger_event", tid("evt", 100))}),
		fixtureRecord(t, "finding", 7, tid("fnd", 3), 1, map[string]any{"subject": item(1), "producer/worker_attempt": attempt(2), "duplicate_of": named("finding", tid("fnd", 1))}),
		fixtureRecord(t, "review_result", 0, tid("rvr", 1), 1, map[string]any{"work_item": item(1), "attempt": attempt(2), "round": 3,
			"findings": []any{named("finding", tid("fnd", 1)), named("finding", tid("fnd", 3))}}),
		fixtureRecord(t, "validation_target", 0, tid("vt", 1), 1, nil), fixtureRecord(t, "package_annotation", 0, tid("ann", 1), 1, nil),
		sample(t, "owner_action", tid("oac", 1), 1), fixtureRecord(t, "phase_release", 1, tid("phr", 2), 1, map[string]any{"replaces/id": tid("phr", 1)}),
		fixtureRecord(t, "attention_item", 0, tid("atn", 1), 1, nil), fixtureRecord(t, "attention_item", 1, tid("atn", 2), 1, nil),
		report(t, 0, tid("rpt", 1), 1, body), report(t, 1, tid("rpt", 2), 2, []byte("a blocker")),
		fixtureRecord(t, "candidate", 3, tid("cnd", 1), 1, map[string]any{"work_item": item(1), "attempt": attempt(2), "updates": exact("candidate", tid("cnd", 2), 1)}),
		fixtureRecord(t, "candidate", 0, tid("cnd", 2), 1, map[string]any{"work_item": item(1), "attempt": attempt(2)}),
		fixtureRecord(t, "acceptance_certificate", 0, tid("crt", 1), 1, map[string]any{"work_item": item(1), "candidate": exact("candidate", tid("cnd", 2), 1), "attempt": attempt(1)}),
		fixtureRecord(t, "incomplete_review", 0, tid("irv", 1), 1, map[string]any{"work_item": item(1), "attempt": attempt(2)}), fixtureRecord(t, "incomplete_review", 0, tid("irv", 2), 1, map[string]any{"work_item": item(1), "attempt": attempt(1)}),
		fixtureRecord(t, "verification_evidence", 0, tid("evd", 1), 1, map[string]any{"subject/work_item": item(1), "producer/worker_attempt": attempt(2)}),
		evidence(t, tid("evd", 2), body, len(body)), fixtureRecord(t, "verification_evidence", 2, tid("evd", 3), 1, nil))
	w.Events = w.Events[:len(w.Events)-3] // evidence needs no event of its own
	w.Bodies = [][]byte{body, []byte("a blocker")}
	return w
}

// workItem is a later revision of Work Item 1, with another baseline and requirement.
func workItem(t *testing.T, requirement int64) map[string]any {
	return fixtureRecord(t, "work_item", 0, tid("wi", 1), 2, map[string]any{"state": "IMPLEMENTING", "project": named("project", tid("prj", 1)), "repository": named("repository", tid("repo", 1)),
		"delivery_baseline": exact("delivery_baseline", tid("dbl", 1), 1), "requirements": []any{exact("requirement", tid("req", 1), requirement)}})
}

// These come with a record that has an event, and need none of their own.
func TestWhatNeedsNoEvent(t *testing.T) {
	var kinds []string
	for kind, k := range recordKinds {
		if k.exempt {
			kinds = append(kinds, kind)
		}
	}
	if slices.Sort(kinds); strings.Join(kinds, " ") != "constraint design_baseline execution_envelope implementation_envelope planning_record policy verification_evidence verification_plan" {
		t.Errorf("%s", kinds)
	}
}

func TestEveryKindReadsBack(t *testing.T) {
	d, path := opened(t)
	empty := still(t, path)
	w := everyKind(t)
	must(t, d, w)
	one := still(t, path)
	rows := func(want map[[2]string]string) {
		t.Helper()
		for from, rows := range want {
			if got := short(each(t, d, from[1], from[0])); got != rows {
				t.Errorf("%s:\n%s\nwant\n%s", from[0], got, rows)
			}
		}
	}
	n := func(c string) string { return "ifnull(" + c + ", '-')" }
	remote := strings.Repeat("c", 64) + " 2048"
	held := fmt.Sprintf("%s %d %[1]s", digest(body), len(body))
	rows(map[[2]string]string{
		{"requirement", "id, revision, project_id"}:                                                                           "req1 1 prj1\nreq2 1 prj1",
		{"delivery_baseline", "id, revision, project_id, " + n("predecessor_id")}:                                             "dbl1 1 prj1 -\ndbl2 1 prj1 dbl1",
		{"delivery_baseline_member", "baseline_id, member_id, member_revision"}:                                               "dbl1 req1 1\ndbl2 req2 1\ndbl2 wi1 1",
		{"work_item", "id, revision, project_id, repository_id, delivery_baseline_id, state"}:                                 "wi1 1 prj1 repo1 dbl2 READY\nwi2 1 prj1 repo1 dbl1 PROPOSED",
		{"work_item_requirement", "work_item_id, requirement_id, requirement_revision"}:                                       "wi1 req1 1\nwi1 req2 1\nwi2 req1 1",
		{"work_item_dependency", "id, revision, work_item_id, prerequisite_id, prerequisite_revision"}:                        "dep1 1 wi1 wi2 1",
		{"work_item_blocker", "id, revision, work_item_id, state"}:                                                            "blk1 1 wi2 ACTIVE",
		{"worker_attempt", "id, revision, job_id, work_item_id, " + n("predecessor_id") + ", state, " + n("terminal_result")}: "att1 1 job7 wi1 - TERMINATED COMPLETED\natt2 1 job8 wi1 att1 DRAINING -",
		{"finding", "id, revision, project_id, subject_id, subject_revision, " + n("producing_attempt_id") + ", " + n("source_event_id") + ", proposal, treatment, " +
			n("work_item_id") + ", " + n("duplicate_of_id")}: "fnd1 1 prj1 wi1 1 att2 - CURRENT_CORRECTION AWAITING_TRIAGE wi2 -\n" +
			"fnd2 1 prj1 wi2 1 - " + tid("evt", 100) + " PLANNING_CHANGE AWAITING_AUTHORITY - -\nfnd3 1 prj1 wi1 1 att2 - FOLLOW_UP RESOLVED - fnd1",
		{"review_result", "id, revision, work_item_id, review_attempt_id, round, verdict"}:                       "rvr1 1 wi1 att2 3 CHANGES_REQUESTED",
		{"review_result_finding", "review_result_id, finding_id"}:                                                "rvr1 fnd1\nrvr1 fnd3",
		{"candidate", "id, revision, work_item_id, worker_attempt_id, verdict, evidence_id, " + n("updates_id")}: "cnd1 1 wi1 att2 ADMITTED evd1 cnd2\ncnd2 1 wi1 att2 ADMITTED evd1 -",
		{"acceptance_certificate", "id, revision, work_item_id, candidate_id, review_result_id"}:                 "crt1 1 wi1 cnd2 rvr1",
		{"incomplete_review", "id, revision, work_item_id, worker_attempt_id"}:                                   "irv1 1 wi1 att2\nirv2 1 wi1 att1",
		{"validation_target", "id, revision, project_id, state"}:                                                 "vt1 1 prj1 PENDING_VALIDATION",
		{"package_annotation", "id, revision, project_id"}:                                                       "ann1 1 prj1",
		{"review_package", "id, revision, project_id"}:                                                           "pkg1 1 prj1",
		{"phase_release", "id, revision, project_id, " + n("owner_action_id") + ", " + n("replaces_id")}:         "phr1 1 prj1 - -\nphr2 1 prj1 oac1 phr1",
		{"design_baseline", "id, revision, project_id"}:                                                          "dsb1 1 prj1",
		{"verification_evidence", "id, revision, project_id, " + n("work_item_id") + ", " + n("worker_attempt_id") + ", artifact_digest, artifact_size, " + n("inline_digest")}: "evd1 1 prj1 wi1 att2 " + remote +
			" -\nevd2 1 prj1 wi2 - " + held + "\nevd3 1 prj1 - - " + remote + " -",
		{"attention_item", "id, revision, source, urgency, condition, first_raised_at, state, " + n("owner_action_id") + ", " + n("owner_action_digest")}: "atn1 1 WORKER_RESULT BLOCKING blocker of wi 1 2026-12-29T03:04:05Z OPEN oac1 " +
			strings.Repeat("d", 64) + "\natn2 1 OBSERVATION INFORMATIONAL the night job is slow 2026-12-29T03:04:05Z CLOSED - -",
		{"attempt_report", "id, revision, report_type, worker_attempt_id, " + n("work_item_id") + ", message_digest, message_size"}: fmt.Sprintf("rpt1 1 SIZE_STATEMENT att1 wi1 %s %d\nrpt2 1 BLOCKER att2 - %s 9",
			digest(body), len(body), digest([]byte("a blocker"))),
		{"artifact_blob", "size, digest, hex(bytes)"}: fmt.Sprintf("17 %s %X\n9 %s %X", digest(body), body, digest([]byte("a blocker")), "a blocker"),
	})
	old := each(t, d, "content", "record_revision WHERE record_id = '"+tid("wi", 1)+"'")
	second := change(2,
		fixtureRecord(t, "requirement", 0, tid("req", 1), 2, nil),
		workItem(t, 2),
		fixtureRecord(t, "work_item_dependency", 0, tid("dep", 1), 2, map[string]any{"work_item": named("work_item", tid("wi", 2)), "prerequisite": exact("work_item", tid("wi", 1), 2)}),
		fixtureRecord(t, "work_item_blocker", 1, tid("blk", 1), 2, map[string]any{"work_item": named("work_item", tid("wi", 2))}),
		fixtureRecord(t, "worker_attempt", 2, tid("att", 2), 2, map[string]any{"job": named("worker_job", tid("job", 8)), "work_item": named("work_item", tid("wi", 1))}),
		fixtureRecord(t, "finding", 1, tid("fnd", 1), 2, map[string]any{"subject": exact("work_item", tid("wi", 1), 2), "producer/worker_attempt": named("worker_attempt", tid("att", 2))}),
		fixtureRecord(t, "validation_target", 3, tid("vt", 1), 2, nil), fixtureRecord(t, "package_annotation", 0, tid("ann", 1), 2, nil),
		fixtureRecord(t, "attention_item", 1, tid("atn", 1), 2, nil))
	c := &second.Command
	c.Attempt, c.Route, c.Cause, c.Target = tid("att", 1), tid("rte", 1), &Ref{Kind: "ledger_event", ID: tid("evt", 100)}, &Ref{"work_item", tid("wi", 1), 1}
	r := decode(t, must(t, d, second).Result)
	two := still(t, path)
	for _, c := range []struct {
		old, path string
		err       error
	}{{empty, one, nil}, {one, two, nil}, {empty, two, nil}, {two, one, ErrDiffers}} {
		if err := Grew(ctx, c.old, c.path); !errors.Is(err, c.err) {
			t.Errorf("what two commands wrote: %v", err)
		}
	}
	got := []any{get(r, "/provenance/worker_attempt/id"), get(r, "/provenance/route/id"), get(r, "/causation"), get(r, "/target")}
	if want := []any{c.Attempt, c.Route, named("ledger_event", tid("evt", 100)), exact("work_item", tid("wi", 1), 1)}; !bytes.Equal(canonical(t, got), canonical(t, want)) {
		t.Errorf("the second result has %v", got)
	}
	rows(map[[2]string]string{
		{"requirement", "id, revision"}:                                                                             "req1 2\nreq2 1",
		{"work_item", "id, revision, delivery_baseline_id, state"}:                                                  "wi1 2 dbl1 IMPLEMENTING\nwi2 1 dbl1 PROPOSED",
		{"work_item_requirement", "work_item_id, requirement_id, requirement_revision"}:                             "wi1 req1 2\nwi2 req1 1",
		{"work_item_dependency", "id, revision, work_item_id, prerequisite_id, prerequisite_revision"}:              "dep1 2 wi2 wi1 2",
		{"work_item_blocker", "id, revision, state"}:                                                                "blk1 2 CLEARED",
		{"worker_attempt", "id, revision, " + n("predecessor_id") + ", state, " + n("terminal_result")}:             "att1 1 - TERMINATED COMPLETED\natt2 2 - TERMINATED FAILED",
		{"finding WHERE id LIKE '%1'", "id, revision, subject_revision, proposal, treatment, " + n("work_item_id")}: "fnd1 2 2 FOLLOW_UP HELD -",
		{"validation_target", "id, revision, state"}:                                                                "vt1 2 VALIDATED",
		{"package_annotation", "id, revision"}:                                                                      "ann1 2",
		{"attention_item", "id, revision, state, " + n("owner_action_id")}:                                          "atn1 2 CLOSED -\natn2 1 CLOSED -",
	})
	asSent(t, d, w)
	asSent(t, d, second)
	if was := each(t, d, "r.content, instr(c.bytes, '"+tid("req", 2)+"') > 0", "record_revision r JOIN record_content c ON c.digest = r.content WHERE r.revision = 1 AND record_id = '"+tid("wi", 1)+"'"); was != old+" 1" {
		t.Errorf("the earlier Work Item is now %s", was)
	}
}

// TestSizesAndSubjectsReadBack saves a Work Item for each fixture of the second version, and an
// attempt on a record that is not a Work Item, which can report a blocker but state no size.
func TestSizesAndSubjectsReadBack(t *testing.T) {
	d, _ := opened(t)
	must(t, d, everyKind(t))
	target := func(revision int64) map[string]any {
		return fixtureRecord(t, "worker_attempt", 5, tid("att", 3), 1, map[string]any{"job": named("worker_job", tid("job", 9)), "subject": exact("validation_target", tid("vt", 1), revision)})
	}
	w := change(2, target(1), report(t, 1, tid("rpt", 3), 3, body))
	w.Bodies = [][]byte{body}
	base := everyKind(t).Records[14] // Work Item 2, whose references are stored
	for i, fx := range fixtures(t)["work_item.2"].Valid {
		rec := patch(t, base, "/id", tid("wi", 3+i), false).(map[string]any)
		rec["schema_version"], rec["revision"] = 2, int64(1)
		for _, name := range []string{"predicted_size", "divided_from", "validation_targets"} {
			if v := at(decode(t, fx), name); v != nil {
				rec[name] = v
			}
		}
		w.Records = append(w.Records, rec)
		w.Events = append(w.Events, Event{tid("evt", 210+i), "record.changed", 2, Ref{"work_item", tid("wi", 3+i), 1}})
	}
	must(t, d, w)
	asSent(t, d, w)
	if got := short(each(t, d, "id, ifnull(work_item_id, '-'), ifnull(subject_id, '-'), ifnull(subject_revision, '-')", "worker_attempt")); got != "att1 wi1 - -\natt2 wi1 - -\natt3 - vt1 1" {
		t.Errorf("the attempts are\n%s", got)
	}
	for role, job := range map[string]string{"implementer": "implement.slice/v1", "rebaser": "rebase.slice/v1"} {
		rec := target(1)
		rec["id"], rec["role"], rec["role_contract"], rec["job_contract"] = tid("att", 4), strings.ToUpper(role), "role."+role+"/v1", job
		if _, err := d.Write(ctx, change(3, rec)); err == nil || !strings.Contains(err.Error(), "jsonschema") {
			t.Errorf("a %s without a Work Item: %v", role, err)
		}
	}
	unknown, planned := target(2), w.Records[4]
	unknown["id"] = tid("att", 4)
	at(planned, "predicted_size/basis").(map[string]any)["planned"] = []any{named("work_item", tid("wi", 99))}
	planned["revision"] = int64(2)
	for name, c := range map[string]struct {
		rec  map[string]any
		want error
	}{
		"a size stated by an attempt without a Work Item": {report(t, 0, tid("rpt", 4), 3, body), ErrStatement},
		"a subject whose revision is not stored":          {unknown, ErrReference},
		"a planned Work Item that is not stored":          {planned, ErrReference},
	} {
		w := change(3, c.rec)
		if c.want == ErrStatement {
			w.Bodies = [][]byte{body}
		}
		if _, err := d.Write(ctx, w); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEveryKindRefuses(t *testing.T) {
	d, _ := opened(t)
	for i, rec := range everyKind(t).Records {
		if recordKinds[rec["kind"].(string)].exempt {
			continue
		}
		w := everyKind(t)
		w.Events = slices.DeleteFunc(w.Events, func(e Event) bool { return e.Subject.ID == rec["id"] })
		if _, err := d.Write(ctx, w); !errors.Is(err, ErrUnnamed) {
			t.Fatalf("record %d, a %s without an event: %v", i, rec["kind"], err)
		}
	}
	must(t, d, everyKind(t))
	before := dump(t, d.read) + each(t, d, "digest", "artifact_blob") + each(t, d, "id", "verification_evidence")
	with := func(w Write, bodies ...[]byte) Write { w.Bodies = bodies; return w }
	other := []byte("another body")
	wrong := evidence(t, tid("evd", 4), other, len(other))
	wrong["artifact"].(map[string]any)["digest"] = digest(body)
	nameless := evidence(t, tid("evd", 4), body, len(body))
	nameless["artifact"].(map[string]any)["location"] = blobs
	third := []byte("a third body")
	good := evidence(t, tid("evd", 4), other, len(other))
	second, longer, elsewhere := report(t, 0, tid("rpt", 1), 1, body), report(t, 1, tid("rpt", 3), 1, other), report(t, 0, tid("rpt", 3), 1, body)
	second["revision"], elsewhere["work_item"] = int64(2), named("work_item", tid("wi", 2))
	longer["message"].(map[string]any)["size"] = len(other) + 1
	moved := fixtureRecord(t, "worker_attempt", 1, tid("att", 1), 2, map[string]any{"work_item": named("work_item", tid("wi", 2))})
	rejected := change(2, evidence(t, tid("evd", 4), body, len(body)))
	rejected.Rejected = &Rejection{"STALE_REVISION", "d", "n"}
	for name, c := range map[string]struct {
		w    Write
		want error // nil: the schema refuses it
	}{
		"a second Delivery Baseline":    {change(2, fixtureRecord(t, "delivery_baseline", 0, tid("dbl", 1), 2, nil)), nil},
		"a second revision of a report": {with(change(2, second), body), nil},
		"a report without its message":  {change(2, report(t, 1, tid("rpt", 3), 1, other)), ErrBody},
		"a message of another size":     {with(change(2, longer), other), ErrBody},
		"a statement of another item":   {change(2, elsewhere), ErrStatement},
		"an attempt moved elsewhere":    {change(2, moved), ErrStatement},
		"a second Review Result":        {change(2, fixtureRecord(t, "review_result", 0, tid("rvr", 1), 2, nil)), nil},
		"a second revision of evidence": {change(2, fixtureRecord(t, "verification_evidence", 0, tid("evd", 1), 2, nil)), nil},
		"a command result":              {change(2, sample(t, "command_result", tid("cmd", 9), 1)), ErrKind},
		"evidence without its body":     {change(2, evidence(t, tid("evd", 4), other, len(other))), ErrBody},
		"another body":                  {with(change(2, evidence(t, tid("evd", 4), other, len(other))), []byte("something else")), ErrBody},
		"a body of another size":        {with(change(2, evidence(t, tid("evd", 4), other, len(other)+1)), other), ErrBody},
		"a stored body of another size": {change(2, evidence(t, tid("evd", 4), body, len(body)+1)), ErrBody},
		"two digests in one record":     {with(change(2, wrong), other), ErrBody},
		"a body that nothing names":     {with(change(2), other), ErrBody},
		"a second body, not named":      {with(change(2, good), other, third), ErrBody},
		"second evidence without body":  {with(change(2, good, evidence(t, tid("evd", 5), third, len(third))), other), ErrBody},
		"a body without its digest":     {change(2, nameless), ErrBody},
		"evidence with a rejection":     {rejected, ErrRejected},
	} {
		if _, err := d.Write(ctx, c.w); err == nil || c.want != nil && !errors.Is(err, c.want) || c.want == nil && !strings.Contains(err.Error(), "jsonschema") {
			t.Errorf("%s: %v", name, err)
		}
		if after := dump(t, d.read) + each(t, d, "digest", "artifact_blob") + each(t, d, "id", "verification_evidence"); after != before {
			t.Fatalf("%s left a trace", name)
		}
	}
	left := 1
	if err := (row{Ref: Ref{Kind: "worker_attempt"}}).stated(ctx, failsAt{d.write, &left}); err == nil || !strings.Contains(err.Error(), "incomplete input") {
		t.Errorf("a failed query for the statements gives %v", err)
	}
	// The save stops at a row that cannot be written, and at a link that cannot be removed.
	for _, stop := range []string{"INSERT ON main.artifact_blob", "INSERT ON main.artifact", "INSERT ON main.artifact_pin", "INSERT ON main.finding", "INSERT ON main.work_item_requirement", "DELETE ON main.work_item_requirement"} {
		if _, err := d.write.Exec("DROP TRIGGER IF EXISTS temp.stop; CREATE TEMP TRIGGER stop BEFORE " + stop + " BEGIN SELECT RAISE(ABORT, 'stopped here'); END"); err != nil {
			t.Fatal(err)
		}
		w := with(change(2, workItem(t, 1), fixtureRecord(t, "finding", 1, tid("fnd", 1), 2, nil), evidence(t, tid("evd", 4), other, len(other))), other)
		if _, err := d.Write(ctx, w); err == nil || !strings.Contains(err.Error(), "stopped here") {
			t.Errorf("%s: %v", stop, err)
		}
	}
	if _, err := d.write.Exec("DROP TRIGGER temp.stop"); err != nil {
		t.Fatal(err)
	}
	// A stored body may be named again, or handed in again, and one body may have two records.
	must(t, d, change(2, evidence(t, tid("evd", 4), body, len(body))))
	must(t, d, with(change(3, evidence(t, tid("evd", 5), other, len(other)), evidence(t, tid("evd", 6), other, len(other))), other))
	must(t, d, with(change(4, evidence(t, tid("evd", 7), body, len(body)), evidence(t, tid("evd", 8), third, len(third))), body, third))
}

// TestListsAndLinks reads every kind that has a list, and what has to do with a Work Item, an attempt and a target.
func TestListsAndLinks(t *testing.T) {
	d, _ := opened(t)
	w := everyKind(t)
	must(t, d, w)
	target := exact("validation_target", tid("vt", 1), 1)
	must(t, d, change(2, workItem(t, 1), fixtureRecord(t, "work_item", 1, tid("wi", 0), 1, map[string]any{"project": named("project", tid("prj", 1)), "repository": named("repository", tid("repo", 1)),
		"delivery_baseline": exact("delivery_baseline", tid("dbl", 1), 1), "requirements": []any{exact("requirement", tid("req", 1), 1)}}),
		fixtureRecord(t, "worker_attempt", 5, tid("att", 3), 1, map[string]any{"job": named("worker_job", tid("job", 9)), "subject": target}),
		fixtureRecord(t, "work_item_blocker", 0, tid("blk", 2), 1, map[string]any{"work_item": named("work_item", tid("wi", 2))}),
		fixtureRecord(t, "work_item_dependency", 0, tid("dep", 2), 1, map[string]any{"work_item": named("work_item", tid("wi", 0)), "prerequisite": exact("work_item", tid("wi", 1), 1)}),
		fixtureRecord(t, "finding", 7, tid("fnd", 4), 1, map[string]any{"subject": target, "producer/worker_attempt": named("worker_attempt", tid("att", 2)), "work_item": named("work_item", tid("wi", 2)), "duplicate_of": named("finding", tid("fnd", 1)), "blocks": []any{target}, "validation_targets": []any{target}}),
		fixtureRecord(t, "validation_target", 2, tid("vt", 2), 1, map[string]any{"project": named("project", tid("prj", 1)), "blockers": []any{named("finding", tid("fnd", 3)), named("finding", tid("fnd", 1))}}),
		fixtureRecord(t, "work_item_blocker", 1, tid("blk", 3), 1, map[string]any{"work_item": named("work_item", tid("wi", 2))})))
	path := filepath.Join(t.TempDir(), "copy")
	if err := d.Copy(ctx, path); err != nil {
		t.Fatal(err)
	}
	v, err := OpenView(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Discard()
	name := func(b []byte) string {
		r := decode(t, b)
		return fmt.Sprint(" ", get(r, "/id"), "@", get(r, "/revision"))
	}
	if b, found, err := v.Candidate(ctx, tid("att", 2)); err != nil || !found || short(name(b)) != " cnd2@1" { // the other is an update of it
		t.Errorf("%s %v %v", b, found, err)
	}
	for _, c := range []struct {
		kind, state, after string
		limit              int
		want               string
	}{
		{"work_item", "", "", 9, " wi0@1 wi2@1 wi1@2"}, // the last one new is first, though wi1 has changed since
		{"work_item", "", "", 2, " wi0@1 wi2@1"},
		{"work_item", "", tid("wi", 0), 9, " wi2@1 wi1@2"},
		{"work_item", "", tid("wi", 2), 9, " wi1@2"},
		{"work_item", "", tid("wi", 1), 9, ""}, // it was new before the others, and changed after them
		{"work_item", "PROPOSED", "", 9, " wi0@1 wi2@1"},
		{"work_item", "READY", "", 9, ""}, // an earlier revision was
		{"work_item", "", "", -1, ""},
		{"worker_attempt", "", "", 9, " att3@1 att2@1 att1@1"},
		{"attention_item", "OPEN", "", 9, " atn1@1"},
		{"validation_target", "", "", 9, " vt2@1 vt1@1"},
	} {
		list, err := v.List(ctx, c.kind, c.state, c.after, c.limit)
		got := ""
		for _, b := range list {
			got += name(b)
		}
		if got = short(got); err != nil || got != c.want {
			t.Errorf("%+v: %s %v", c, got, err)
		}
	}
	all := []string{"blocker", "prerequisite", "attempt", "finding", "evidence", "earlier"}
	for _, c := range []struct {
		relations, ids []string
		limit          int
		want           string
	}{
		{all, []string{tid("wi", 1)}, 9, "wi1 attempt/2: att1@1 att2@1; wi1 blocker/1: fnd1@1; wi1 earlier/1: wi1@1; wi1 evidence/1: evd1@1; wi1 finding/1: fnd1@1; wi1 prerequisite/1: wi2@1; "},
		{all, []string{tid("wi", 2)}, 1, "wi2 blocker/2: blk2@1; wi2 evidence/1: evd2@1; wi2 finding/2: fnd1@1; "},
		{all, []string{tid("wi", 0)}, 9, "wi0 prerequisite/1: wi1@2; "}, // as it is now, and not as it was named
		{all, []string{tid("att", 2)}, 9, "att2 evidence/1: evd1@1; "},
		{all, []string{tid("vt", 1)}, 9, "vt1 attempt/1: att3@1; vt1 blocker/1: fnd1@1; vt1 finding/1: fnd1@1; "}, // not fnd4, which says so too and is resolved
		{all, []string{tid("vt", 2)}, 9, "vt2 blocker/2: fnd1@1 fnd3@1; "},                                        // it names them itself, a resolved one too
		{all[:1], []string{tid("wi", 1), tid("wi", 2)}, 9, "wi1 blocker/1: fnd1@1; wi2 blocker/2: blk2@1 blk1@1; "},
		{all, nil, 9, ""},
	} {
		links, err := v.Links(ctx, c.relations, c.ids, c.limit)
		got, last := "", ""
		for _, l := range links {
			if head := fmt.Sprintf("%s %s/%d:", l.Of, l.Relation, l.Total); head != last {
				got, last = got+strings.Repeat("; ", min(len(got), 1))+head, head
			}
			got += name(l.Record)
		}
		if got = short(got + strings.Repeat("; ", min(len(got), 1))); err != nil || got != c.want {
			t.Errorf("%s of %s: %s %v\nwant %s", c.relations, c.ids, got, err, c.want)
		}
	}
}

// oddCommits names each Git object of a schema that Commits doesn't list: one that is no commit, base or tree, or has no
// repository beside it or at the record's top, and no Work Item there. A tree is part of its commit.
func oddCommits(schema []byte) (odd []string) {
	var top map[string]any
	if err := json.Unmarshal(schema, &top); err != nil {
		return []string{err.Error()}
	}
	needs := func(o map[string]any, name string) bool {
		l, _ := o["required"].([]any)
		return slices.Contains(l, any(name))
	}
	asks := func(name string) bool { // the record names its Work Item whenever it has this member
		with, _ := top["dependentRequired"].(map[string]any)
		l, _ := with[name].([]any)
		return slices.Contains(l, any("work_item"))
	}
	has := func(o map[string]any) bool { return needs(o, "repository") }
	var walk func(name string, v any, repository bool)
	walk = func(name string, v any, repository bool) {
		l, _ := v.([]any)
		for _, v := range l {
			walk(name, v, repository)
		}
		o, _ := v.(map[string]any)
		if ref, _ := o["$ref"].(string); strings.HasSuffix(ref, "/git_object") && (!repository || !slices.Contains([]string{"commit", "base", "tree"}, name)) {
			odd = append(odd, name)
		}
		for name, v := range o {
			walk(name, v, has(top) || needs(top, "work_item") || asks(name) || name == "properties" && has(o) || name != "properties" && repository)
		}
	}
	walk("", top, false)
	return odd
}

func TestEveryCommitIsListed(t *testing.T) {
	files, _ := filepath.Glob("schemas/*.json")
	objects := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if odd := oddCommits(b); err != nil || len(odd) != 0 {
			t.Errorf("%s: %q, %v", f, odd, err)
		}
		objects += strings.Count(string(b), "/git_object\"")
	}
	if objects == 0 {
		t.Error("no schema names a Git object")
	}
	const object = `{"$ref": "urn:prifly:schema:common:1#/$defs/git_object"}`
	for schema, want := range map[string]string{
		`{"required": ["repository"], "properties": {"head": ` + object + `}}`:                                                                     "[head]",
		`{"required": ["repository"], "properties": {"commit": {"type": "array", "items": ` + object + `}}}`:                                       "[items]",
		`{"properties": {"repository": {}, "commit": ` + object + `}}`:                                                                             "[commit]",
		`{"properties": {"a": {"required": ["repository"], "properties": {"repository": {}}}, "b": {"properties": {"base": ` + object + `}}}}`:     "[base]",
		`{"required": ["repository"], "properties": {"a": {"items": {"properties": {"commit": ` + object + `}}}}}`:                                 "[]",
		`{"required": ["work_item"], "properties": {"base": ` + object + `}}`:                                                                      "[]",
		`{"dependentRequired": {"base": ["work_item"]}, "properties": {"base": ` + object + `}}`:                                                   "[]",
		`{"dependentRequired": {"base": ["work_item"]}, "properties": {"commit": ` + object + `}}`:                                                 "[commit]",
		`{"properties": {"work_item": {}, "base": ` + object + `}}`:                                                                                "[base]",
		`{"properties": {"a": {"items": {"required": ["repository", "tree"], "properties": {"commit": ` + object + `, "tree": ` + object + `}}}}}`: "[]",
	} {
		if odd := oddCommits([]byte(schema)); fmt.Sprint(odd) != want {
			t.Errorf("%s: %q, want %s", schema, odd, want)
		}
	}
	d, _ := opened(t)
	must(t, d, everyKind(t))
	item := workItem(t, 2)
	size := fixtureRecord(t, "work_item.2", 0, tid("wi", 1), 2, nil)["predicted_size"]
	item["schema_version"], item["predicted_size"] = 2, size
	item["repository"] = named("repository", tid("repo", 2)) // what names revision 1 stays in the first repository
	run := fixtureRecord(t, "validation_run", 1, tid("vrn", 1), 1, map[string]any{"targets": []any{exact("validation_target", tid("vt", 1), 1)}})
	run["version_set"].([]any)[1].(map[string]any)["repository"] = item["repository"]
	must(t, d, change(2, item, run, fixtureRecord(t, "worker_attempt", 0, tid("att", 2), 2, nil), fixtureRecord(t, "worker_attempt", 0, tid("att", 3), 1, nil), fixtureRecord(t, "requirement", 0, tid("req", 1), 2, nil), fixtureRecord(t, "repository", 0, tid("repo", 2), 1, nil),
		fixtureRecord(t, "candidate", 0, tid("cnd", 3), 1, map[string]any{"work_item": exact("work_item", tid("wi", 1), 2), "attempt": named("worker_attempt", tid("att", 1))}),
		fixtureRecord(t, "candidate", 0, tid("cnd", 4), 1, map[string]any{"work_item": exact("work_item", tid("wi", 1), 1), "attempt": named("worker_attempt", tid("att", 3)), "base": strings.Repeat("7", 40), "commit": strings.Repeat("8", 40)}))) // no longer the newest
	if err := d.Now(ctx, func(v *View) error {
		for seq, want := range []string{"", "540 a40 a40 b64 e40 f40", "540 740 840 a40 a40 b64 e40 f40 a40+ a40+ b40+ b64+ c40+ e40+"} {
			got, err := v.Commits(ctx, int64(seq))
			names := make([]string, len(got))
			for i, c := range got {
				if names[i] = fmt.Sprintf("%c%d", c.Name[0], len(c.Name)); c.Repository == tid("repo", 2) {
					names[i] += "+"
				} else if c.Repository != tid("repo", 1) {
					t.Errorf("%+v", c)
				}
			}
			if strings.Join(names, " ") != want || err != nil {
				t.Errorf("up to %d: %v, %v", seq, got, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
