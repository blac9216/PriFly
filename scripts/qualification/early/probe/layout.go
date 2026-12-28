package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"

	"github.com/blac9216/PriFly/internal/store"
)

// The probe writes only Item L's layout (#414: internal/store's migration lineage and record schemas) plus the
// one declared fixture-provenance table below, which is outside the product migration. Every record goes through
// writer.put: canonical JSON bytes, validated against the family's JSON Schema, stored by content digest, with its
// revision row and its family's index row. Each command is one application transaction: its records, one Ledger
// event per record revision it wrote (PRD §21.7: stable ID, type/version, subject, actor, causation, ordered
// position), its command result and its application_transaction row.

// provenanceDDL is the probe's only DDL: the generator's own provenance (P13 identity, seed), the replica lineage
// the restore check reads back, and the application sequence the fixture ends at, which the runner's sequence
// numbers count from. One row.
const provenanceDDL = `CREATE TABLE q13_fixture_provenance (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  generator TEXT NOT NULL CHECK (generator <> ''),
  seed INTEGER NOT NULL,
  lineage TEXT NOT NULL CHECK (lineage <> ''),
  fixture_sequence INTEGER NOT NULL CHECK (fixture_sequence >= 1)
) STRICT`

// ctxKinds are records the fixture's references name that have no table in Item L's layout (an actor, a Route,
// policies, envelopes, a verification plan): each is one ID per seed, the same in the fixture and at run time.
var ctxKinds = map[string]string{"actor": "act", "route": "rte", "lane": "lan", "implementation_envelope": "ien",
	"execution_envelope": "xen", "policy": "pol", "rubric_profile": "rbp", "planning_record": "plr", "phase_release": "phr",
	"review_package": "pkg", "goal": "gol", "constraint": "cst", "validation_environment": "ven", "verification_plan": "vpl",
	"design_baseline": "dsb"}

func ctxID(seed int64, kind string) string {
	s := sha256.Sum256([]byte(fmt.Sprintf("context|%s|%d|%s", generatorVersion, seed, kind)))
	return ctxKinds[kind] + "_" + hex.EncodeToString(s[:16])
}

// seededIDs draws P18 typed IDs (<prefix>_<32 lowercase hex>) from the seed's stream, so the fixture is
// reproducible; randomIDs draws them from the entropy source, for run-time records.
func seededIDs(seed int64) func(string) string {
	i := 0
	return func(prefix string) string {
		i++
		s := sha256.Sum256([]byte(fmt.Sprintf("id|%s|%d|%d", generatorVersion, seed, i)))
		return prefix + "_" + hex.EncodeToString(s[:16])
	}
}

func randomID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand.Read does not fail on Linux
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// measuredLineage is the first migration alone: the layout that Q13 is measured on. Later
// migrations change neither the fixture nor its recorded identity.
func measuredLineage() ([]store.Migration, error) {
	lin, err := store.Lineage()
	if err != nil {
		return nil, err
	}
	return lin[:1], nil
}

type writer struct {
	tx      *sql.Tx
	schemas *store.Schemas
	h       hash.Hash // the generator identity; nil at run time
	newID   func(string) string
	seed    int64
	seq     int64  // the application sequence of the open command
	cmd     string // its command result's ID
	at      string // its observation time
	written []map[string]any
	queued  []queued
	stmts   map[string]*sql.Stmt
}

// queued is a validated record revision waiting for its command's end.
type queued struct {
	rec    map[string]any
	bytes  []byte
	digest string
}

func newWriter(tx *sql.Tx, seed int64, h hash.Hash, newID func(string) string) (*writer, error) {
	s, err := store.RecordSchemas()
	if err != nil {
		return nil, err
	}
	w := &writer{tx: tx, schemas: s, h: h, newID: newID, seed: seed, stmts: map[string]*sql.Stmt{}}
	return w, tx.QueryRow("SELECT coalesce(max(sequence), 0) FROM application_transaction").Scan(&w.seq)
}

// exec runs one statement, and binds it and its arguments into the generator identity (a []byte argument by its
// SHA-256).
func (w *writer) exec(q string, args ...any) error {
	if w.h != nil {
		fmt.Fprintf(w.h, "%s", q)
		for _, a := range args {
			if b, blob := a.([]byte); blob {
				s := sha256.Sum256(b)
				a = "blob:" + hex.EncodeToString(s[:])
			}
			fmt.Fprintf(w.h, "|%v", a)
		}
		w.h.Write([]byte("\n"))
	}
	st := w.stmts[q]
	if st == nil {
		var err error
		if st, err = w.tx.Prepare(q); err != nil {
			return err
		}
		w.stmts[q] = st
	}
	_, err := st.Exec(args...)
	return err
}

func ref(id, kind string) map[string]any { return map[string]any{"id": id, "kind": kind} }
func rref(id, kind string, rev int64) map[string]any {
	return map[string]any{"id": id, "kind": kind, "revision": rev}
}
func (w *writer) ctx(kind string) map[string]any { return ref(ctxID(w.seed, kind), kind) }
func (w *writer) ctxRev(kind string) map[string]any {
	return rref(ctxID(w.seed, kind), kind, 1)
}

// begin opens the next command: the records put before end carry its sequence and causation.
func (w *writer) begin(at string) {
	w.seq++
	w.cmd, w.at, w.written, w.queued = w.newID("cmd"), at, nil, nil
}

func (w *writer) provenance() map[string]any {
	return map[string]any{"actor": w.ctx("actor"), "causation": ref(w.cmd, "command_result"), "application_sequence": w.seq}
}

func num(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}

func field(rec map[string]any, path ...string) any {
	var v any = rec
	for _, p := range path {
		m, _ := v.(map[string]any)
		v = m[p]
	}
	return v
}

func idAt(rec map[string]any, path ...string) any {
	if s, ok := field(rec, append(path, "id")...).(string); ok {
		return s
	}
	return nil
}

func list(v any) []any {
	switch l := v.(type) {
	case []any:
		return l
	case []map[string]any:
		out := make([]any, len(l))
		for i, x := range l {
			out[i] = x
		}
		return out
	}
	return nil
}

// put validates one record revision's canonical bytes and queues it for the command's end, which writes it.
func (w *writer) put(rec map[string]any) error {
	b, err := store.Canonical(rec)
	if err != nil {
		return err
	}
	if err := w.schemas.ValidateRecord(b); err != nil {
		return fmt.Errorf("%s %v: %w", rec["kind"], rec["id"], err)
	}
	s := sha256.Sum256(b)
	w.queued = append(w.queued, queued{rec, b, hex.EncodeToString(s[:])})
	// end reads written before it puts the command's Ledger events and its result, so those never name
	// themselves.
	w.written = append(w.written, rref(rec["id"].(string), rec["kind"].(string), num(rec["revision"])))
	return nil
}

// flush writes the command's queued records: every content row; then the application transaction, the command
// result's revision row and its family row, which reference each other in a cycle; then each other record's
// revision and family rows in order. The deferred foreign keys are all satisfied after the cycle closes, so no
// later parent insert finds a violation outstanding and scans its children for one.
func (w *writer) flush() error {
	for _, q := range w.queued {
		if err := w.exec("INSERT INTO record_content VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING", q.digest, q.rec["kind"], num(q.rec["schema_version"]), q.bytes); err != nil {
			return err
		}
	}
	cmd := w.queued[len(w.queued)-1]
	if err := w.exec("INSERT INTO application_transaction VALUES (?, ?)", w.seq, w.cmd); err != nil {
		return err
	}
	for _, q := range append([]queued{cmd}, w.queued[:len(w.queued)-1]...) {
		kind, id, rev := q.rec["kind"].(string), q.rec["id"].(string), num(q.rec["revision"])
		if err := w.exec("INSERT INTO record_revision VALUES (?, ?, ?, ?, ?)", id, rev, kind, q.digest, w.seq); err != nil {
			return err
		}
		if err := w.family(kind, id, rev, q.rec); err != nil {
			return fmt.Errorf("%s %s: %w", kind, id, err)
		}
	}
	w.queued = nil
	return nil
}

func (w *writer) upsert(table string, cols string, vals ...any) error {
	c := strings.Split(cols, " ")
	set := make([]string, 0, len(c))
	for _, x := range c[1:] {
		set = append(set, x+" = excluded."+x)
	}
	return w.exec(fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (id) DO UPDATE SET %s", table, strings.Join(c, ", "),
		strings.TrimSuffix(strings.Repeat("?, ", len(c)), ", "), strings.Join(set, ", ")), vals...)
}

// family writes the record's index row: identity, current revision, exact references and state, as the migration
// declares them for its family.
func (w *writer) family(kind, id string, rev int64, r map[string]any) error {
	switch kind {
	case "project":
		return w.upsert(kind, "id revision", id, rev)
	case "repository", "requirement", "validation_target", "package_annotation":
		cols, vals := "id revision project_id", []any{id, rev, idAt(r, "project")}
		if kind == "validation_target" {
			cols, vals = cols+" state", append(vals, r["state"])
		}
		return w.upsert(kind, cols, vals...)
	case "delivery_baseline":
		if err := w.upsert(kind, "id revision project_id predecessor_id", id, rev, idAt(r, "project"), idAt(r, "predecessor")); err != nil {
			return err
		}
		for _, m := range list(r["members"]) {
			m := m.(map[string]any)
			if err := w.exec("INSERT INTO delivery_baseline_member VALUES (?, ?, ?)", id, m["id"], num(m["revision"])); err != nil {
				return err
			}
		}
		return nil
	case "work_item":
		if err := w.upsert(kind, "id revision project_id repository_id delivery_baseline_id state", id, rev, idAt(r, "project"),
			idAt(r, "repository"), idAt(r, "delivery_baseline"), r["state"]); err != nil {
			return err
		}
		if err := w.exec("DELETE FROM work_item_requirement WHERE work_item_id = ?", id); err != nil {
			return err
		}
		for _, q := range list(r["requirements"]) {
			q := q.(map[string]any)
			if err := w.exec("INSERT INTO work_item_requirement VALUES (?, ?, ?)", id, q["id"], num(q["revision"])); err != nil {
				return err
			}
		}
		return nil
	case "work_item_dependency":
		return w.upsert(kind, "id revision work_item_id prerequisite_id prerequisite_revision", id, rev, idAt(r, "work_item"),
			idAt(r, "prerequisite"), num(field(r, "prerequisite", "revision")))
	case "worker_attempt":
		return w.upsert(kind, "id revision job_id work_item_id predecessor_id state terminal_result", id, rev, idAt(r, "job"),
			idAt(r, "work_item"), idAt(r, "predecessor"), r["state"], r["terminal_result"])
	case "review_result":
		if err := w.upsert(kind, "id revision work_item_id review_attempt_id round verdict", id, rev, idAt(r, "work_item"),
			idAt(r, "attempt"), num(r["round"]), r["verdict"]); err != nil {
			return err
		}
		for _, f := range list(r["findings"]) {
			if err := w.exec("INSERT INTO review_result_finding VALUES (?, ?)", id, f.(map[string]any)["id"]); err != nil {
				return err
			}
		}
		return nil
	case "finding":
		return w.upsert(kind, "id revision project_id subject_id subject_revision producing_attempt_id source_event_id proposal treatment work_item_id duplicate_of_id",
			id, rev, idAt(r, "project"), idAt(r, "subject"), num(field(r, "subject", "revision")), idAt(r, "producer", "worker_attempt"),
			idAt(r, "producer", "source_event"), r["proposal"], r["treatment"], idAt(r, "work_item"), idAt(r, "duplicate_of"))
	case "verification_evidence":
		// inline_digest is set when the fixture holds the artifact's bytes in artifact_blob (its location says so).
		var inline any
		if strings.HasPrefix(field(r, "artifact", "location").(string), "sqlite:artifact_blob/") {
			inline = field(r, "artifact", "digest")
		}
		return w.upsert(kind, "id revision project_id work_item_id worker_attempt_id artifact_digest artifact_size inline_digest", id, rev,
			idAt(r, "project"), idAt(r, "subject", "work_item"), idAt(r, "producer", "worker_attempt"), field(r, "artifact", "digest"),
			num(field(r, "artifact", "size")), inline)
	case "command_result":
		return w.upsert(kind, "id revision command_type command_type_version disposition", id, rev, r["command_type"], num(r["command_type_version"]), r["disposition"])
	case "ledger_event":
		return w.exec("INSERT INTO ledger_event VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", id, rev, w.seq, num(r["event_index"]), r["event_type"],
			num(r["event_type_version"]), idAt(r, "subject"), num(field(r, "subject", "revision")), idAt(r, "provenance", "actor"), w.cmd)
	}
	return fmt.Errorf("no family table for kind %q", kind)
}

// end closes the command: one Ledger event per record revision it wrote, in order (a command that wrote none, a
// renewal, records one event on its own result), then its released command result and application transaction.
func (w *writer) end(commandType, correlation, request string) error {
	subjects := w.written
	if len(subjects) == 0 {
		subjects = []map[string]any{rref(w.cmd, "command_result", 1)}
	}
	changed := append([]any{}, list(w.written)...)
	for i, s := range subjects {
		verb := "revised"
		if num(s["revision"]) == 1 {
			verb = "created"
		}
		if s["kind"] == "command_result" {
			verb = "released"
		}
		evt := map[string]any{"kind": "ledger_event", "schema_version": 1, "id": w.newID("evt"), "revision": 1, "provenance": w.provenance(),
			"event_type": s["kind"].(string) + "." + verb, "event_type_version": 1, "subject": s, "event_index": i}
		if err := w.put(evt); err != nil {
			return err
		}
		changed = append(changed, rref(evt["id"].(string), "ledger_event", 1))
	}
	sum := sha256.Sum256([]byte(request))
	cmd := map[string]any{"kind": "command_result", "schema_version": 1, "id": w.cmd, "revision": 1, "provenance": w.provenance(),
		"command_type": commandType, "command_type_version": 1, "correlation": correlation, "request_digest": hex.EncodeToString(sum[:]),
		"disposition": "RELEASED", "released": map[string]any{"changed": changed}}
	if err := w.put(cmd); err != nil {
		return err
	}
	return w.flush()
}

// current reads the bytes of a record's current revision, as its family row names it.
func (w *writer) current(table, id string) (map[string]any, error) {
	var b []byte
	err := w.tx.QueryRow(`SELECT c.bytes FROM `+table+` f JOIN record_revision r ON r.record_id = f.id AND r.revision = f.revision
		JOIN record_content c ON c.digest = r.content WHERE f.id = ?`, id).Scan(&b)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", table, id, err)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var rec map[string]any
	return rec, d.Decode(&rec)
}

// revise writes the next revision of rec with this command's provenance, after change.
func (w *writer) revise(rec map[string]any, change func(map[string]any)) error {
	change(rec)
	rec["revision"], rec["provenance"] = num(rec["revision"])+1, w.provenance()
	return w.put(rec)
}

var errNoCandidate = errors.New("no record left for this command kind")
