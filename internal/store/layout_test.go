package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// id is the typed ID with prefix p whose 128-bit value is n.
func id(p string, n int) string { return fmt.Sprintf("%s_%032x", p, n) }

var kinds = map[string]string{
	"prj": "project", "repo": "repository", "dbl": "delivery_baseline", "req": "requirement",
	"wi": "work_item", "dep": "work_item_dependency", "blk": "work_item_blocker", "att": "worker_attempt",
	"fnd": "finding", "rvr": "review_result", "vt": "validation_target", "ann": "package_annotation",
	"evd": "verification_evidence", "cmd": "command_result", "evt": "ledger_event", "atb": "attempt_binding", "lch": "attempt_launch",
	"atn": "attention_item", "rpt": "attempt_report", "stg": "storage_grant", "rrm": "recovery_root", "plr": "planning_record", "pol": "policy",
	"pkg": "review_package", "phr": "phase_release", "dsb": "design_baseline", "cst": "constraint", "vpl": "verification_plan", "ien": "implementation_envelope", "xen": "execution_envelope",
	"pob": "provider_obligation", "vrn": "validation_run", "wct": "worker_container", "cnd": "candidate", "crt": "acceptance_certificate", "irv": "incomplete_review", "oac": "owner_action", "cve": "conversation_entry",
}

func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// revision writes one revision of record rid in transaction sequence seq.
func revision(rid string, rev, seq int) string {
	p := rid[:strings.LastIndex(rid, "_")]
	body := fmt.Sprintf(`{"kind":%q,"id":%q,"revision":%d}`, kinds[p], rid, rev)
	return fmt.Sprintf("INSERT INTO record_content VALUES ('%s', '%s', 1, CAST('%s' AS BLOB));\n"+
		"INSERT INTO record_revision VALUES ('%s', %d, '%s', '%s', %d);\n",
		digest([]byte(body)), kinds[p], body, rid, rev, kinds[p], digest([]byte(body)), seq)
}

var blob = []byte("padding")

// baseData is one committed command that writes one record of every family.
func baseData() string {
	var b strings.Builder
	for p := range kinds {
		if !slices.Contains(late, p) {
			b.WriteString(revision(id(p, 1), 1, 1))
		}
	}
	b.WriteString(revision(id("wi", 2), 1, 1))
	b.WriteString("INSERT INTO factory_identity VALUES (1, '" + id("fac", 1) + "');")
	fmt.Fprintf(&b, `
INSERT INTO command_result VALUES ('%[1]s', 1, 'import', 1, 'RELEASED');
INSERT INTO application_transaction VALUES (1, '%[1]s');
INSERT INTO project VALUES ('%[2]s', 1);
INSERT INTO repository VALUES ('%[3]s', 1, '%[2]s');
INSERT INTO delivery_baseline VALUES ('%[4]s', 1, '%[2]s', NULL);
INSERT INTO requirement VALUES ('%[5]s', 1, '%[2]s');
INSERT INTO delivery_baseline_member VALUES ('%[4]s', '%[5]s', 1);
INSERT INTO work_item VALUES ('%[6]s', 1, '%[2]s', '%[3]s', '%[4]s', 'READY');
INSERT INTO work_item VALUES ('%[7]s', 1, '%[2]s', '%[3]s', '%[4]s', 'INTEGRATED');
INSERT INTO work_item_requirement VALUES ('%[6]s', '%[5]s', 1);
INSERT INTO work_item_dependency VALUES ('%[8]s', 1, '%[6]s', '%[7]s', 1);
INSERT INTO work_item_blocker VALUES ('%[9]s', 1, '%[6]s', 'ACTIVE');
INSERT INTO worker_attempt (id, revision, job_id, work_item_id, predecessor_id, state, terminal_result) VALUES ('%[10]s', 1, '%[11]s', '%[6]s', NULL, 'TERMINATED', 'COMPLETED');
INSERT INTO review_result VALUES ('%[12]s', 1, '%[6]s', '%[10]s', 1, 'CHANGES_REQUESTED');
INSERT INTO attempt_binding VALUES ('%[21]s', 1, '%[10]s', NULL, NULL, NULL);
INSERT INTO ledger_event VALUES ('%[13]s', 1, 1, 0, 'work_item.created', 1, '%[6]s', 1, 'factory', '%[1]s');
INSERT INTO finding VALUES ('%[14]s', 1, '%[2]s', '%[6]s', 1, '%[10]s', NULL, 'FOLLOW_UP', 'AWAITING_TRIAGE', '%[6]s', NULL);
INSERT INTO review_result_finding VALUES ('%[12]s', '%[14]s');
INSERT INTO validation_target VALUES ('%[15]s', 1, '%[2]s', 'PENDING_VALIDATION');
INSERT INTO package_annotation VALUES ('%[16]s', 1, '%[2]s');
INSERT INTO artifact_blob VALUES ('%[17]s', %[18]d, CAST('%[19]s' AS BLOB));
INSERT INTO verification_evidence VALUES ('%[20]s', 1, '%[2]s', '%[6]s', '%[10]s', '%[17]s', %[18]d, '%[17]s');
INSERT INTO attention_item VALUES ('%[23]s', 1, 'OWNER_GATE', 'BLOCKING', 'c', '2026-12-29T00:00:00Z', 'OPEN', '%[24]s', '%[17]s');
INSERT INTO attempt_report VALUES ('%[25]s', 1, 'SIZE_STATEMENT', '%[10]s', '%[6]s', '%[17]s', %[18]d);
INSERT INTO storage_grant VALUES ('%[26]s', 1, 10, NULL, NULL);
INSERT INTO publication_receipt VALUES ('%[27]s', 1, 1, '{}', 1);
INSERT INTO publication_audit VALUES ('2026-01-02T03:04:05Z', 1, '%[17]s', '2026-01-02T03:04:04Z', 1);
INSERT INTO artifact VALUES ('r2:a', '%[17]s', 1, 1);
INSERT INTO artifact_pin VALUES ('%[20]s', 1, 'r2:a');
INSERT INTO record_name VALUES ('a file', 1, '%[17]s', '%[2]s', 1);
INSERT INTO attempt_launch VALUES ('%[22]s', 1, '%[10]s', 'CLAIMED', 1, NULL);
`, id("cmd", 1), id("prj", 1), id("repo", 1), id("dbl", 1), id("req", 1), id("wi", 1), id("wi", 2),
		id("dep", 1), id("blk", 1), id("att", 1), id("job", 1), id("rvr", 1), id("evt", 1), id("fnd", 1),
		id("vt", 1), id("ann", 1), digest(blob), len(blob), blob, id("evd", 1), id("atb", 1), id("lch", 1), id("atn", 1), id("oac", 1), id("rpt", 1), id("stg", 1), id("upd", 1))
	for _, p := range []string{"plr", "pol", "pkg", "phr", "dsb"} {
		fmt.Fprintf(&b, "INSERT INTO %s (id, revision, project_id) VALUES ('%s', 1, '%s');\n", kinds[p], id(p, 1), id("prj", 1))
	}
	return b.String()
}

// late are the kinds that came after the attempt-end migration, whose test saves baseData before it.
var late = []string{"cst", "ien", "xen", "vpl", "oac", "pob", "vrn", "wct", "cnd", "crt", "irv", "rrm", "cve"}

// entry is step n of Work Item item's exchange, about an existing record of a kind, after another step or 0.
func entry(n, item int, source string, after int) string {
	before := "NULL"
	if after > 0 {
		before = "'" + id("cve", after) + "'"
	}
	return revision(id("cve", n), 1, 1) + fmt.Sprintf("INSERT INTO conversation_entry VALUES ('%s', 1, '%s', '%s', 1, %s);", id("cve", n), id("wi", item), id(source, 1), before)
}

// lateData is a record of each late kind, beside baseData.
func lateData() string {
	s := ""
	for i, table := range []string{"plan_constraint", "implementation_envelope", "execution_envelope", "verification_plan", "owner_action"} {
		s += revision(id(late[i], 1), 1, 1) + fmt.Sprintf("INSERT INTO %s VALUES ('%s', 1, '%s'%s);\n", table, id(late[i], 1), id("prj", 1), map[bool]string{true: ", '" + id("wi", 1) + "'"}[i == 3])
	}
	s += revision(id("pob", 1), 1, 1) + "INSERT INTO provider_obligation VALUES ('" + id("pob", 1) + "', 1, 'a', 'PREPARED');\n"
	s += revision(id("vrn", 1), 1, 1) + "INSERT INTO validation_run VALUES ('" + id("vrn", 1) + "', 1, '" + id("prj", 1) + "', 'QUEUED');\n"
	s += revision(id("cnd", 1), 1, 1) + fmt.Sprintf("INSERT INTO candidate VALUES ('%s', 1, '%s', '%s', 'INCOMPLETE', NULL, NULL);\n", id("cnd", 1), id("wi", 1), id("att", 1))
	s += revision(id("crt", 1), 1, 1) + fmt.Sprintf("INSERT INTO acceptance_certificate VALUES ('%s', 1, '%s', '%s', '%s');\n", id("crt", 1), id("wi", 1), id("cnd", 1), id("rvr", 1))
	s += revision(id("irv", 1), 1, 1) + fmt.Sprintf("INSERT INTO incomplete_review VALUES ('%s', 1, '%s', '%s');\n", id("irv", 1), id("wi", 1), id("att", 1))
	s += entry(1, 1, "rvr", 0) + "\n"
	s += "INSERT INTO validation_run_target VALUES ('" + id("vrn", 1) + "', '" + id("vt", 1) + "', 1);\n"
	return s + revision(id("wct", 1), 1, 1) + "INSERT INTO worker_container VALUES ('" + id("wct", 1) + "', 1, '" + id("att", 1) + "', 'CREATE_ARMED', NULL);\n" +
		revision(id("rrm", 1), 1, 1) + "INSERT INTO recovery_root VALUES ('" + id("rrm", 1) + "', 1, 'l', 1, 1, '" + digest(nil) + "');\n"
}

func layoutDB(t *testing.T) *sql.DB {
	t.Helper()
	db := openDB(t)
	if _, err := ApplyDisposable(context.Background(), db, lineage(t), "v-test", fixedNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("BEGIN; " + baseData() + lateData() + " COMMIT;"); err != nil {
		t.Fatalf("the valid base data is refused: %v", err)
	}
	return db
}

// commit runs stmt in its own transaction and reports whether it committed.
func commit(db *sql.DB, stmt string) error {
	if _, err := db.Exec("BEGIN"); err != nil {
		return err
	}
	if _, err := db.Exec(stmt); err != nil {
		db.Exec("ROLLBACK")
		return err
	}
	if _, err := db.Exec("COMMIT"); err != nil {
		db.Exec("ROLLBACK")
		return err
	}
	return nil
}

// TestLayoutAcceptsLaterRevisions is the positive control for the adverse cases: a new
// revision of a mutable record and a second command with its own event commit.
func TestLayoutAcceptsLaterRevisions(t *testing.T) {
	db := layoutDB(t)
	stmt := revision(id("cmd", 2), 1, 2) + revision(id("evt", 2), 1, 2) + revision(id("wi", 1), 2, 2) +
		fmt.Sprintf(`INSERT INTO command_result VALUES ('%[1]s', 1, 'work_item.update', 1, 'RELEASED');
INSERT INTO application_transaction VALUES (2, '%[1]s');
UPDATE work_item SET revision = 2, state = 'IMPLEMENTING' WHERE id = '%[2]s';
INSERT INTO ledger_event VALUES ('%[3]s', 1, 2, 0, 'work_item.updated', 1, '%[2]s', 2, 'factory', '%[1]s');`,
			id("cmd", 2), id("wi", 1), id("evt", 2))
	if err := commit(db, stmt); err != nil {
		t.Fatal(err)
	}
}

// TestLayoutRefuses has one case per constraint of the migration: each changes the valid
// base data in exactly one way that the constraint forbids.
func TestLayoutRefuses(t *testing.T) {
	db := layoutDB(t)
	wi, prj, att, cmd := id("wi", 1), id("prj", 1), id("att", 1), id("cmd", 1)
	none := id("wi", 99)
	sm := "INSERT INTO schema_migration VALUES ('%s', '%s', '%s', '%s', '%s')"
	okSum := strings.Repeat("a", 64)
	cases := map[string]string{
		"migration ID without timestamp":  fmt.Sprintf(sm, "2026_x", okSum, "2026-12-13T00:00:00Z", "v", "empty"),
		"migration checksum upper case":   fmt.Sprintf(sm, "20270101000000000000_x", strings.Repeat("A", 64), "2026-12-13T00:00:00Z", "v", "empty"),
		"migration checksum short":        fmt.Sprintf(sm, "20270101000000000000_x", okSum[:63], "2026-12-13T00:00:00Z", "v", "empty"),
		"migration time not UTC":          fmt.Sprintf(sm, "20270101000000000000_x", okSum, "2026-12-13T00:00:00+01:00", "v", "empty"),
		"migration Factory version empty": fmt.Sprintf(sm, "20270101000000000000_x", okSum, "2026-12-13T00:00:00Z", "", "empty"),
		"migration baseline empty":        fmt.Sprintf(sm, "20270101000000000000_x", okSum, "2026-12-13T00:00:00Z", "v", ""),

		"second Factory":            fmt.Sprintf("INSERT INTO factory_identity VALUES (2, '%s')", id("fac", 2)),
		"Factory of another prefix": fmt.Sprintf("UPDATE factory_identity SET id = '%s'", prj),
		"Factory ID short":          fmt.Sprintf("UPDATE factory_identity SET id = '%s'", id("fac", 1)[:35]),
		"Factory ID upper-case hex": fmt.Sprintf("UPDATE factory_identity SET id = 'fac_%032X'", 0xabc),

		"content digest upper case": fmt.Sprintf("INSERT INTO record_content VALUES ('%s', 'project', 1, x'00')", strings.Repeat("A", 64)),
		"content digest short":      fmt.Sprintf("INSERT INTO record_content VALUES ('%s', 'project', 1, x'00')", okSum[:63]),
		"content schema version 0":  fmt.Sprintf("INSERT INTO record_content VALUES ('%s', 'project', 0, x'00')", okSum),

		"revision of an unknown prefix":  fmt.Sprintf("INSERT INTO record_revision SELECT 'zzz_%032x', 1, kind, content, 1 FROM record_revision WHERE record_id = '%s'", 1, prj),
		"revision ID without underscore": fmt.Sprintf("INSERT INTO record_revision SELECT 'prjx%032x', 1, kind, content, 1 FROM record_revision WHERE record_id = '%s'", 1, prj),
		"revision ID upper-case hex":     fmt.Sprintf("INSERT INTO record_revision SELECT 'prj_%032X', 1, kind, content, 1 FROM record_revision WHERE record_id = '%s'", 0xabc, prj),
		"revision content of other kind": fmt.Sprintf("UPDATE record_revision SET content = (SELECT content FROM record_revision WHERE record_id = '%s') WHERE record_id = '%s'", wi, prj),
		"revision content missing":       fmt.Sprintf("UPDATE record_revision SET content = '%s' WHERE record_id = '%s'", okSum, prj),
		"revision sequence missing":      fmt.Sprintf("UPDATE record_revision SET application_sequence = 9 WHERE record_id = '%s'", prj),
		"second revision of a baseline":  "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'delivery_baseline'",
		"second revision of a review":    "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'review_result'",
		"second revision of evidence":    "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'verification_evidence'",
		"second revision of an event":    "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'ledger_event'",

		"command type empty":          "UPDATE command_result SET command_type = ''",
		"command type version 0":      "UPDATE command_result SET command_type_version = 0",
		"command disposition unknown": "UPDATE command_result SET disposition = 'DONE'",
		"command revision missing":    "UPDATE command_result SET revision = 2",

		"transaction command missing":    fmt.Sprintf("INSERT INTO application_transaction VALUES (2, '%s')", id("cmd", 9)),
		"transaction command used twice": fmt.Sprintf("INSERT INTO application_transaction VALUES (2, '%s')", cmd),

		"event sequence missing":         "UPDATE ledger_event SET application_sequence = 9",
		"event index negative":           "UPDATE ledger_event SET event_index = -1",
		"event position used twice":      fmt.Sprintf("INSERT INTO ledger_event SELECT '%s', 1, application_sequence, event_index, event_type, 1, subject_id, subject_revision, actor, causation_id FROM ledger_event", id("evt", 2)) + ";" + revision(id("evt", 2), 1, 1),
		"event type empty":               "UPDATE ledger_event SET event_type = ''",
		"event type version 0":           "UPDATE ledger_event SET event_type_version = 0",
		"event subject revision unknown": "UPDATE ledger_event SET subject_revision = 9",
		"event actor empty":              "UPDATE ledger_event SET actor = ''",
		"event causation missing":        fmt.Sprintf("UPDATE ledger_event SET causation_id = '%s'", id("cmd", 9)),
		"event revision row missing":     fmt.Sprintf("DELETE FROM record_revision WHERE record_id = '%s'", id("evt", 1)),

		"project revision missing":         "UPDATE project SET revision = 2",
		"repository project missing":       fmt.Sprintf("UPDATE repository SET project_id = '%s'", id("prj", 9)),
		"repository revision missing":      "UPDATE repository SET revision = 2",
		"baseline project missing":         fmt.Sprintf("UPDATE delivery_baseline SET project_id = '%s'", id("prj", 9)),
		"baseline predecessor missing":     fmt.Sprintf("UPDATE delivery_baseline SET predecessor_id = '%s'", id("dbl", 9)),
		"baseline member baseline missing": fmt.Sprintf("UPDATE delivery_baseline_member SET baseline_id = '%s'", id("dbl", 9)),
		"baseline member revision unknown": "UPDATE delivery_baseline_member SET member_revision = 2",
		"requirement project missing":      fmt.Sprintf("UPDATE requirement SET project_id = '%s'", id("prj", 9)),
		"requirement revision missing":     "UPDATE requirement SET revision = 2",

		"work item state unknown":            fmt.Sprintf("UPDATE work_item SET state = 'BLOCKED' WHERE id = '%s'", wi),
		"work item project missing":          fmt.Sprintf("UPDATE work_item SET project_id = '%s' WHERE id = '%s'", id("prj", 9), wi),
		"work item repository missing":       fmt.Sprintf("UPDATE work_item SET repository_id = '%s' WHERE id = '%s'", id("repo", 9), wi),
		"work item baseline missing":         fmt.Sprintf("UPDATE work_item SET delivery_baseline_id = '%s' WHERE id = '%s'", id("dbl", 9), wi),
		"work item revision missing":         fmt.Sprintf("UPDATE work_item SET revision = 2 WHERE id = '%s'", wi),
		"trace work item missing":            fmt.Sprintf("UPDATE work_item_requirement SET work_item_id = '%s'", none),
		"trace requirement revision unknown": "UPDATE work_item_requirement SET requirement_revision = 2",
		"dependency work item missing":       fmt.Sprintf("UPDATE work_item_dependency SET work_item_id = '%s'", none),
		"dependency prerequisite unknown":    "UPDATE work_item_dependency SET prerequisite_revision = 2",
		"dependency revision missing":        "UPDATE work_item_dependency SET revision = 2",
		"blocker state unknown":              "UPDATE work_item_blocker SET state = 'OPEN'",
		"blocker work item missing":          fmt.Sprintf("UPDATE work_item_blocker SET work_item_id = '%s'", none),
		"blocker revision missing":           "UPDATE work_item_blocker SET revision = 2",

		"attempt job ID malformed":        fmt.Sprintf("UPDATE worker_attempt SET job_id = '%s'", id("jox", 1)),
		"attempt work item missing":       fmt.Sprintf("UPDATE worker_attempt SET work_item_id = '%s'", none),
		"attempt predecessor missing":     fmt.Sprintf("UPDATE worker_attempt SET predecessor_id = '%s'", id("att", 9)),
		"attempt state unknown":           "UPDATE worker_attempt SET state = 'DONE', terminal_result = NULL",
		"attempt terminal result unknown": "UPDATE worker_attempt SET terminal_result = 'SUCCEEDED'",
		"attempt result before terminal":  "UPDATE worker_attempt SET state = 'DRAINING'",
		"attempt revision missing":        "UPDATE worker_attempt SET revision = 2",
		"attempt with item and subject":   fmt.Sprintf("UPDATE worker_attempt SET subject_id = '%s', subject_revision = 1", id("vt", 1)),
		"attempt with neither":            "UPDATE worker_attempt SET work_item_id = NULL",
		"attempt subject not exact":       fmt.Sprintf("UPDATE worker_attempt SET work_item_id = NULL, subject_id = '%s'", id("vt", 1)),
		"attempt revision of nothing":     "UPDATE worker_attempt SET subject_revision = 1",
		"attempt subject unknown":         fmt.Sprintf("UPDATE worker_attempt SET work_item_id = NULL, subject_id = '%s', subject_revision = 9", id("vt", 1)),

		"review work item missing":       fmt.Sprintf("UPDATE review_result SET work_item_id = '%s'", none),
		"review attempt missing":         fmt.Sprintf("UPDATE review_result SET review_attempt_id = '%s'", id("att", 9)),
		"review round 0":                 "UPDATE review_result SET round = 0",
		"review verdict unknown":         "UPDATE review_result SET verdict = 'REJECTED'",
		"review finding review missing":  fmt.Sprintf("UPDATE review_result_finding SET review_result_id = '%s'", id("rvr", 9)),
		"review finding finding missing": fmt.Sprintf("UPDATE review_result_finding SET finding_id = '%s'", id("fnd", 9)),

		"finding project missing":      fmt.Sprintf("UPDATE finding SET project_id = '%s'", id("prj", 9)),
		"finding subject unknown":      "UPDATE finding SET subject_revision = 9",
		"finding attempt missing":      fmt.Sprintf("UPDATE finding SET producing_attempt_id = '%s'", id("att", 9)),
		"finding source event missing": fmt.Sprintf("UPDATE finding SET producing_attempt_id = NULL, source_event_id = '%s'", id("evt", 9)),
		"finding with two producers":   fmt.Sprintf("UPDATE finding SET source_event_id = '%s'", id("evt", 1)),
		"finding with no producer":     "UPDATE finding SET producing_attempt_id = NULL",
		"finding proposal unknown":     "UPDATE finding SET proposal = 'FIX'",
		"finding treatment unknown":    "UPDATE finding SET treatment = 'OPEN'",
		"finding work item missing":    fmt.Sprintf("UPDATE finding SET work_item_id = '%s'", none),
		"finding duplicate missing":    fmt.Sprintf("UPDATE finding SET duplicate_of_id = '%s'", id("fnd", 9)),
		"finding revision missing":     "UPDATE finding SET revision = 2",

		"target state unknown":        "UPDATE validation_target SET state = 'PASSED'",
		"target project missing":      fmt.Sprintf("UPDATE validation_target SET project_id = '%s'", id("prj", 9)),
		"target revision missing":     "UPDATE validation_target SET revision = 2",
		"annotation project missing":  fmt.Sprintf("UPDATE package_annotation SET project_id = '%s'", id("prj", 9)),
		"annotation revision missing": "UPDATE package_annotation SET revision = 2",
		"policy project missing":      fmt.Sprintf("UPDATE policy SET project_id = '%s'", id("prj", 9)),
		"policy revision missing":     "UPDATE policy SET revision = 2",
		"plan project missing":        fmt.Sprintf("UPDATE planning_record SET project_id = '%s'", id("prj", 9)),
		"plan revision missing":       "UPDATE planning_record SET revision = 2",
		"package project missing":     fmt.Sprintf("UPDATE review_package SET project_id = '%s'", id("prj", 9)),
		"package revision missing":    "UPDATE review_package SET revision = 2",
		"release project missing":     fmt.Sprintf("UPDATE phase_release SET project_id = '%s'", id("prj", 9)),
		"release revision missing":    "UPDATE phase_release SET revision = 2",
		"design project missing":      fmt.Sprintf("UPDATE design_baseline SET project_id = '%s'", id("prj", 9)),
		"design revision missing":     "UPDATE design_baseline SET revision = 2",

		"constraint project missing":     fmt.Sprintf("UPDATE plan_constraint SET project_id = '%s'", id("prj", 9)),
		"constraint revision missing":    "UPDATE plan_constraint SET revision = 2",
		"verification project missing":   fmt.Sprintf("UPDATE verification_plan SET project_id = '%s'", id("prj", 9)),
		"verification revision missing":  "UPDATE verification_plan SET revision = 2",
		"changes project missing":        fmt.Sprintf("UPDATE implementation_envelope SET project_id = '%s'", id("prj", 9)),
		"changes revision missing":       "UPDATE implementation_envelope SET revision = 2",
		"bounds project missing":         fmt.Sprintf("UPDATE execution_envelope SET project_id = '%s'", id("prj", 9)),
		"bounds revision missing":        "UPDATE execution_envelope SET revision = 2",
		"verification of no item":        fmt.Sprintf("UPDATE verification_plan SET work_item_id = '%s'", id("wi", 9)),
		"second verification of an item": revision(id("vpl", 2), 1, 1) + fmt.Sprintf("INSERT INTO verification_plan SELECT '%s', 1, project_id, work_item_id FROM verification_plan", id("vpl", 2)),

		"name empty":            "UPDATE record_name SET name = ''",
		"name revision 0":       "UPDATE record_name SET revision = 0",
		"name of no record":     "UPDATE record_name SET record_id = 'x'",
		"name sequence missing": "UPDATE record_name SET application_sequence = 9",

		"attention source unknown":           "UPDATE attention_item SET source = 'RUMOUR'",
		"attention urgency unknown":          "UPDATE attention_item SET urgency = 'URGENT'",
		"attention condition empty":          "UPDATE attention_item SET condition = ''",
		"attention time without a zone":      "UPDATE attention_item SET first_raised_at = '2026-12-29T00:00:00'",
		"attention state unknown":            "UPDATE attention_item SET state = 'DONE'",
		"attention action of another kind":   fmt.Sprintf("UPDATE attention_item SET owner_action_id = '%s'", id("act", 1)),
		"attention action short":             "UPDATE attention_item SET owner_action_id = substr(owner_action_id, 1, 35)",
		"attention action upper-case hex":    fmt.Sprintf("UPDATE attention_item SET owner_action_id = 'oac_%032X'", 0xabc),
		"attention action digest short":      "UPDATE attention_item SET owner_action_digest = substr(owner_action_digest, 2)",
		"attention action digest upper case": "UPDATE attention_item SET owner_action_digest = upper(owner_action_digest)",
		"attention action without a digest":  "UPDATE attention_item SET owner_action_digest = NULL",
		"attention digest without an action": "UPDATE attention_item SET owner_action_id = NULL",
		"attention revision missing":         "UPDATE attention_item SET revision = 2",
		"report type unknown":                "UPDATE attempt_report SET report_type = 'PROGRESS', work_item_id = NULL",
		"report attempt missing":             fmt.Sprintf("UPDATE attempt_report SET worker_attempt_id = '%s'", id("att", 9)),
		"report work item missing":           fmt.Sprintf("UPDATE attempt_report SET work_item_id = '%s'", none),
		"report size without a work item":    "UPDATE attempt_report SET work_item_id = NULL",
		"report blocker with a work item":    "UPDATE attempt_report SET report_type = 'BLOCKER'",
		"report message missing":             "UPDATE attempt_report SET message_size = 9",
		"report revision missing":            "UPDATE attempt_report SET revision = 2",
		"second revision of a release":       "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'phase_release'",
		"second revision of a design":        "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'design_baseline'",
		"second revision of a report":        "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'attempt_report'",

		"candidate with a guess":         "UPDATE candidate SET verdict = 'ACCEPTED'",
		"candidate with no evidence":     "UPDATE candidate SET verdict = 'ADMITTED'",
		"incomplete with evidence":       "UPDATE candidate SET evidence_id = '" + id("evd", 1) + "'",
		"evidence that is missing":       "UPDATE candidate SET verdict = 'ADMITTED', evidence_id = '" + id("evd", 9) + "'",
		"candidate's work item missing":  "UPDATE candidate SET work_item_id = '" + id("wi", 9) + "'",
		"candidate's attempt missing":    "UPDATE candidate SET worker_attempt_id = '" + id("att", 9) + "'",
		"candidate revision missing":     "UPDATE candidate SET revision = 2",
		"second revision of a candidate": "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'candidate'",
		"attempt judged twice":           revision(id("cnd", 2), 1, 1) + "INSERT INTO candidate SELECT '" + id("cnd", 2) + "', 1, work_item_id, worker_attempt_id, verdict, NULL, NULL FROM candidate",
		"update of nothing":              "UPDATE candidate SET verdict = 'ADMITTED', evidence_id = '" + id("evd", 1) + "', updates_id = '" + id("cnd", 9) + "'",
		"update of itself":               "UPDATE candidate SET verdict = 'ADMITTED', evidence_id = '" + id("evd", 1) + "', updates_id = id",
		"update that isn't admitted":     revision(id("cnd", 2), 1, 1) + "INSERT INTO candidate SELECT '" + id("cnd", 2) + "', 1, work_item_id, worker_attempt_id, verdict, NULL, id FROM candidate",

		"certificate with an ID of another kind":       "UPDATE acceptance_certificate SET id = '" + id("wi", 2) + "'",
		"incomplete review with an ID of another kind": "UPDATE incomplete_review SET id = '" + id("wi", 2) + "'",
		"certificate's work item missing":              "UPDATE acceptance_certificate SET work_item_id = '" + id("wi", 9) + "'",
		"certificate's candidate missing":              "UPDATE acceptance_certificate SET candidate_id = '" + id("cnd", 9) + "'",
		"certificate's review missing":                 "UPDATE acceptance_certificate SET review_result_id = '" + id("rvr", 9) + "'",
		"certificate revision missing":                 "UPDATE acceptance_certificate SET revision = 2",
		"second revision of a certificate":             "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'acceptance_certificate'",
		"review accepted twice":                        revision(id("crt", 2), 1, 1) + "INSERT INTO acceptance_certificate SELECT '" + id("crt", 2) + "', 1, work_item_id, candidate_id, review_result_id FROM acceptance_certificate",
		"incomplete review's item missing":             "UPDATE incomplete_review SET work_item_id = '" + id("wi", 9) + "'",
		"incomplete review's attempt missing":          "UPDATE incomplete_review SET worker_attempt_id = '" + id("att", 9) + "'",
		"incomplete review revision missing":           "UPDATE incomplete_review SET revision = 2",
		"second revision of what it lacks":             "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'incomplete_review'",
		"second revision of an action":                 "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'owner_action'",
		"review incomplete twice":                      revision(id("irv", 2), 1, 1) + "INSERT INTO incomplete_review SELECT '" + id("irv", 2) + "', 1, work_item_id, worker_attempt_id FROM incomplete_review",

		"step with an ID of another kind": "UPDATE conversation_entry SET id = '" + id("wi", 2) + "'",
		"step's work item missing":        "UPDATE conversation_entry SET work_item_id = '" + id("wi", 9) + "'",
		"step from nothing":               "UPDATE conversation_entry SET source_id = '" + id("rvr", 9) + "'",
		"step from another revision":      "UPDATE conversation_entry SET source_revision = 9",
		"step revision missing":           "UPDATE conversation_entry SET revision = 2",
		"second revision of a step":       "INSERT INTO record_revision SELECT record_id, 2, kind, content, 1 FROM record_revision WHERE kind = 'conversation_entry'",
		"the same thing told twice":       entry(2, 1, "rvr", 1),
		"two first steps":                 entry(2, 1, "cnd", 0),
		"two steps after one":             entry(2, 1, "cnd", 1) + entry(3, 1, "evd", 1),
		"step after itself":               entry(2, 1, "cnd", 2),
		"steps in a ring":                 entry(2, 1, "cnd", 3) + entry(3, 1, "evd", 2),
		"step after nothing":              entry(2, 1, "cnd", 9),
		"step after another item's":       entry(2, 2, "cnd", 1),

		"binding attempt missing":         fmt.Sprintf("UPDATE attempt_binding SET worker_attempt_id = '%s'", id("att", 9)),
		"binding revision missing":        fmt.Sprintf("UPDATE attempt_binding SET revision = 2, result_command_id = '%s', result_digest = '%s', result_size = %d", cmd, digest(blob), len(blob)),
		"binding with an early result":    fmt.Sprintf("UPDATE attempt_binding SET result_command_id = '%s', result_digest = '%s', result_size = %d", cmd, digest(blob), len(blob)),
		"binding with half a result":      revision(id("atb", 1), 2, 1) + fmt.Sprintf("UPDATE attempt_binding SET revision = 2, result_command_id = '%s'", cmd),
		"binding result without a size":   revision(id("atb", 1), 2, 1) + fmt.Sprintf("UPDATE attempt_binding SET revision = 2, result_command_id = '%s', result_digest = '%s'", cmd, digest(blob)),
		"binding result without a digest": revision(id("atb", 1), 2, 1) + fmt.Sprintf("UPDATE attempt_binding SET revision = 2, result_command_id = '%s', result_size = %d", cmd, len(blob)),
		"binding result of no command":    revision(id("atb", 1), 2, 1) + fmt.Sprintf("UPDATE attempt_binding SET revision = 2, result_digest = '%s', result_size = %d", digest(blob), len(blob)),
		"binding ID of another kind":      fmt.Sprintf("UPDATE attempt_binding SET id = '%s'", prj),
		"binding result command missing":  revision(id("atb", 1), 2, 1) + fmt.Sprintf("UPDATE attempt_binding SET revision = 2, result_command_id = '%s', result_digest = '%s', result_size = %d", id("cmd", 9), digest(blob), len(blob)),
		"binding result bytes missing":    revision(id("atb", 1), 2, 1) + fmt.Sprintf("UPDATE attempt_binding SET revision = 2, result_command_id = '%s', result_digest = '%s', result_size = %d", cmd, digest(blob), len(blob)+1),
		"a third revision of a binding":   revision(id("atb", 1), 3, 1) + "UPDATE attempt_binding SET revision = 3",
		"a second binding of an attempt":  revision(id("atb", 2), 1, 1) + fmt.Sprintf("INSERT INTO attempt_binding VALUES ('%s', 1, '%s', NULL, NULL, NULL)", id("atb", 2), att),

		"blob size not its length":        fmt.Sprintf("INSERT INTO artifact_blob VALUES ('%s', 2, x'01')", digest([]byte{1})),
		"evidence project missing":        fmt.Sprintf("UPDATE verification_evidence SET project_id = '%s'", id("prj", 9)),
		"evidence work item missing":      fmt.Sprintf("UPDATE verification_evidence SET work_item_id = '%s'", none),
		"evidence attempt missing":        fmt.Sprintf("UPDATE verification_evidence SET worker_attempt_id = '%s'", id("att", 9)),
		"evidence digest upper case":      "UPDATE verification_evidence SET artifact_digest = upper(artifact_digest), inline_digest = NULL",
		"artifact digest upper case":      "UPDATE artifact SET digest = upper(digest)",
		"artifact digest short":           fmt.Sprintf("UPDATE artifact SET digest = '%s'", okSum[:63]),
		"artifact size negative":          "UPDATE artifact SET size = -1",
		"artifact at no place":            "INSERT INTO artifact SELECT '', digest, 1, 1 FROM artifact",
		"artifact place twice":            "INSERT INTO artifact SELECT location, digest, 1, 1 FROM artifact",
		"artifact transaction missing":    "UPDATE artifact SET application_sequence = 9",
		"pin of no artifact":              "UPDATE artifact_pin SET location = 'r2:b'",
		"pin by no revision":              "UPDATE artifact_pin SET revision = 2",
		"pinned artifact deleted":         "DELETE FROM artifact",
		"launch ID of another kind":       fmt.Sprintf("UPDATE attempt_launch SET id = '%s'", prj),
		"launch claimed later":            revision(id("lch", 1), 2, 1) + "UPDATE attempt_launch SET revision = 2",
		"launch claimed never":            "UPDATE attempt_launch SET step = 'CREATE_ARMED'",
		"launch by a guessed step":        revision(id("lch", 1), 2, 1) + "UPDATE attempt_launch SET revision = 2, step = 'GUESS', container = 'c'",
		"launch as root":                  "UPDATE attempt_launch SET user = 0",
		"launch claimed with a container": "UPDATE attempt_launch SET container = 'c'",
		"launch started without one":      revision(id("lch", 1), 2, 1) + "UPDATE attempt_launch SET revision = 2, step = 'START_ARMED'",
		"obligation prepared later":       revision(id("pob", 1), 2, 1) + "UPDATE provider_obligation SET revision = 2",
		"obligation armed at once":        "UPDATE provider_obligation SET step = 'SEND_ARMED'",
		"obligation by a guessed step":    revision(id("pob", 1), 2, 1) + "UPDATE provider_obligation SET revision = 2, step = 'SENT'",
		"obligation for a held scope":     revision(id("pob", 2), 1, 1) + "INSERT INTO provider_obligation VALUES ('" + id("pob", 2) + "', 1, 'a', 'PREPARED')",
		"obligation for an unknown scope": revision(id("pob", 1), 2, 1) + "UPDATE provider_obligation SET revision = 2, step = 'UNKNOWN';" +
			revision(id("pob", 2), 1, 1) + "INSERT INTO provider_obligation VALUES ('" + id("pob", 2) + "', 1, 'a', 'PREPARED')",
		"run queued later":                revision(id("vrn", 1), 2, 1) + "UPDATE validation_run SET revision = 2",
		"run started at once":             "UPDATE validation_run SET step = 'RUNNING'",
		"run by a guessed step":           revision(id("vrn", 1), 2, 1) + "UPDATE validation_run SET revision = 2, step = 'DONE'",
		"run of no project":               fmt.Sprintf("UPDATE validation_run SET project_id = '%s'", id("prj", 9)),
		"run of an unknown revision":      "UPDATE validation_run_target SET target_revision = 2",
		"target of no run":                fmt.Sprintf("UPDATE validation_run_target SET validation_run_id = '%s'", id("vrn", 9)),
		"run of what is no target":        fmt.Sprintf("UPDATE validation_run_target SET target_id = '%s'", prj),
		"container by a guessed step":     revision(id("wct", 1), 2, 1) + "UPDATE worker_container SET revision = 2, step = 'GUESS', container = 'c'",
		"container started without one":   revision(id("wct", 1), 2, 1) + "UPDATE worker_container SET revision = 2, step = 'START_ARMED'",
		"container made before its step":  "UPDATE worker_container SET container = 'c'",
		"container armed later":           revision(id("wct", 1), 2, 1) + "UPDATE worker_container SET revision = 2",
		"container revision missing":      "UPDATE worker_container SET revision = 2, step = 'RETIRED'",
		"container of two records":        revision(id("wct", 1), 2, 1) + revision(id("wct", 2), 1, 1) + revision(id("wct", 2), 2, 1) + "UPDATE worker_container SET revision = 2, step = 'START_ARMED', container = 'c'; INSERT INTO worker_container SELECT '" + id("wct", 2) + "', 2, worker_attempt_id, step, container FROM worker_container",
		"container of no attempt":         "UPDATE worker_container SET worker_attempt_id = '" + id("att", 9) + "'",
		"receipt of another prefix":       "UPDATE publication_receipt SET update_id = replace(update_id, 'upd', 'cmd')",
		"receipt of a short update":       "UPDATE publication_receipt SET update_id = substr(update_id, 1, 35)",
		"receipt of an odd update":        "UPDATE publication_receipt SET update_id = substr(update_id, 1, 35) || 'g'",
		"receipt of no generation":        "UPDATE publication_receipt SET generation = 0",
		"receipt of no sequence":          "UPDATE publication_receipt SET published_sequence = 0",
		"receipt that is no object":       "UPDATE publication_receipt SET body = '[]'",
		"receipt of no transaction":       "UPDATE publication_receipt SET application_sequence = 9",
		"audit at no time":                "UPDATE publication_audit SET finished_at = 'now'",
		"audit of no position":            "UPDATE publication_audit SET position = 0",
		"audit digest upper case":         "UPDATE publication_audit SET image_digest = upper(image_digest)",
		"audit digest short":              fmt.Sprintf("UPDATE publication_audit SET image_digest = '%s'", okSum[:63]),
		"audit held since no time":        "UPDATE publication_audit SET held_since = '0'",
		"audit of no transaction":         "UPDATE publication_audit SET application_sequence = 9",
		"root in a second revision":       revision(id("rrm", 1), 2, 1) + "UPDATE recovery_root SET revision = 2",
		"root without its revision":       "UPDATE recovery_root SET revision = 2",
		"root of no transaction":          "UPDATE recovery_root SET application_sequence = 9",
		"root of no lineage":              "UPDATE recovery_root SET lineage = ''",
		"root of no position":             "UPDATE recovery_root SET position = 0",
		"root digest upper case":          "UPDATE recovery_root SET image_digest = upper(image_digest)",
		"root digest short":               fmt.Sprintf("UPDATE recovery_root SET image_digest = '%s'", okSum[:63]),
		"grant bytes negative":            "UPDATE storage_grant SET bytes = -1",
		"grant retired by nothing":        revision(id("stg", 1), 2, 1) + "UPDATE storage_grant SET revision = 2, retired_bytes = 1",
		"grant retired with no number":    revision(id("stg", 1), 2, 1) + "UPDATE storage_grant SET revision = 2, retired_by = 'INVENTORY'",
		"grant retired by a guess":        revision(id("stg", 1), 2, 1) + "UPDATE storage_grant SET revision = 2, retired_by = 'GUESS', retired_bytes = 1",
		"grant charged more than it had":  revision(id("stg", 1), 2, 1) + "UPDATE storage_grant SET revision = 2, retired_by = 'FINAL_SUM', retired_bytes = 11",
		"grant with less than nothing":    revision(id("stg", 1), 2, 1) + "UPDATE storage_grant SET revision = 2, retired_by = 'INVENTORY', retired_bytes = -1",
		"grant retired in revision 1":     "UPDATE storage_grant SET retired_by = 'FINAL_SUM', retired_bytes = 1",
		"grant not retired in revision 2": revision(id("stg", 1), 2, 1) + "UPDATE storage_grant SET revision = 2",
		"grant in a third revision":       revision(id("stg", 1), 3, 1) + "UPDATE storage_grant SET revision = 3",
		"grant revision missing":          "UPDATE storage_grant SET revision = 2, retired_by = 'FINAL_SUM', retired_bytes = 1",
		"evidence size negative":          "UPDATE verification_evidence SET artifact_size = -1, inline_digest = NULL",
		"evidence size not its blob's":    "UPDATE verification_evidence SET artifact_size = 999",
		"evidence inline is another blob": fmt.Sprintf("UPDATE verification_evidence SET artifact_digest = '%s'", okSum),
		"evidence inline blob missing":    fmt.Sprintf("UPDATE verification_evidence SET artifact_digest = '%[1]s', inline_digest = '%[1]s'", okSum),
	}
	wi2, repo, dbl, job := id("wi", 2), id("repo", 1), id("dbl", 1), id("job", 1)
	for table, values := range map[string]string{
		"command_result":       "'%[1]s', 1, 'x', 1, 'RELEASED'",
		"ledger_event":         "'%[1]s', 1, 1, 5, 't', 1, '%[2]s', 1, 'factory', '%[6]s'",
		"project":              "'%[1]s', 1",
		"repository":           "'%[1]s', 1, '%[3]s'",
		"delivery_baseline":    "'%[1]s', 1, '%[3]s', NULL",
		"requirement":          "'%[1]s', 1, '%[3]s'",
		"work_item":            "'%[1]s', 1, '%[3]s', '%[4]s', '%[5]s', 'READY'",
		"work_item_dependency": "'%[1]s', 1, '%[2]s', '%[2]s', 1",
		"work_item_blocker":    "'%[1]s', 1, '%[2]s', 'ACTIVE'",
		"worker_attempt":       "'%[1]s', 1, '%[7]s', '%[2]s', NULL, 'RUNNING', NULL, NULL, NULL",
		"review_result":        "'%[1]s', 1, '%[2]s', '%[8]s', 2, 'APPROVED'",
		"finding":              "'%[1]s', 1, '%[3]s', '%[2]s', 1, '%[8]s', NULL, 'FOLLOW_UP', 'HELD', NULL, NULL",
		"validation_target":    "'%[1]s', 1, '%[3]s', 'VALIDATED'",
		"package_annotation":   "'%[1]s', 1, '%[3]s'",
		"policy":               "'%[1]s', 1, '%[3]s'",
		"planning_record":      "'%[1]s', 1, '%[3]s'",
		"review_package":       "'%[1]s', 1, '%[3]s'",
		"phase_release":        "'%[1]s', 1, '%[3]s'",
		"design_baseline":      "'%[1]s', 1, '%[3]s'",

		"plan_constraint":         "'%[1]s', 1, '%[3]s'",
		"implementation_envelope": "'%[1]s', 1, '%[3]s'",
		"execution_envelope":      "'%[1]s', 1, '%[3]s'",
		"verification_plan":       "'%[1]s', 1, '%[3]s', '%[1]s'",

		"candidate":             "'%[1]s', 1, '%[2]s', '%[8]s', 'ADMITTED', '" + id("evd", 1) + "', '" + id("cnd", 1) + "'",
		"verification_evidence": "'%[1]s', 1, '%[3]s', NULL, NULL, '%[9]s', 1, NULL",
		"attention_item":        "'%[1]s', 1, 'OBSERVATION', 'BLOCKING', 'c', '2026-12-29T00:00:00Z', 'OPEN', NULL, NULL",
		"attempt_report":        "'%[1]s', 1, 'BLOCKER', '%[8]s', NULL, '%[10]s', 7",
		"validation_run":        "'%[1]s', 1, '%[3]s', 'QUEUED'",
		"provider_obligation":   "'%[1]s', 1, 'b', 'PREPARED'",
		"storage_grant":         "'%[1]s', 1, 1, NULL, NULL",
		"worker_container":      "'%[1]s', 1, '%[8]s', 'CREATE_ARMED', NULL",
		"recovery_root":         "'%[1]s', 1, 'l', 1, 1, '%[9]s'",
	} {
		// A row whose ID is an existing record of another kind: every constraint but the
		// table's own prefix check holds. The work item table borrows the project's ID.
		other := wi2
		if table == "work_item" {
			other = prj
		}
		cases[table+" ID of another kind"] = fmt.Sprintf("INSERT INTO "+table+" VALUES ("+values+")", other, wi, prj, repo, dbl, cmd, job, att, okSum, digest(blob))
	}
	cmd2 := revision(id("cmd", 2), 1, 1) + fmt.Sprintf("INSERT INTO command_result VALUES ('%s', 1, 'x', 1, 'RELEASED');", id("cmd", 2))
	other := fmt.Sprintf("INSERT INTO record_content VALUES ('%[1]s', 'work_item', 1, x'01'); INSERT INTO record_revision VALUES ('%[2]s', 1, 'work_item', '%[1]s', 1)", digest([]byte{1}), id("prj", 5))
	for name, stmt := range map[string]string{
		"revision kind not its prefix":        other,
		"revision ID shorter than its prefix": fmt.Sprintf("INSERT INTO record_revision SELECT 'prj_%031x', 1, kind, content, 1 FROM record_revision WHERE record_id = '%s'", 2, prj),
		"revision 0":                          fmt.Sprintf("INSERT INTO record_revision SELECT record_id, 0, kind, content, 1 FROM record_revision WHERE record_id = '%s'", id("fnd", 1)),
		"transaction sequence 0":              cmd2 + fmt.Sprintf("INSERT INTO application_transaction VALUES (0, '%s')", id("cmd", 2)),
		"event position not its revision's":   cmd2 + fmt.Sprintf("INSERT INTO application_transaction VALUES (2, '%s'); UPDATE ledger_event SET application_sequence = 2", id("cmd", 2)),
		"blob digest upper case":              fmt.Sprintf("INSERT INTO artifact_blob VALUES ('%s', 1, x'01')", strings.ToUpper(digest([]byte{1}))),
		"blob digest short":                   fmt.Sprintf("INSERT INTO artifact_blob VALUES ('%s', 1, x'01')", digest([]byte{1})[:63]),
		"evidence digest short":               fmt.Sprintf("UPDATE verification_evidence SET artifact_digest = '%s', inline_digest = NULL", okSum[:63]),
		"baseline revision missing":           "UPDATE delivery_baseline SET revision = 2",
		"review revision missing":             "UPDATE review_result SET revision = 2",
		"evidence revision missing":           "UPDATE verification_evidence SET revision = 2",
		"attempt job ID short":                fmt.Sprintf("UPDATE worker_attempt SET job_id = 'job_%031x'", 1),
		"attempt job ID upper-case hex":       fmt.Sprintf("UPDATE worker_attempt SET job_id = 'job_%032X'", 0xabc),
	} {
		cases[name] = stmt
	}
	// The positive controls for the cases above that build new rows.
	for name, stmt := range map[string]string{
		"a second command in a transaction":   cmd2 + fmt.Sprintf("INSERT INTO application_transaction VALUES (2, '%s')", id("cmd", 2)),
		"a revision of its own kind":          strings.Replace(strings.Replace(other, "'work_item'", "'project'", 2), "x'01'", "x'02'", 1),
		"an update of a candidate":            revision(id("cnd", 2), 1, 1) + fmt.Sprintf("INSERT INTO candidate SELECT '%s', 1, work_item_id, worker_attempt_id, 'ADMITTED', '%s', id FROM candidate", id("cnd", 2), id("evd", 1)),
		"evidence of no bytes held elsewhere": "UPDATE verification_evidence SET artifact_size = 0, inline_digest = NULL",
		"a second blob":                       fmt.Sprintf("INSERT INTO artifact_blob VALUES ('%s', 1, x'01')", digest([]byte{1})),
	} {
		if err := commit(layoutDB(t), stmt); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, stmt := range cases {
		if err := commit(db, stmt); err == nil {
			t.Errorf("%s: committed", name)
		}
	}
	if err := commit(db, "UPDATE verification_evidence SET inline_digest = NULL"); err != nil {
		t.Errorf("evidence held outside the database: %v", err)
	}
}

type column struct{ table, name, typ string }

// columns lists every column of every table the lineage creates, and whether it is NOT NULL.
func columns(t *testing.T, db *sql.DB) (all []column, notNull []column) {
	t.Helper()
	rows, err := db.Query(`SELECT m.name, c.name, c.type, c."notnull", c.pk FROM sqlite_schema m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND m.name NOT GLOB 'sqlite_*' ORDER BY m.name, c.cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var c column
		var nn, pk int
		if err := rows.Scan(&c.table, &c.name, &c.typ, &nn, &pk); err != nil {
			t.Fatal(err)
		}
		all = append(all, c)
		if nn == 1 && pk == 0 {
			notNull = append(notNull, c)
		}
	}
	return all, notNull
}

// nullable is every column outside a primary key that the layout lets be NULL: an optional
// reference, or a result not yet recorded. Every other such column is NOT NULL.
var nullable = map[string]bool{
	"delivery_baseline.predecessor_id": true, "conversation_entry.predecessor_id": true, "worker_attempt.predecessor_id": true,
	"worker_attempt.terminal_result": true, "worker_attempt.work_item_id": true,
	"worker_attempt.subject_id": true, "worker_attempt.subject_revision": true, "finding.producing_attempt_id": true,
	"finding.source_event_id": true, "finding.work_item_id": true, "finding.duplicate_of_id": true,
	"verification_evidence.work_item_id": true, "verification_evidence.worker_attempt_id": true,
	"verification_evidence.inline_digest": true, "attention_item.owner_action_id": true,
	"attention_item.owner_action_digest": true, "attempt_report.work_item_id": true,
	"attempt_binding.result_command_id": true, "attempt_binding.result_digest": true, "attempt_binding.result_size": true,
	"attempt_launch.container": true, "worker_container.container": true, "candidate.evidence_id": true, "candidate.updates_id": true, "storage_grant.retired_by": true, "storage_grant.retired_bytes": true, "publication_audit.held_since": true,
	"phase_release.initiative_id": true, "phase_release.owner_action_id": true, "phase_release.replaces_id": true,
}

// TestLayoutRefusesNull checks that exactly the columns outside nullable are NOT NULL, and
// sets each of them to NULL in the base data. A NULL passes every CHECK and foreign key, so
// only the column's NOT NULL refuses it.
func TestLayoutRefusesNull(t *testing.T) {
	db := layoutDB(t)
	_, notNull := columns(t, db)
	rows, err := db.Query(`SELECT m.name || '.' || c.name FROM sqlite_schema m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND m.name NOT GLOB 'sqlite_*' AND c."notnull" = 0 AND c.pk = 0`)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		found[n] = true
		if !nullable[n] {
			t.Errorf("%s may be NULL", n)
		}
	}
	rows.Close()
	for n := range nullable {
		if !found[n] {
			t.Errorf("%s is not a nullable column", n)
		}
	}
	for _, c := range notNull {
		if err := commit(db, fmt.Sprintf("UPDATE %s SET %s = NULL", c.table, c.name)); err == nil {
			t.Errorf("%s.%s: NULL committed", c.table, c.name)
		}
	}
	// A primary key column outside the rowid is NOT NULL because its table is STRICT.
	pk, err := db.Query(`SELECT m.name, c.name FROM sqlite_schema m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND m.name NOT GLOB 'sqlite_*' AND c.pk > 0 AND NOT (c.type = 'INTEGER' AND c.pk = 1 AND
		(SELECT count(*) FROM pragma_table_info(m.name) WHERE pk > 0) = 1)`)
	if err != nil {
		t.Fatal(err)
	}
	var keys [][2]string
	for pk.Next() {
		var k [2]string
		if err := pk.Scan(&k[0], &k[1]); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	pk.Close()
	if len(keys) != 59 {
		t.Errorf("%d primary key columns, want 59", len(keys))
	}
	for _, k := range keys {
		if err := commit(db, fmt.Sprintf("UPDATE %s SET %s = NULL", k[0], k[1])); err == nil {
			t.Errorf("%s.%s: NULL committed", k[0], k[1])
		}
	}
}

// TestLayoutTablesAreStrict stores a value of the wrong storage class in every column.
// Every table is STRICT, so each is refused for its type before any other constraint.
func TestLayoutTablesAreStrict(t *testing.T) {
	db := layoutDB(t)
	all, _ := columns(t, db)
	wrong := map[string]string{"INTEGER": "'not an integer'", "TEXT": "x'00'", "BLOB": "'text'"}
	for _, c := range all {
		v, ok := wrong[c.typ]
		if !ok {
			t.Fatalf("%s.%s: type %q", c.table, c.name, c.typ)
		}
		err := commit(db, fmt.Sprintf("UPDATE %s SET %s = %s", c.table, c.name, v))
		// An INTEGER PRIMARY KEY is the rowid, which refuses a non-integer in any table.
		if err == nil || !strings.Contains(err.Error(), "cannot store") && !strings.Contains(err.Error(), "datatype mismatch") {
			t.Errorf("%s.%s: %v", c.table, c.name, err)
		}
	}
}

// TestLayoutAcceptsEveryStateValue stores every value of each closed state domain the
// layout indexes, spelled as docs/reference/state-machines.md defines it.
func TestLayoutAcceptsEveryStateValue(t *testing.T) {
	db := layoutDB(t)
	for _, c := range []struct {
		table, column, also string
		values              []string
	}{
		{"work_item", "state", "", []string{"PROPOSED", "READY", "IMPLEMENTING", "IN_REVIEW", "ACCEPTED", "MERGE_PENDING", "INTEGRATED", "CANCELLED"}},
		{"worker_attempt", "state", ", terminal_result = NULL", []string{"ADMITTED", "RUNNING", "DRAINING", "TERMINATED"}},
		{"worker_attempt", "terminal_result", "", []string{"COMPLETED", "FAILED", "CANCELLED", "INTERRUPTED"}},
		{"validation_target", "state", "", []string{"NOT_REQUIRED", "PENDING_VALIDATION", "VALIDATION_FAILED", "VALIDATED"}},
		{"finding", "proposal", "", []string{"CURRENT_CORRECTION", "FOLLOW_UP", "PLANNING_CHANGE"}},
		{"finding", "treatment", "", []string{"AWAITING_TRIAGE", "HELD", "GROUPED", "RELEASED_TO_PLANNING", "WORK_IN_PROGRESS", "AWAITING_AUTHORITY", "RESOLVED"}},
		{"command_result", "disposition", "", []string{"OUTCOME_UNRESOLVED", "RELEASED", "REJECTED"}},
		{"review_result", "verdict", "", []string{"APPROVED", "CHANGES_REQUESTED"}},
		{"work_item_blocker", "state", "", []string{"ACTIVE", "CLEARED"}},
		{"attention_item", "source", "", []string{"WORKER_RESULT", "FACTORY_CHECK", "OWNER_GATE", "OBSERVATION"}},
		{"attention_item", "urgency", "", []string{"BLOCKING", "ACTION_REQUIRED", "REVIEW_WHEN_CONVENIENT", "INFORMATIONAL"}},
		{"attention_item", "state", "", []string{"OPEN", "CLOSED"}},
		{"attempt_report", "report_type", ", work_item_id = NULL", []string{"BLOCKER"}},
	} {
		for _, v := range c.values {
			if err := commit(db, fmt.Sprintf("UPDATE %s SET %s = '%s'%s", c.table, c.column, v, c.also)); err != nil {
				t.Errorf("%s.%s = %s: %v", c.table, c.column, v, err)
			}
		}
	}
	if err := commit(db, "UPDATE worker_attempt SET state = 'TERMINATED', terminal_result = NULL"); err != nil {
		t.Errorf("a terminated attempt before its result is recorded: %v", err)
	}
}
