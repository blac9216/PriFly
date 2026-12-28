package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/store"
	_ "modernc.org/sqlite" // pure-Go SQLite driver, registered as "sqlite"
)

// The P13 fixed fixture (deployment-parameters.md "P13 fixed fixture and measurement method"), written on Item L's
// layout (#414) through writer (layout.go).
const (
	generatorVersion = "prifly-q13-p13/v2"
	dbMinBytes       = 48 << 20
	dbMaxInitial     = 52 << 20
	dbMaxBytes       = 64 << 20
	paddingBytes     = 64 << 10
	// The Factory version the migration ledger records. No Factory exists: the probe applies the migration to a
	// disposable database (ADR-0020 §7) and says so.
	factoryVersion = "none: Q13 qualification probe " + generatorVersion
)

// The fixture's fixed composition. P13 fixes the Work Item, Finding, target revision and Ledger event counts.
// The rest are this generator's: Requirements traced, Findings per review, the historical padding Verification
// Evidence (paddingRecords x paddingBytes, P13's "content-addressed historical payload padding", in the family #414
// names for it) and Package Annotations, whose count is what makes the Ledger events exactly 10,000 (one event per
// record revision, a command result's own excepted).
const (
	requirements   = 20
	paddingRecords = 92
	annotations    = 1985
	fixtureEvents  = 10000
)

// dbCeilingBytes is the most a command may grow the database to during a run.
var dbCeilingBytes int64 = dbMaxBytes

// paddingCount is paddingRecords, a variable so a test can move the initial size outside 48–52 MiB.
var paddingCount = paddingRecords

// stream is a deterministic byte stream: SHA-256 of label and a block counter.
func stream(label string, n int) []byte {
	out := make([]byte, 0, n+sha256.Size)
	var ctr [8]byte
	for i := uint64(0); len(out) < n; i++ {
		binary.BigEndian.PutUint64(ctr[:], i)
		s := sha256.Sum256(append([]byte(label+"\x00"), ctr[:]...))
		out = append(out, s[:]...)
	}
	return out[:n]
}

// payload is command n's content-addressed artifact: distinct for every (seed, n, kind) and size.
func payload(seed int64, n int, kind string, size int) []byte {
	return stream(fmt.Sprintf("payload|%d|%d|%s", seed, n, kind), size)
}

func hexOf(label string, n int) string { return hex.EncodeToString(stream(label, n)) }

// openDB opens path with the P4 settings: WAL, synchronous FULL, foreign keys on, and refuses unless its one
// connection reads them back. Every transaction begins IMMEDIATE, taking the write lock first: Litestream
// writes to the database too (_litestream_seq), and a transaction that read first and then needed the write lock
// while Litestream held it would fail at once with SQLITE_BUSY, because SQLite does not wait on the busy timeout
// for a reader's upgrade.
func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := settings(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// settings reads the SQLite version and the P4 settings back from db's connection, and refuses any other value:
// SQLite answers a setting it did not apply with the value in force, not an error.
func settings(db *sql.DB) (string, error) {
	var version, journal string
	var synchronous, foreignKeys int
	for _, c := range []struct {
		query string
		to    any
	}{{"SELECT sqlite_version()", &version}, {"PRAGMA journal_mode", &journal}, {"PRAGMA synchronous", &synchronous}, {"PRAGMA foreign_keys", &foreignKeys}} {
		if err := db.QueryRow(c.query).Scan(c.to); err != nil {
			return "", fmt.Errorf("%s: %w", c.query, err)
		}
	}
	got := fmt.Sprintf("sqlite=%s journal_mode=%s synchronous=%d foreign_keys=%d", version, journal, synchronous, foreignKeys)
	if journal != "wal" || synchronous != 2 || foreignKeys != 1 {
		return "", fmt.Errorf("the database is open with %s, not P4's WAL, FULL (2) and foreign keys on (1)", got)
	}
	return got, nil
}

func dbSize(q interface {
	QueryRow(string, ...any) *sql.Row
}) (int64, error) {
	var pages, size int64
	if err := q.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		return 0, err
	}
	err := q.QueryRow("PRAGMA page_size").Scan(&size)
	return pages * size, err
}

// generate writes the P13 fixture into a new database at path and returns its generator identity and its size in
// bytes. The identity is the SHA-256 of generatorVersion, the migration lineage (each migration's ID and content
// checksum), the provenance table's DDL and every statement the generator ran with its arguments, in order (so
// every record's bytes, by digest); the ledger row's application time and Factory version are outside it. It
// refuses, rather than shrinking the workload, when the result falls outside 48–52 MiB.
func generate(path string, seed int64, lineage string, at time.Time) (generator string, size int64, err error) {
	db, err := openDB(path)
	if err != nil {
		return "", 0, err
	}
	defer db.Close()
	var objects int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil || objects != 0 {
		return "", 0, fmt.Errorf("the fixture database must be new (%d schema objects, %v)", objects, err)
	}
	lin, err := measuredLineage()
	if err != nil {
		return "", 0, err
	}
	if _, err := store.ApplyDisposable(context.Background(), db, lin, factoryVersion, func() time.Time { return at }); err != nil {
		return "", 0, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", generatorVersion)
	for _, m := range lin {
		fmt.Fprintf(h, "migration %s %s\n", m.ID, m.Checksum)
	}
	fmt.Fprintf(h, "%s\n", provenanceDDL)
	if _, err := db.Exec(provenanceDDL); err != nil {
		return "", 0, err
	}
	tx, err := db.Begin()
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	w, err := newWriter(tx, seed, h, seededIDs(seed))
	if err != nil {
		return "", 0, err
	}
	if err := (&fixture{w: w, seed: seed}).write(); err != nil {
		return "", 0, err
	}
	generator = generatorVersion + ":sha256:" + sumHex(h)
	if _, err := tx.Exec("INSERT INTO q13_fixture_provenance VALUES (1, ?, ?, ?, ?)", generator, seed, lineage, w.seq); err != nil {
		return "", 0, err
	}
	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return "", 0, err
	}
	var ok string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
		return "", 0, fmt.Errorf("generated database fails integrity_check: %q %v", ok, err)
	}
	if size, err = dbSize(db); err != nil {
		return "", 0, err
	}
	if size < dbMinBytes || size > dbMaxInitial {
		return "", 0, fmt.Errorf("generated database is %d bytes, outside %d..%d", size, dbMinBytes, dbMaxInitial)
	}
	return generator, size, nil
}

func sumHex(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

type step struct {
	typ  string
	body func() error
}

// fixture writes the P13 records as a history of released commands, each one application transaction.
type fixture struct {
	w                         *writer
	seed                      int64
	project, repo, baseline   string
	reqs, wis, attempts, evds []string
	findingN                  int
}

var fixtureEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// cmd runs one fixture command: begin, body, end. Its observation time is synthetic, one second per sequence.
func (f *fixture) cmd(commandType string, body func() error) error {
	f.w.begin(fixtureEpoch.Add(time.Duration(f.w.seq+1) * time.Second).Format(time.RFC3339))
	if err := body(); err != nil {
		return fmt.Errorf("%s: %w", commandType, err)
	}
	return f.w.end(commandType, fmt.Sprintf("q13-fixture-%d", f.w.seq), fmt.Sprintf("%s|%d|%d", commandType, f.seed, f.w.seq))
}

func (f *fixture) pick(i, n int) int {
	return int(binary.BigEndian.Uint32(stream(fmt.Sprintf("pick|%s|%d|%d", generatorVersion, f.seed, i), 4))%uint32(n)) + 1
}

// Work Item i (1-based): 1–300 integrated, 301–400 blocked on a prerequisite, 401–450 awaiting release, 451–500
// eligible (state-machines.md: PROPOSED is planned but not execution-released; READY is released and eligible).
func wiState(i int) string {
	switch {
	case i <= 300:
		return "INTEGRATED"
	case i > 400 && i <= 450:
		return "PROPOSED"
	}
	return "READY"
}

func (f *fixture) write() error {
	steps := []func() error{f.planning, f.workItems, f.history, f.targets, f.annotationRecords, f.padding}
	for _, s := range steps {
		if err := s(); err != nil {
			return err
		}
	}
	return nil
}

func (f *fixture) planning() error {
	w := f.w
	f.project, f.repo = w.newID("prj"), w.newID("repo")
	if err := f.cmd("project.create", func() error {
		if err := w.put(map[string]any{"kind": "project", "schema_version": 1, "id": f.project, "revision": 1, "provenance": w.provenance(),
			"name": "Q13 fixture project", "system_boundary": "The Q13 publication probe's fixed fixture", "owner": w.ctx("actor"),
			"allowed_routes": []any{w.ctx("route")}, "baseline_policy": w.ctxRev("policy"),
			"documentation_locations": []any{map[string]any{"path": "docs/", "repository": ref(f.repo, "repository")}},
			"validation_environments": []any{w.ctx("validation_environment")}, "standards_profiles": []any{w.ctxRev("rubric_profile")}}); err != nil {
			return err
		}
		return w.put(map[string]any{"kind": "repository", "schema_version": 1, "id": f.repo, "revision": 1, "provenance": w.provenance(),
			"project": ref(f.project, "project"), "provider": "github", "owner_name": "q13-fixture", "repository_name": "fixture",
			"default_target_branch": "main", "capabilities": []any{}})
	}); err != nil {
		return err
	}
	if err := f.cmd("requirement.create", func() error {
		for i := 1; i <= requirements; i++ {
			id := w.newID("req")
			f.reqs = append(f.reqs, id)
			if err := w.put(map[string]any{"kind": "requirement", "schema_version": 1, "id": id, "revision": 1, "provenance": w.provenance(),
				"project": ref(f.project, "project"), "planning_record": w.ctxRev("planning_record"), "phase": "EXECUTION_RELEASED",
				"statement": fmt.Sprintf("Fixture requirement %d", i), "scope": "Q13 fixture", "applicability": "APPLICABLE", "edges": []any{}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	f.baseline = w.newID("dbl")
	return f.cmd("delivery_baseline.create", func() error {
		var members []any
		for _, r := range f.reqs {
			members = append(members, rref(r, "requirement", 1))
		}
		return w.put(map[string]any{"kind": "delivery_baseline", "schema_version": 1, "id": f.baseline, "revision": 1, "provenance": w.provenance(),
			"project": ref(f.project, "project"), "members": members, "artifacts": []any{}, "source_package": w.ctxRev("review_package"),
			"phase_release": w.ctxRev("phase_release"), "policies": []any{w.ctxRev("policy")}, "profiles": []any{w.ctxRev("rubric_profile")},
			"thresholds": []any{}, "scope": "Q13 fixture delivery", "constraints": []any{w.ctxRev("constraint")}, "evidence": []any{}, "change_requests": []any{}})
	})
}

func (f *fixture) workItem(i int, rev int64, state string) map[string]any {
	w := f.w
	return map[string]any{"kind": "work_item", "schema_version": 1, "id": f.wis[i-1], "revision": rev, "provenance": w.provenance(),
		"project": ref(f.project, "project"), "repository": ref(f.repo, "repository"), "delivery_baseline": rref(f.baseline, "delivery_baseline", 1),
		"state": state, "work_kind": "SLICE", "goal": fmt.Sprintf("Fixture Work Item %d", i),
		"required_outcomes": []any{map[string]any{"key": "O1", "statement": fmt.Sprintf("Work Item %d's outcome holds", i)}},
		"constraints":       []any{w.ctxRev("constraint")}, "verification": []any{map[string]any{"method": "go test ./...", "outcomes": []any{"O1"}}},
		"requirements": []any{rref(f.reqs[(i-1)%requirements], "requirement", 1)}, "predicted_footprint": []any{fmt.Sprintf("internal/fixture%d/", i)},
		"lane": w.ctx("lane"), "implementation_envelope": w.ctxRev("implementation_envelope"), "execution_envelope": w.ctxRev("execution_envelope")}
}

func (f *fixture) workItems() error {
	w := f.w
	for i := 1; i <= 500; i++ {
		f.wis = append(f.wis, w.newID("wi"))
		if err := f.cmd("work_item.create", func() error { return w.put(f.workItem(i, 1, "PROPOSED")) }); err != nil {
			return err
		}
	}
	for i := 1; i <= 500; i++ {
		if wiState(i) != "PROPOSED" {
			if err := f.cmd("work_item.release", func() error { return w.put(f.workItem(i, 2, "READY")) }); err != nil {
				return err
			}
		}
	}
	for i := 301; i <= 400; i++ { // each blocked item declares one eligible item, not yet integrated, as its prerequisite
		if err := f.cmd("work_item_dependency.create", func() error {
			return w.put(map[string]any{"kind": "work_item_dependency", "schema_version": 1, "id": w.newID("dep"), "revision": 1,
				"provenance": w.provenance(), "work_item": ref(f.wis[i-1], "work_item"),
				"prerequisite": rref(f.wis[450+f.pick(i, 50)-1], "work_item", 2), "condition": "The prerequisite Work Item is integrated"})
		}); err != nil {
			return err
		}
	}
	return nil
}

func art(label, location string, size int) map[string]any {
	return map[string]any{"digest": hexOf("artifact|"+label, 32), "size": size, "media_type": "application/json", "location": location,
		"access": "Factory replica credentials", "requirement": "REQUIRED", "retention": "Recovery root"}
}

func attempt(w *writer, id, job, wi string, wiRev int64, role string, rev int64, state string, evidence []any) map[string]any {
	rc, jc := "role.implementer/v1", "implement.new/v1"
	if role == "REVIEWER" {
		rc, jc = "role.reviewer/v1", "review.candidate/v1"
	}
	a := map[string]any{"kind": "worker_attempt", "schema_version": 1, "id": id, "revision": rev, "provenance": w.provenance(),
		"job": ref(job, "worker_job"), "work_item": ref(wi, "work_item"), "role": role, "role_contract": rc, "job_contract": jc,
		"inputs": []any{rref(wi, "work_item", wiRev)}, "input_artifacts": []any{}, "outputs": evidence, "route": w.ctx("route"),
		"manifest": art("manifest|"+id, "r2://jobs/"+job+"/manifest.json", 2048), "grants": []any{"SourceRead"}, "scope": "internal/",
		"state": state, "usage": map[string]any{}, "evidence": evidence}
	if state == "TERMINATED" {
		a["terminal_result"] = "COMPLETED"
	}
	return a
}

// evidence is one Verification Evidence record. origin CI with an automation producer is the probe's own: the
// fixture's padding and every run-time command's artifact.
func evidence(f *fixture, w *writer, id, origin, attemptID, wi string, wiRev int64, artifact map[string]any) map[string]any {
	commit := hexOf("commit|"+wi, 20)
	subject := map[string]any{"repository": ref(f.repo, "repository"), "commit": commit, "tree": hexOf("tree|"+wi, 20)}
	producer := map[string]any{"manifest": art("manifest|"+id, "r2://evidence/"+id+"/manifest.json", 1024)}
	if attemptID != "" {
		producer["worker_attempt"] = ref(attemptID, "worker_attempt")
	} else {
		producer["automation"] = "prifly-q13-probe"
	}
	if origin != "VALIDATION_RUN" {
		subject["work_item"], subject["verification_plan"] = rref(wi, "work_item", wiRev), w.ctxRev("verification_plan")
		subject["baselines"], subject["base"] = []any{rref(f.baseline, "delivery_baseline", 1)}, hexOf("base|"+wi, 20)
	}
	return map[string]any{"kind": "verification_evidence", "schema_version": 1, "id": id, "revision": 1, "provenance": w.provenance(),
		"project": ref(f.project, "project"), "origin": origin, "subject": subject, "producer": producer,
		"scope": map[string]any{"requirements": []any{rref(f.reqs[0], "requirement", 1)}, "outcomes": []any{"O1"}, "checks": []any{"go test ./..."}},
		"execution": map[string]any{"commands": []any{map[string]any{"command": "go test ./...", "started_at": w.at, "ended_at": w.at, "exit_code": 0}},
			"skipped": []any{}},
		"environment": map[string]any{"platform": "linux/amd64", "configuration": art("config|"+id, "r2://evidence/"+id+"/config.json", 512),
			"test_data": []any{}, "services": []any{}, "external_conditions": []any{}},
		"observations": []any{map[string]any{"check": "go test ./...", "expected": "ok", "observed": "ok", "comparison": "matches", "uncertainty": "none observed"}},
		"artifact":     artifact, "test_changes": []any{}, "limitations": []any{}}
}

// history is each integrated Work Item's path: an Implementer attempt with its evidence, a Reviewer attempt, a
// Review Result with that review's Findings, merge, integration and the resolution of its resolved Findings.
// Findings 1–200 stay unresolved.
func (f *fixture) history() error {
	w := f.w
	for i := 1; i <= 300; i++ {
		wi := f.wis[i-1]
		var findings []string
		n := 3 + map[bool]int{true: 1}[i <= 100] // 100 reviews with 4 Findings, 200 with 3: 1,000
		var steps []step
		for _, role := range []string{"IMPLEMENTER", "REVIEWER"} {
			att, job, evd := w.newID("att"), w.newID("job"), w.newID("evd")
			f.attempts = append(f.attempts, att)
			wiRev := map[string]int64{"IMPLEMENTER": 2, "REVIEWER": 4}[role]
			steps = append(steps,
				step{"worker_attempt.admit", func() error {
					if err := w.put(attempt(w, att, job, wi, wiRev, role, 1, "ADMITTED", []any{})); err != nil {
						return err
					}
					if role == "IMPLEMENTER" {
						return w.put(f.workItem(i, 3, "IMPLEMENTING"))
					}
					return nil
				}},
				step{"worker_attempt.start", func() error { return w.put(attempt(w, att, job, wi, wiRev, role, 2, "RUNNING", []any{})) }},
				step{"worker_attempt.drain", func() error {
					a := art("evidence|"+evd, "r2://evidence/"+evd+"/log.txt", 4096)
					if err := w.put(evidence(f, w, evd, role, att, wi, 3, a)); err != nil {
						return err
					}
					f.evds = append(f.evds, evd)
					return w.put(attempt(w, att, job, wi, wiRev, role, 3, "DRAINING", []any{rref(evd, "verification_evidence", 1)}))
				}},
				step{"worker_attempt.terminate", func() error {
					if err := w.put(attempt(w, att, job, wi, wiRev, role, 4, "TERMINATED", []any{rref(evd, "verification_evidence", 1)})); err != nil {
						return err
					}
					if role == "IMPLEMENTER" {
						return w.put(f.workItem(i, 4, "IN_REVIEW"))
					}
					return nil
				}})
		}
		steps = append(steps, step{"review_result.record", func() error {
			impl, rev := f.attempts[len(f.attempts)-2], f.attempts[len(f.attempts)-1]
			implEvd, revEvd := f.evds[len(f.evds)-2], f.evds[len(f.evds)-1]
			var refs []any
			for k := 0; k < n; k++ {
				f.findingN++
				id := w.newID("fnd")
				findings = append(findings, id)
				refs = append(refs, ref(id, "finding"))
				if err := w.put(f.finding(id, rev, revEvd, wi, 1, "AWAITING_TRIAGE")); err != nil {
					return err
				}
			}
			_ = impl
			if err := w.put(map[string]any{"kind": "review_result", "schema_version": 1, "id": w.newID("rvr"), "revision": 1, "provenance": w.provenance(),
				"project": ref(f.project, "project"), "work_item": rref(wi, "work_item", 4), "round": 1, "attempt": ref(rev, "worker_attempt"),
				"candidate": map[string]any{"repository": ref(f.repo, "repository"), "commit": hexOf("commit|"+wi, 20), "tree": hexOf("tree|"+wi, 20), "base": hexOf("base|"+wi, 20)},
				"baselines": []any{rref(f.baseline, "delivery_baseline", 1)}, "profiles": []any{w.ctxRev("rubric_profile")},
				"quality_results": []any{}, "conformance_results": []any{},
				"evidence": map[string]any{"accepted": []any{map[string]any{"evidence": rref(implEvd, "verification_evidence", 1),
					"reason": "The Implementer's evidence is for this candidate"}}, "new": []any{rref(revEvd, "verification_evidence", 1)}},
				"verdict": "APPROVED", "findings": refs, "probes": []any{}, "prior_findings": []any{}, "limitations": []any{}}); err != nil {
				return err
			}
			return w.put(f.workItem(i, 5, "ACCEPTED"))
		}}, step{"work_item.merge", func() error { return w.put(f.workItem(i, 6, "MERGE_PENDING")) }}, step{"work_item.integrate", func() error { return w.put(f.workItem(i, 7, "INTEGRATED")) }}, step{"finding.resolve", func() error {
			first := f.findingN - n + 1
			for k, id := range findings {
				if first+k <= 200 {
					continue
				}
				rec, err := w.current("finding", id)
				if err != nil {
					return err
				}
				if err := w.revise(rec, func(r map[string]any) {
					r["treatment"] = "RESOLVED"
					r["closure"] = map[string]any{"authority": w.ctx("actor"), "rationale": "Resolved before the Work Item integrated",
						"evidence": []any{art("closure|"+id, "r2://evidence/"+id+"/closure.log", 1024)}}
				}); err != nil {
					return err
				}
			}
			return nil
		}})
		for _, s := range steps {
			if err := f.cmd(s.typ, s.body); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *fixture) finding(id, attemptID, evd, wi string, rev int64, treatment string) map[string]any {
	w := f.w
	return map[string]any{"kind": "finding", "schema_version": 1, "id": id, "revision": rev, "provenance": w.provenance(),
		"project": ref(f.project, "project"), "scopes": []any{w.ctxRev("planning_record")}, "subject": rref(evd, "verification_evidence", 1),
		"producer": map[string]any{"role": "REVIEWER", "worker_attempt": ref(attemptID, "worker_attempt")}, "proposal": "FOLLOW_UP",
		"treatment": treatment, "claim": fmt.Sprintf("Fixture finding %d", f.findingN), "violated": []any{rref(f.reqs[0], "requirement", 1)},
		"scenario": "The fixture's review", "evidence": []any{art("finding|"+id, "r2://evidence/"+id+"/finding.log", 2048)},
		"severity": map[string]any{"assessment": "Low", "reason": "Fixture data"}, "impact": "None outside the fixture",
		"affected": map[string]any{"areas": []any{"internal/"}, "repositories": []any{ref(f.repo, "repository")}}, "discovered_at": w.at,
		"work_item": ref(wi, "work_item")}
}

// targets writes the 100 exact Validation Target revisions, each VALIDATED by a Validation Run's evidence over an
// integrated Work Item's commit.
func (f *fixture) targets() error {
	w := f.w
	for i := 1; i <= 100; i++ {
		wi := f.wis[i-1]
		if err := f.cmd("validation_target.validate", func() error {
			vt, evd := w.newID("vt"), w.newID("evd")
			e := evidence(f, w, evd, "VALIDATION_RUN", "", wi, 7, art("run|"+evd, "r2://evidence/"+evd+"/run.log", 8192))
			e["subject"].(map[string]any)["validation_targets"] = []any{rref(vt, "validation_target", 1)}
			if err := w.put(e); err != nil {
				return err
			}
			return w.put(map[string]any{"kind": "validation_target", "schema_version": 1, "id": vt, "revision": 1, "provenance": w.provenance(),
				"project": ref(f.project, "project"), "state": "VALIDATED", "capability": fmt.Sprintf("Fixture capability %d", i),
				"intended_behavior": "The capability behaves as its Requirement states", "requirements": []any{rref(f.reqs[(i-1)%requirements], "requirement", 1)},
				"scenarios": []any{"Fixture scenario"}, "version_set": []any{map[string]any{"repository": ref(f.repo, "repository"),
					"commit": hexOf("commit|"+wi, 20), "tree": hexOf("tree|"+wi, 20)}},
				"configuration": art("vtconfig|"+vt, "r2://evidence/"+vt+"/config.json", 512), "blockers": []any{},
				"evidence": []any{rref(evd, "verification_evidence", 1)}})
		}); err != nil {
			return err
		}
	}
	return nil
}

func (f *fixture) annotationRecords() error {
	w := f.w
	for i := 1; i <= annotations; i++ {
		if err := f.cmd("package_annotation.create", func() error {
			return w.put(map[string]any{"kind": "package_annotation", "schema_version": 1, "id": w.newID("ann"), "revision": 1, "provenance": w.provenance(),
				"project": ref(f.project, "project"), "package": w.ctxRev("review_package"), "package_digest": hexOf("package|1", 32),
				"author": w.ctx("actor"), "body": fmt.Sprintf("Fixture annotation %d", i)})
		}); err != nil {
			return err
		}
	}
	return nil
}

// padding writes P13's historical payload padding: CI evidence of integrated Work Items whose artifact bytes the
// database holds in artifact_blob, content-addressed.
func (f *fixture) padding() error {
	w := f.w
	for i := 0; i < paddingCount; i++ {
		if err := f.cmd("verification_evidence.record", func() error {
			b := stream(fmt.Sprintf("padding|%d|%d", f.seed, i), paddingBytes)
			s := sha256.Sum256(b)
			digest := hex.EncodeToString(s[:])
			if err := w.exec("INSERT INTO artifact_blob VALUES (?, ?, ?)", digest, len(b), b); err != nil {
				return err
			}
			a := map[string]any{"digest": digest, "size": len(b), "media_type": "application/octet-stream", "location": "sqlite:artifact_blob/" + digest,
				"access": "Factory database", "requirement": "REQUIRED", "retention": "Retained with the database"}
			return w.put(evidence(f, w, w.newID("evd"), "CI", "", f.wis[i%300], 7, a))
		}); err != nil {
			return err
		}
	}
	return nil
}

var validKinds = strings.Fields("package-revision attempt-result finding-review target-reconciliation")
