//go:build !race

// The tests that generate the P13 fixture. A fixture takes about 20 s to generate, and several minutes under the
// race detector, so these run without it: tests/qualification/early_publication/test-probe.sh runs them, and
// "go test -race ./..." leaves them out.

package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/store"
)

// The golden identity and size of seed 9216 under the pinned driver. A change to the migration, the provenance
// table, the records or the generator moves it, and so must be a new generatorVersion.
const (
	goldenGenerator = "prifly-q13-p13/v2:sha256:223346da5903d69e983dc3c3429d8087287406be998144e443a5d1f430e92f5f"
	goldenSize      = 52908032
)

var shared struct {
	once            sync.Once
	dir, generator  string
	size            int64
	err             error
	started, finish time.Time
}

func TestMain(m *testing.M) {
	code := m.Run()
	if shared.dir != "" {
		os.RemoveAll(shared.dir)
	}
	os.Exit(code)
}

// fixtureCopy is a new directory holding a copy of seed 9216's fixture database, lineage testLineage.
func fixtureCopy(t *testing.T) string {
	t.Helper()
	shared.once.Do(func() {
		if shared.dir, shared.err = os.MkdirTemp("", "q13-fixture"); shared.err != nil {
			return
		}
		shared.started = time.Now().UTC()
		shared.generator, shared.size, shared.err = generate(filepath.Join(shared.dir, "q13.db"), 9216, testLineage, time.Now())
		shared.finish = time.Now().UTC()
	})
	if shared.err != nil {
		t.Fatal(shared.err)
	}
	dir := t.TempDir()
	src, err := os.Open(filepath.Join(shared.dir, "q13.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.Create(filepath.Join(dir, "q13.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	return dir
}

func query(t *testing.T, db *sql.DB, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func openCopy(t *testing.T) (string, *sql.DB) {
	t.Helper()
	dir := fixtureCopy(t)
	db, err := openDB(filepath.Join(dir, "q13.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return dir, db
}

func TestFixtureIsTheP13WorkloadAndReproducible(t *testing.T) {
	dir, db := openCopy(t)
	if shared.generator != goldenGenerator || shared.size != goldenSize {
		t.Fatalf("seed 9216 gives %s at %d bytes, not the recorded identity", shared.generator, shared.size)
	}
	if shared.size < dbMinBytes || shared.size > dbMaxInitial {
		t.Fatalf("%d bytes, outside 48-52 MiB", shared.size)
	}
	g2, s2, err := generate(filepath.Join(t.TempDir(), "q13.db"), 9216, strings.Repeat("e", 32), time.Now())
	if err != nil || g2 != shared.generator || s2 != shared.size {
		t.Fatalf("same seed, another lineage and another application time: %s %d %v", g2, s2, err)
	}
	if _, _, err := generate(filepath.Join(dir, "q13.db"), 9216, testLineage, time.Now()); err == nil {
		t.Fatal("generating over an existing database succeeded")
	}
	for q, want := range map[string]int64{
		"SELECT count(*) FROM work_item":                                                                                500,
		"SELECT count(*) FROM work_item WHERE state = 'INTEGRATED'":                                                     300,
		"SELECT count(*) FROM work_item WHERE state = 'PROPOSED'":                                                       50,
		"SELECT count(*) FROM work_item WHERE state = 'READY'":                                                          150,
		"SELECT count(*) FROM work_item_dependency":                                                                     100,
		"SELECT count(DISTINCT work_item_id) FROM work_item_dependency":                                                 100,
		"SELECT count(*) FROM work_item_dependency d JOIN work_item w ON w.id = d.work_item_id WHERE w.state = 'READY'": 100,
		// every prerequisite is an eligible item: READY, not integrated, with no prerequisite of its own
		`SELECT count(*) FROM work_item_dependency d JOIN work_item p ON p.id = d.prerequisite_id
		  WHERE p.state = 'READY' AND p.revision = d.prerequisite_revision AND p.id NOT IN (SELECT work_item_id FROM work_item_dependency)`: 100,
		"SELECT count(*) FROM finding":                                               1000,
		"SELECT count(*) FROM finding WHERE treatment = 'AWAITING_TRIAGE'":           200,
		"SELECT count(*) FROM finding WHERE treatment = 'RESOLVED'":                  800,
		"SELECT count(*) FROM review_result_finding":                                 1000,
		"SELECT count(*) FROM review_result WHERE verdict = 'APPROVED'":              300,
		"SELECT count(*) FROM validation_target WHERE state = 'VALIDATED'":           100,
		"SELECT count(*) FROM record_revision WHERE kind = 'validation_target'":      100,
		"SELECT count(*) FROM ledger_event":                                          10000,
		"SELECT count(*) FROM artifact_blob":                                         paddingRecords,
		"SELECT count(*) FROM artifact_blob WHERE size != 65536":                     0,
		"SELECT count(*) FROM verification_evidence WHERE inline_digest IS NOT NULL": paddingRecords,
		"SELECT count(*) FROM package_annotation":                                    annotations,
		"SELECT count(*) FROM worker_attempt WHERE state = 'TERMINATED'":             600,
		"SELECT count(*) FROM work_item_requirement":                                 500,
		"SELECT count(*) FROM delivery_baseline_member":                              requirements,
		"SELECT count(*) FROM project":                                               1,
		"SELECT count(*) FROM repository":                                            1,
		"SELECT count(*) FROM pragma_foreign_key_check":                              0,
		"SELECT max(sequence) FROM application_transaction":                          6830,
		"SELECT count(*) FROM application_transaction":                               6830,
	} {
		if got := query(t, db, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	var generator, lineage string
	var seed, fixtureSeq int64
	if err := db.QueryRow("SELECT generator, seed, lineage, fixture_sequence FROM q13_fixture_provenance").Scan(&generator, &seed, &lineage, &fixtureSeq); err != nil ||
		generator != goldenGenerator || seed != 9216 || lineage != testLineage || fixtureSeq != 6830 {
		t.Errorf("provenance %s %d %s %d %v", generator, seed, lineage, fixtureSeq, err)
	}
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode %q %v, want wal", mode, err)
	}
	if s, fk := query(t, db, "PRAGMA synchronous"), query(t, db, "PRAGMA foreign_keys"); s != 2 || fk != 1 {
		t.Errorf("synchronous %d foreign_keys %d, want FULL (2) and on", s, fk)
	}
}

// IDs are P18's typed random-format IDs, drawn from the seed's stream: the first project ID is the stream's first
// "prj" ID, and another seed draws others.
func TestFixtureIDsComeFromTheSeed(t *testing.T) {
	_, db := openCopy(t)
	var project string
	_ = db.QueryRow("SELECT id FROM project").Scan(&project)
	if want := seededIDs(9216)("prj"); project != want {
		t.Fatalf("project %s, want the seed's first ID %s", project, want)
	}
	if seededIDs(9217)("prj") == project {
		t.Fatal("another seed draws the same ID")
	}
	if n := query(t, db, `SELECT count(*) FROM record_revision WHERE length(record_id) - instr(record_id, '_') != 32`); n != 0 {
		t.Fatalf("%d record IDs are not <prefix>_<32 hex>", n)
	}
}

// The fixture's schema is the migration's plus exactly the declared provenance table.
func TestFixtureSchemaIsTheMigrationPlusTheProvenanceTable(t *testing.T) {
	_, db := openCopy(t)
	ref, err := openDB(filepath.Join(t.TempDir(), "ref.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	lin, _ := store.Lineage()
	if _, err := store.ApplyDisposable(context.Background(), ref, lin, "test", time.Now); err != nil {
		t.Fatal(err)
	}
	migration, _ := store.Fingerprint(context.Background(), ref)
	if _, err := ref.Exec(provenanceDDL); err != nil {
		t.Fatal(err)
	}
	want, _ := store.Fingerprint(context.Background(), ref)
	got, err := store.Fingerprint(context.Background(), db)
	if err != nil || got != want || got == migration {
		t.Fatalf("fixture schema %s (%v), want migration plus provenance %s (migration alone %s)", got, err, want, migration)
	}
}

// The migration ledger row (ADR-0020 §6) records the lineage's migration, its checksum, the real application time,
// the Factory version the probe declares and the baseline.
func TestFixtureMigrationLedgerRow(t *testing.T) {
	_, db := openCopy(t)
	lin, _ := store.Lineage()
	var id, sum, at, version, baseline string
	if n := query(t, db, "SELECT count(*) FROM schema_migration"); n != int64(len(lin)) || n != 1 {
		t.Fatalf("%d ledger rows", n)
	}
	if err := db.QueryRow("SELECT id, checksum, applied_at, factory_version, baseline FROM schema_migration").Scan(&id, &sum, &at, &version, &baseline); err != nil {
		t.Fatal(err)
	}
	applied, err := time.Parse(time.RFC3339Nano, at)
	if id != lin[0].ID || sum != lin[0].Checksum || err != nil || applied.Before(shared.started) || applied.After(shared.finish) ||
		version != "none: Q13 qualification probe prifly-q13-p13/v2" || baseline != store.Baseline {
		t.Fatalf("ledger row %s %s %s (%v, generated %s..%s) %q %s", id, sum, at, err, shared.started, shared.finish, version, baseline)
	}
}

// Every record the generator wrote is canonical JSON valid against its family's schema and stored under its
// digest, and each application transaction carries one Ledger event per record revision it wrote.
func TestEveryFixtureRecordValidates(t *testing.T) {
	_, db := openCopy(t)
	s, err := store.RecordSchemas()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT digest, kind, bytes FROM record_content")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var digest, kind string
		var b []byte
		if err := rows.Scan(&digest, &kind, &b); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != digest || !strings.Contains(string(b), `"kind":"`+kind+`"`) {
			t.Fatalf("record %s (%s) is not stored under its digest and kind", digest, kind)
		}
		if err := s.ValidateRecord(b); err != nil {
			t.Fatalf("record %s: %v", digest, err)
		}
		n++
	}
	if n != int(query(t, db, "SELECT count(*) FROM record_revision")) || n != 26780 {
		t.Fatalf("%d records validated", n)
	}
	if bad := query(t, db, `SELECT count(*) FROM application_transaction t WHERE
		(SELECT count(*) FROM ledger_event e WHERE e.application_sequence = t.sequence) !=
		max(1, (SELECT count(*) FROM record_revision r WHERE r.application_sequence = t.sequence AND r.kind NOT IN ('ledger_event', 'command_result')))`); bad != 0 {
		t.Fatalf("%d application transactions without one Ledger event per record revision", bad)
	}
}

func TestGeneratorRefusesASizeOutsideTheFixture(t *testing.T) {
	defer func(n int) { paddingCount = n }(paddingCount)
	for _, n := range []int{0, paddingRecords + 40} { // 44 MiB and 53 MiB: neither inside 48-52 MiB
		paddingCount = n
		if _, size, err := generate(filepath.Join(t.TempDir(), "q13.db"), 9216, testLineage, time.Now()); err == nil {
			t.Fatalf("a %d-byte database was accepted", size)
		}
	}
}

// fixtureRun is a run over a fixture copy, at the fixture's last sequence.
func fixtureRun(t *testing.T) *runState {
	dir := fixtureCopy(t)
	return &runState{Run: 1, Dir: dir, Lineage: testLineage, Seed: 9216, FixtureSeq: 6830, BucketRef: "bucket:example", Prefix: "p/"}
}

func stagePayload(st *runState, n int64, kind string, size int64) string {
	sum := sha256.Sum256(payload(st.Seed, int(n), kind, int(size)))
	_ = st.stage(&pending{N: n, Kind: kind, PayloadSha256: hex.EncodeToString(sum[:]), PayloadBytes: size})
	return hex.EncodeToString(sum[:])
}

// P13's attempt results in schedule order, 20 published one by one and then the burst's three in every grouping: none
// fails, no more than two attempts are ever unfinished, and no attempt moves twice in one group.
func TestGroupKeepsTwoUnfinishedAttemptsAndNeverStartsAPendingOne(t *testing.T) {
	for _, burst := range [][]int{{3}, {1, 2}, {2, 1}, {1, 1, 1}} {
		st := fixtureRun(t)
		db, _ := openDB(filepath.Join(st.Dir, "q13.db"))
		st.Published = &position{}
		n := int64(2)
		for _, size := range append(slices.Repeat([]int{1}, 20), burst...) {
			var ns []string
			for range size {
				stagePayload(st, n, "attempt-result", 1<<20)
				ns, n = append(ns, fmt.Sprint(n)), n+4
			}
			first := st.Published.Seq + 1
			if out, err := group(st, []string{fmt.Sprint(first), strings.Join(ns, ",")}); err != nil || len(st.Members) != size {
				t.Fatalf("burst %v, commands %v: %v %v", burst, ns, out, err)
			}
			if got := query(t, db, "SELECT count(*) FROM worker_attempt WHERE state <> 'TERMINATED'"); got > 2 {
				t.Fatalf("burst %v, commands %v: %d unfinished attempts", burst, ns, got)
			}
			if got := query(t, db, `SELECT count(*) - count(DISTINCT record_id) FROM record_revision WHERE kind = 'worker_attempt'
				AND application_sequence >= ?`, 6830+first); got != 0 {
				t.Fatalf("burst %v, commands %v: %d attempts moved twice", burst, ns, got)
			}
			st.Published, st.Members = &position{Seq: first + int64(size) - 1}, nil
		}
		db.Close()
	}
}

// A second attempt starts on a Work Item of its own: command 50 would pick command 1's again if that were still a
// candidate, and command 49 needs the last candidate that is left.
func TestGroupStartsEachAttemptOnItsOwnWorkItem(t *testing.T) {
	for _, n := range []int64{50, 49} {
		st := fixtureRun(t)
		st.Published = &position{}
		stagePayload(st, 1, "attempt-result", 1<<20)
		stagePayload(st, n, "attempt-result", 1<<20)
		out, err := group(st, []string{"1", fmt.Sprintf("1,%d", n)})
		db, _ := openDB(filepath.Join(st.Dir, "q13.db"))
		if got := query(t, db, "SELECT count(DISTINCT work_item_id) FROM worker_attempt WHERE state <> 'TERMINATED'"); err != nil || len(st.Members) != 2 || got != 2 {
			t.Errorf("commands 1 and %d: %v %v, on %d Work Items", n, out, err, got)
		}
		db.Close()
	}
}

// Two uploads and a lane step that finish together, each through its own verb: every upload's result and the lane's saved
// state are kept, and the two commands then commit in one group, each with its own artifact. In odd rounds the uploads
// finish just after the lane has saved, having read the state from before it.
func TestUploadsBesideALaneStep(t *testing.T) {
	st, root := fixtureRun(t), t.TempDir()
	st.Bucket, st.Published = "b", &position{}
	t.Setenv("Q13_PROBE_STATE", root)
	var waiting atomic.Int32 // uploads held at their read-back until gate closes
	var gate chan struct{}
	var objects sync.Map
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			objects.Store(r.URL.Path, b)
			return
		}
		waiting.Add(1)
		<-gate
		b, _ := objects.Load(r.URL.Path)
		_, _ = w.Write(b.([]byte))
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	g := newGateway(&meter{}, upstream{endpoint: u, region: "auto", keyID: "KID", secret: "SECRET"}, "b", "p/", up.Client(), t.Logf)
	srv := serveGateway(g)
	defer srv.Close()
	serveControl(t, g, st.Dir, t.Logf)
	if err := errors.Join(st.save(), os.WriteFile(filepath.Join(root, "run1"), []byte(st.Dir), 0o600),
		os.WriteFile(filepath.Join(st.Dir, "port"), []byte(srv.URL[strings.LastIndex(srv.URL, ":")+1:]), 0o600)); err != nil {
		t.Fatal(err)
	}
	step := func(verb, args string) map[string]any {
		out, err := metered(verb, strings.Fields("1 "+args+" 1000000 9 9"))
		if err != nil {
			t.Errorf("%s %s: %v", verb, args, err)
		}
		return out
	}
	settle := func(members int) { // the lane's saved state holds its members; publish them, as the later verbs do
		got, err := loadState(st.Dir)
		if err != nil || len(got.Members) != members {
			t.Fatalf("saved state %+v (%v), want %d members", got, err, members)
		}
		got.Published, got.Members = &position{Seq: got.Published.Seq + int64(members)}, nil
		_ = got.save()
	}
	db, _ := openDB(filepath.Join(st.Dir, "q13.db"))
	defer db.Close()
	defer func() { commitTx = (*sql.Tx).Commit }()
	for i := range int64(8) {
		waiting.Store(0)
		gate = make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		seq, n := 3*i+1, 2*i+1
		var wg sync.WaitGroup
		var outs [2]map[string]any
		wg.Go(func() { outs[0] = step("artifact", fmt.Sprint(n, " package-revision 65536")) })
		wg.Go(func() { outs[1] = step("artifact", fmt.Sprint(n+1, " finding-review 16384")) })
		if !within(func() bool { return waiting.Load() == 2 }) {
			t.Error("the uploads did not reach their read-back")
		}
		commitTx = func(tx *sql.Tx) error {
			if i%2 == 0 {
				release()
			}
			return tx.Commit()
		}
		lane := step("group", fmt.Sprint(seq, " 0"))
		release()
		wg.Wait()
		settle(1)
		step("group", fmt.Sprintf("%d %d,%d", seq+1, n, n+1))
		settle(2)
		for k, o := range outs {
			if o["bytes"] != []int64{65536, 16384}[k] || o["requests"] != int64(2) || lane["requests"] != int64(0) {
				t.Errorf("round %d: upload %d reports %v beside a lane step's %v", i, k, o, lane)
			}
			if got, err := payloadAt(db, 6831+seq+int64(k)); err != nil || got != o["payloadSha256"] {
				t.Errorf("round %d: command %d recorded artifact %s (%v), want its own %v", i, n+int64(k), got, err, o["payloadSha256"])
			}
		}
	}
}

// The members, their sequences and the receipt follow the order given. A later commit whose result is unclear fails
// the step and stops the run, though the members before it have committed.
func TestGroupFollowsTheGivenOrderAndStopsAfterEarlierMembers(t *testing.T) {
	defer func() { commitTx = (*sql.Tx).Commit }()
	for _, unclear := range []bool{false, true} {
		st := fixtureRun(t)
		st.Published = &position{}
		_ = os.WriteFile(filepath.Join(st.Dir, "litestream.yml"), nil, 0o600)
		sums := map[int64]string{}
		for n, kind := range map[int64]string{1: "package-revision", 2: "finding-review", 3: "target-reconciliation"} {
			sums[n] = stagePayload(st, n, kind, 16384)
		}
		commits := 0
		commitTx = func(tx *sql.Tx) error {
			if commits++; unclear && commits == 3 {
				return errors.Join(errors.New("I/O"), tx.Commit())
			}
			return tx.Commit()
		}
		out, err := group(st, []string{"1", "3,1,2"})
		if unclear {
			if !errors.Is(err, errUnclear) || out != nil || len(st.Members) != 2 {
				t.Errorf("an unclear third commit: %v %v, %d members", out, err, len(st.Members))
			}
			refusesLaterSteps(t, st, errUnclear)
			continue
		}
		if err != nil || len(st.Members) != 3 {
			t.Fatalf("group: %v %v, %d members", out, err, len(st.Members))
		}
		r, err := receipt(st, &position{Seq: 3}, st.Members)
		if err != nil {
			t.Fatal(err)
		}
		db, _ := openDB(filepath.Join(st.Dir, "q13.db"))
		defer db.Close()
		for i, n := range []int64{3, 1, 2} {
			seq := st.FixtureSeq + int64(i) + 1
			sum, _ := payloadAt(db, seq)
			result, _ := resultAt(db, seq)
			c, m := out["commands"].([]any)[i].(map[string]any), r["members"].([]any)[i].(map[string]any)
			if sum != sums[n] || c["n"] != n || c["seq"] != int64(i+1) || result == "" || m["result_sha256"] != result {
				t.Errorf("place %d: %v, receipt %v, want command %d with result %s", i+1, c, m, n, result)
			}
		}
	}
}

// Each kind in publication.json has one recorded rule, and the group path follows it. Here no record counts as
// published, and two Worker Attempts are unfinished: a kind that needs a published record must find none to move, and
// any other must commit twice, the second time on what the first left.
func TestPredecessorRulesAreWhatTheGroupPathDoes(t *testing.T) {
	var proc struct{ Mix []struct{ Kind string } }
	b, err := os.ReadFile("../publication.json")
	if err := errors.Join(err, json.Unmarshal(b, &proc)); err != nil {
		t.Fatal(err)
	}
	if len(proc.Mix) != 4 || len(predecessors) != 4 {
		t.Fatalf("%d kinds, %d rules", len(proc.Mix), len(predecessors))
	}
	st, seq := fixtureRun(t), int64(1)
	do := func(kind string, n int64) error {
		stagePayload(st, n, kind, 16384)
		_, _, err := apply(st, seq, n, 0)
		if err == nil {
			seq++
		}
		return err
	}
	if err := errors.Join(do("attempt-result", 1), do("attempt-result", 2)); err != nil {
		t.Fatal(err)
	}
	for _, m := range proc.Mix {
		rule, ok := predecessors[m.Kind]
		if !ok || rule.Rule == "" {
			t.Errorf("%s has no rule", m.Kind)
		}
		for _, n := range []int64{3, 3 + annotations} { // package-revision: the same annotation both times
			if err := do(m.Kind, n); rule.Published != errors.Is(err, errNoCandidate) || !rule.Published && err != nil {
				t.Errorf("%s, command %d: %v; its rule: %+v", m.Kind, n, err, rule)
			}
		}
	}
	db, _ := openDB(filepath.Join(st.Dir, "q13.db"))
	defer db.Close()
	for kind, want := range map[string]int64{"package_annotation": 1, "finding": 2, "validation_target": 2} {
		if got := query(t, db, "SELECT count(DISTINCT record_id) FROM record_revision WHERE kind = ? AND application_sequence > ?", kind, st.FixtureSeq); got != want {
			t.Errorf("%d records of %s moved, want %d", got, kind, want)
		}
	}
}

func TestCommitAppliesOneSequenceAfterAnother(t *testing.T) {
	st := fixtureRun(t)
	path := filepath.Join(st.Dir, "q13.db")
	if _, err := commit(st, []string{"1", "1"}); err == nil {
		t.Fatal("a command committed with no uploaded artifact")
	}
	stagePayload(st, 1, "package-revision", 262144)
	if _, err := commit(st, []string{"1", "2"}); err == nil {
		t.Fatal("command 2 committed with command 1's artifact")
	}
	if _, err := commit(st, []string{"2", "1"}); err == nil {
		t.Fatal("sequence 2 committed onto sequence 0")
	}
	db, _ := openDB(path)
	defer db.Close()
	fixtureToken, err := stateToken(db)
	if err != nil {
		t.Fatal(err)
	}
	var results []map[string]any
	sums := map[int64]string{}
	commands := []struct {
		n    int64
		kind string
		size int64
	}{{1, "package-revision", 262144}, {0, "", 0}, {2, "attempt-result", 1 << 20}, {3, "finding-review", 65536}, {4, "target-reconciliation", 16384}, {5, "attempt-result", 1 << 20}}
	for seq, c := range commands { // every artifact is staged before the first commit; each command records its own
		if c.n > 0 {
			sums[int64(seq+1)] = stagePayload(st, c.n, c.kind, c.size)
		}
	}
	for seq, c := range commands {
		out, err := commit(st, []string{fmt.Sprint(seq + 1), fmt.Sprint(c.n)})
		if err != nil {
			t.Fatalf("sequence %d: %v", seq+1, err)
		}
		results = append(results, out)
	}
	if _, err := commit(st, []string{"6", "5"}); err == nil {
		t.Fatal("sequence 6 committed twice")
	}
	// Commands chain through a renewal: the renewal keeps the token, the next command moves it.
	r := results
	if r[0]["before"] != fixtureToken || r[0]["after"] == r[0]["before"] || r[1]["before"] != r[0]["after"] || r[1]["after"] != r[1]["before"] ||
		r[2]["before"] != r[0]["after"] || r[2]["after"] == r[2]["before"] || r[3]["before"] != r[2]["after"] {
		t.Fatalf("state chain %v", r)
	}
	if seq, fs, lineage, err := localState(path); err != nil || seq != 6 || fs != 6830 || lineage != testLineage {
		t.Fatalf("database at %d (fixture %d) %q %v", seq, fs, lineage, err)
	}
	for seq := int64(1); seq <= 6; seq++ { // each command's artifact reference, in Verification Evidence, at its sequence
		var got string
		var size int64
		err := db.QueryRow(`SELECT e.artifact_digest, e.artifact_size FROM verification_evidence e JOIN record_revision r ON r.record_id = e.id
			WHERE r.application_sequence = ?`, 6830+seq).Scan(&got, &size)
		if want := sums[seq]; (want == "") != (err == sql.ErrNoRows) || got != want {
			t.Errorf("sequence %d evidence %s %d %v, want %q", seq, got, size, err, want)
		}
	}
	var ann, annDigest string
	var annRev int64
	_ = db.QueryRow("SELECT id, revision FROM package_annotation ORDER BY id LIMIT 1").Scan(&ann, &annRev)
	_ = db.QueryRow(`SELECT json_extract(c.bytes, '$.package_digest') FROM record_revision r JOIN record_content c ON c.digest = r.content
		WHERE r.record_id = ? AND r.revision = 2`, ann).Scan(&annDigest)
	if annRev != 2 || annDigest != sums[1] {
		t.Errorf("package revision: annotation at revision %d digest %s", annRev, annDigest)
	}
	for q, want := range map[string]int64{
		"SELECT count(*) FROM worker_attempt WHERE state = 'RUNNING'":               1,
		"SELECT count(*) FROM worker_attempt":                                       601,
		"SELECT count(*) FROM finding WHERE treatment = 'HELD'":                     1,
		"SELECT count(*) FROM finding WHERE treatment = 'AWAITING_TRIAGE'":          199,
		"SELECT count(*) FROM validation_target WHERE state = 'PENDING_VALIDATION'": 1,
		"SELECT count(*) FROM application_transaction":                              6836,
		"SELECT count(*) FROM pragma_foreign_key_check":                             0,
		// one Ledger event per revision; the renewal's one event is on its own result
		"SELECT count(*) FROM ledger_event WHERE application_sequence > 6830":                                                                 2 + 1 + 2 + 2 + 2 + 2,
		"SELECT count(*) FROM ledger_event e JOIN command_result c ON c.id = e.subject_id WHERE c.command_type = 'qualification.grant.renew'": 1,
	} {
		if got := query(t, db, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	s, _ := store.RecordSchemas()
	rows, _ := db.Query("SELECT c.bytes FROM record_revision r JOIN record_content c ON c.digest = r.content WHERE r.application_sequence > 6830")
	defer rows.Close()
	for rows.Next() {
		var b []byte
		_ = rows.Scan(&b)
		if err := s.ValidateRecord(b); err != nil {
			t.Errorf("run-time record: %v", err)
		}
	}
	// A command that would leave the database over the in-run ceiling is refused and rolled back.
	defer func(c int64) { dbCeilingBytes = c }(dbCeilingBytes)
	dbCeilingBytes = dbMinBytes
	if _, err := commit(st, []string{"7", "0"}); err == nil {
		t.Fatal("a command over the database ceiling committed")
	}
	if seq, _, _, err := localState(path); err != nil || seq != 6 {
		t.Fatalf("after the refused command the database is at %d %v, want 6", seq, err)
	}
}

// Litestream writes to the database too (its _litestream_seq table), so a commit can meet another connection's
// write transaction. A commit takes the write lock before it reads the sequence, and waits for it within the busy
// timeout: a transaction that read first and then wrote could not wait, and failed at once with SQLITE_BUSY. The
// other writer keeps its lock until commit has reached BEGIN, and 100 ms more. Limitation: a preemption of commit
// between the hook and BEGIN longer than that 100 ms lets BEGIN find the lock already released.
func TestCommitWaitsForAnotherWriter(t *testing.T) {
	st := fixtureRun(t)
	other, err := openDB(filepath.Join(st.Dir, "q13.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Exec("CREATE TABLE writer (x)"); err != nil {
		t.Fatal(err)
	}
	conn, err := other.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "INSERT INTO writer VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	reached := make(chan struct{})
	beforeBegin = func() { close(reached) }
	defer func() { beforeBegin = func() {} }()
	done := make(chan error, 1)
	go func() {
		_, err := commit(st, []string{"1", "0"})
		done <- err
	}()
	select {
	case <-reached:
	case err := <-done:
		t.Fatalf("commit returned before it began its transaction: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("commit returned while another writer held the lock: %v", err)
	default:
	}
	if _, err := conn.ExecContext(context.Background(), "COMMIT"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("a commit beside another writer failed: %v", err)
	}
	if seq, _, _, err := localState(filepath.Join(st.Dir, "q13.db")); err != nil || seq != 1 {
		t.Fatalf("database at %d %v, want 1", seq, err)
	}
}

// coordinationServer serves one coordination record for restore to read.
func coordinationServer(t *testing.T, st *runState, body []byte) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/b/p/"+coordinationKey {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	st.Bucket = "b"
	if err := os.WriteFile(filepath.Join(st.Dir, "port"), []byte(u.Port()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreReadsTheRestoredDatabase(t *testing.T) {
	st := fixtureRun(t)
	st.Factory = "fac_" + strings.Repeat("1", 32)
	sum := stagePayload(st, 1, "attempt-result", 1<<20)
	if _, err := commit(st, []string{"1", "1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := commit(st, []string{"2", "0"}); err != nil {
		t.Fatal(err)
	}
	fakeRestore(t, st, st.Dir)
	good, _ := store.Canonical(coordinationRecord(st, 6831, "000000000000000b"))
	coordinationServer(t, st, good)
	out, err := restore(st, []string{"2", "000000000000000b"})
	if err != nil || out["restoreTxid"] != "000000000000000b" || out["restoredSeq"] != int64(2) || out["integrity"] != "ok" || out["restoredPayloadSha256"] != "none" {
		t.Fatalf("restore of a renewal %v %v", out, err)
	}
	// The restored database at sequence 1: its command's artifact digest.
	other := fixtureRun(t)
	other.Factory = st.Factory
	stagePayload(other, 1, "attempt-result", 1<<20)
	if _, err := commit(other, []string{"1", "1"}); err != nil {
		t.Fatal(err)
	}
	fakeRestore(t, st, other.Dir)
	if out, err := restore(st, []string{"1", "000000000000000b"}); err != nil || out["restoredSeq"] != int64(1) || out["restoredPayloadSha256"] != sum || out["integrity"] != "ok" {
		t.Fatalf("restore of command 1 %v %v", out, err)
	}
	st.Lineage = strings.Repeat("f", 32)
	coordinationServer(t, st, good)
	if out, err := restore(st, []string{"1", "000000000000000b"}); err != nil || out["integrity"] != "lineage "+testLineage {
		t.Fatalf("a restore of another lineage reads integrity %v (%v)", out["integrity"], err)
	}
	st.Lineage = testLineage
	otherLineage := map[string]any{}
	for k, v := range coordinationRecord(st, 6831, "000000000000000b") {
		otherLineage[k] = v
	}
	otherLineage["replica"] = map[string]any{"adapter": "litestream 0.5.20", "lineage": strings.Repeat("f", 32), "bucket_ref": "bucket:example", "prefix": "p/"}
	b, _ := store.Canonical(otherLineage)
	coordinationServer(t, st, b)
	if out, err := restore(st, []string{"1", "000000000000000b"}); err != nil || out["integrity"] != "coordination record lineage "+strings.Repeat("f", 32) {
		t.Fatalf("a coordination record of another lineage reads integrity %v (%v)", out["integrity"], err)
	}
	coordinationServer(t, st, []byte(`{"kind":"coordination_record"}`))
	if _, err := restore(st, []string{"1", "000000000000000b"}); err == nil {
		t.Fatal("a restore beside a coordination record its schema refuses succeeded")
	}
	coordinationServer(t, st, good)
	if _, err := restore(st, []string{"1", "B"}); err == nil {
		t.Fatal("a malformed TXID was restored")
	}
	if left, _ := filepath.Glob(filepath.Join(st.Dir, "restore-*")); len(left) != 0 {
		t.Fatalf("restored files left behind: %v", left)
	}
}
