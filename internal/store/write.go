package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"
)

// Each rule that refuses a write has its own error. A refused write leaves no trace.
var (
	// ErrStoredCommand is returned for a command that already has a stored result.
	ErrStoredCommand = errors.New("the command already has a stored result")
	// ErrKind is returned for a record of a kind that only the writer itself makes.
	ErrKind = errors.New("the writer makes this kind of record itself")
	// ErrProvenance is returned for a record that brings its own provenance.
	ErrProvenance = errors.New("a record's provenance is the writer's to set")
	// ErrRevision is returned for a revision that does not follow the current one.
	ErrRevision = errors.New("the revision does not follow the current one")
	// ErrImmutable is returned for an event whose ID is already stored.
	ErrImmutable = errors.New("an immutable record has one revision only")
	// ErrNoEvent is returned for a write with no event.
	ErrNoEvent = errors.New("a write needs at least one event")
	// ErrUnnamed is returned for a changed record that no event names at its new revision.
	ErrUnnamed = errors.New("no event names this change")
	// ErrRejected is returned for a rejected command that changes a record or saves a name.
	ErrRejected = errors.New("a rejected command changes no record and saves no name")
	// ErrBody is returned for a report, a binding's result, or evidence whose body the database
	// should hold, when that body is missing or does not match, and for a body that no such record names.
	ErrBody = errors.New("the body is not the one its record names")
	// ErrStatement is returned when a size statement names a Work Item that is not its attempt's.
	ErrStatement = errors.New("the size statement's Work Item is not its attempt's")
	// ErrBound is returned for a later revision that changes a value which its kind keeps.
	ErrBound = errors.New("a later revision changes a bound value")
	// ErrStep is returned for a step that may not follow the stored one.
	ErrStep = errors.New("this step does not follow the stored one")
	// ErrReference is returned when a record or the command names a record, or a revision of
	// one, that is not stored, or states another digest for it. A kind that has no table yet, such as an actor, is
	// not checked, but no attempt, Finding or event can be about one.
	ErrReference = errors.New("a reference names nothing")
	// ErrUnclear is returned when the commit itself fails: the write may or may not have
	// taken effect. Result with the command's ID settles it.
	ErrUnclear = errors.New("the outcome of the commit is unclear")
)

// Ref names one record, by its exact revision.
type Ref struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

// Command is what a stored command result says about its command. The disposition, the
// records changed, the revision and the provenance are the writer's.
type Command struct {
	ID, Type      string
	TypeVersion   int64
	Actor         string // the authenticated actor's ID
	Attempt       string // the Worker Attempt it came from, if any
	Route         string // that attempt's Route, if any
	Correlation   string
	RequestDigest string
	Cause         *Ref // the command or event that caused it, if any; its revision is not stored
	Target        *Ref // the record and revision it was aimed at, if any
}

// Rejection is why a command was rejected for good.
type Rejection struct{ Reason, Detail, NextAction string }

// Event is one Ledger event. The writer sets its position, cause and sequence.
type Event struct {
	ID, Type    string
	TypeVersion int64
	Subject     Ref
}

// Write is everything one command saves, in one transaction. Records are whole new
// revisions without their provenance. Bodies are what the database itself is to hold: the messages of
// reports and of bindings' results, and evidence whose location is "sqlite:artifact_blob/" and its digest.
type Write struct {
	Command  Command
	Rejected *Rejection // nil: the command is RELEASED
	Records  []map[string]any
	Bodies   [][]byte
	Proofs   []Artifact // of each external artifact that a record needs, unless an earlier write had it
	Events   []Event
	Names    []Name
	Receipt  *Receipt // of the publication before this command
	Audit    *Audit   // the last one that passed
}

// Receipt is the proof of one publication, by the update that made it. A write stores it, whatever becomes of its command,
// and storing it again changes nothing.
type Receipt struct {
	Update               string
	Generation, Sequence int64
	Body                 []byte // JSON
}

// auditTime sorts as the times do.
const auditTime = "2006-01-02T15:04:05.000000000Z"

// Audit is a full restore of a published position that matched. It is stored as a Receipt is.
type Audit struct {
	Position uint64
	Image    string // its digest
	At       time.Time
	Held     time.Time // since when saving was held until then, if it was
}

// Name says which record a revision of something outside Factory became, such as a file. A name and
// revision are saved once, so two records can't stand for the same thing.
type Name struct {
	Name     string
	Revision int64
	Digest   string // of a file, "" for words
	ID       string
}

// Named returns what a revision of a name became, without an ID if nothing did, and the name's newest revision.
func (v *View) Named(ctx context.Context, name string, revision int64) (n Name, newest int64, err error) {
	n.Name, n.Revision = name, revision
	return n, newest, v.db.QueryRowContext(ctx, `SELECT coalesce(max(revision), 0), coalesce(max(digest) FILTER (WHERE revision = ?1), ''),
		coalesce(max(record_id) FILTER (WHERE revision = ?1), '') FROM record_name WHERE name = ?2`, revision, name).Scan(&newest, &n.Digest, &n.ID)
}

// Stored is a command's stored result.
type Stored struct {
	Sequence int64 // the application sequence of its transaction
	Result   []byte
}

// row is one record revision that passed every rule, ready to be written.
type row struct {
	Ref
	value  any // the decoded record
	bytes  []byte
	digest string
}

// queryer is a connection, inside or outside a transaction.
type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func named(kind, id string) map[string]any { return map[string]any{"kind": kind, "id": id} }

// json is the reference as a record holds it.
func (r Ref) json() map[string]any {
	return map[string]any{"kind": r.Kind, "id": r.ID, "revision": r.Revision}
}

// decide checks w against every rule and the state that q sees, and returns what to write:
// the command's result, its records, then its events. It writes nothing. q must be the write
// transaction, because a decision made before the lock could be out of date.
func (w Write) decide(ctx context.Context, q queryer, schemas *Schemas) (int64, []row, error) {
	if _, found, err := stored(ctx, q, w.Command.ID); err != nil {
		return 0, nil, err
	} else if found {
		return 0, nil, fmt.Errorf("%s: %w", w.Command.ID, ErrStoredCommand)
	}
	if len(w.Events) == 0 {
		return 0, nil, ErrNoEvent
	}
	if w.Rejected != nil && len(w.Records)+len(w.Names) != 0 {
		return 0, nil, ErrRejected
	}
	var seq int64
	if err := q.QueryRowContext(ctx, "SELECT coalesce(max(sequence), 0) + 1 FROM application_transaction").Scan(&seq); err != nil {
		return 0, nil, err
	}
	provenance := map[string]any{"actor": named("actor", w.Command.Actor), "causation": named("command_result", w.Command.ID), "application_sequence": seq}
	if w.Command.Attempt != "" {
		provenance["worker_attempt"] = named("worker_attempt", w.Command.Attempt)
	}
	if w.Command.Route != "" {
		provenance["route"] = named("route", w.Command.Route)
	}
	rows := make([]row, 1, 1+len(w.Records)+len(w.Events)) // the first is the result's
	add := func(rec map[string]any) (row, error) {
		if _, brought := rec["provenance"]; brought {
			return row{}, ErrProvenance
		}
		full := map[string]any{"provenance": provenance}
		maps.Copy(full, rec)
		b, err := Canonical(full)
		if err != nil {
			return row{}, err
		}
		if err := schemas.ValidateRecord(b); err != nil {
			return row{}, err
		}
		r := row{bytes: b, digest: digestOf(b)}
		if err := json.Unmarshal(b, &r.Ref); err != nil {
			return row{}, err
		}
		if r.value, err = decodeRecord(b); err != nil {
			return row{}, err
		}
		// These tables take only stored records, so without this check the commit would fail, each time.
		var named []any
		if k := recordKinds[r.Kind]; slices.Contains(k.columns, field{"subject_id", "subject/id"}) {
			named = []any{at(r.value, "subject")}
		} else if r.Kind == "work_item_dependency" {
			named = []any{at(r.value, "prerequisite")}
		} else if r.Kind == "delivery_baseline" {
			named, _ = at(r.value, "members").([]any)
		}
		for _, one := range named {
			kind, _ := at(one, "kind").(string)
			if _, tabled := recordKinds[kind]; kind != "" && !tabled {
				return row{}, fmt.Errorf("%s names a %s, a kind that has no table: %w", r.ID, kind, ErrReference)
			}
		}
		return r, nil
	}
	handed, claimed := map[string]int{}, map[string]bool{}
	for _, b := range w.Bodies {
		handed[digestOf(b)] = len(b)
	}
	written, unnamed := map[Ref]bool{}, map[Ref]bool{}
	for i, rec := range w.Records {
		r, err := add(rec)
		if err != nil {
			return 0, nil, fmt.Errorf("record %d: %w", i, err)
		}
		k := recordKinds[r.Kind]
		if k.own {
			return 0, nil, fmt.Errorf("record %d, %s: %w", i, r.Kind, ErrKind)
		}
		if err := claim(ctx, q, r, handed, claimed); err != nil {
			return 0, nil, fmt.Errorf("%s: %w", r.ID, err)
		}
		current, err := currentRevision(ctx, q, r.ID)
		if err != nil {
			return 0, nil, err
		}
		if r.Revision != current+1 || written[r.Ref] {
			return 0, nil, fmt.Errorf("%s revision %d, where %d is stored: %w", r.ID, r.Revision, current, ErrRevision)
		}
		if (k.adds != "" || k.steps != nil) && current > 0 {
			if err := keeps(ctx, q, r, k); err != nil {
				return 0, nil, fmt.Errorf("%s revision %d: %w", r.ID, r.Revision, err)
			}
		}
		written[r.Ref] = true
		if !k.exempt {
			unnamed[r.Ref] = true
		}
		rows = append(rows, r)
	}
	seen := map[string]bool{}
	for i, e := range w.Events {
		r, err := add(e.record(i))
		if err != nil {
			return 0, nil, fmt.Errorf("event %d: %w", i, err)
		}
		current, err := currentRevision(ctx, q, e.ID)
		if err != nil {
			return 0, nil, err
		}
		if current != 0 || seen[e.ID] {
			return 0, nil, fmt.Errorf("%s: %w", e.ID, ErrImmutable)
		}
		seen[e.ID] = true
		delete(unnamed, e.Subject)
		rows = append(rows, r)
	}
	for ref := range unnamed {
		return 0, nil, fmt.Errorf("%s revision %d: %w", ref.ID, ref.Revision, ErrUnnamed)
	}
	if err := proved(ctx, q, rows[1:], w.Proofs, handed, claimed); err != nil {
		return 0, nil, err
	}
	for d := range handed {
		if !claimed[d] {
			return 0, nil, fmt.Errorf("no record names body %s: %w", d, ErrBody)
		}
	}
	var err error
	if rows[0], err = add(w.result(rows[1:])); err != nil {
		return 0, nil, fmt.Errorf("command result: %w", err)
	}
	return seq, rows, nil
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// keeps refuses a revision that differs from the one before it in more than the members that it may add.
func keeps(ctx context.Context, q queryer, r row, k recordKind) error {
	var b []byte
	if err := q.QueryRowContext(ctx, "SELECT c.bytes FROM record_revision r JOIN record_content c ON c.digest = r.content WHERE r.record_id = ? AND r.revision = ?",
		r.ID, r.Revision-1).Scan(&b); err != nil {
		return err
	}
	before, err := decodeRecord(b)
	if err != nil {
		return err
	}
	was, is, adds := before.(map[string]any), r.value.(map[string]any), []string{k.adds}
	if k.steps != nil {
		from, _ := was["step"].(string)
		to, _ := is["step"].(string)
		adds = k.steps[to].adds
		// That a container is gone proves nothing if it was never seen running.
		if !slices.Contains(k.steps[to].after, from) || len(adds) > 0 && was[adds[0]] != nil || to == "ENDED" && is["exit"] == "GONE" && was["started"] == nil {
			return fmt.Errorf("%s after %s: %w", to, from, ErrStep)
		}
	}
	for name := range is {
		if _, there := was[name]; !there && !slices.Contains(adds, name) {
			return ErrBound
		}
	}
	for name, v := range was {
		if name != "revision" && name != "provenance" && (name != "step" || k.steps == nil) && !reflect.DeepEqual(v, is[name]) {
			return ErrBound
		}
	}
	return nil
}

func (e Event) record(index int) map[string]any {
	return map[string]any{"kind": "ledger_event", "schema_version": 1, "id": e.ID, "revision": 1,
		"event_type": e.Type, "event_type_version": e.TypeVersion, "subject": e.Subject.json(), "event_index": index}
}

// result is the command's result record.
func (w Write) result(changed []row) map[string]any {
	c := w.Command
	rec := map[string]any{"kind": "command_result", "schema_version": 1, "id": c.ID, "revision": 1, "command_type": c.Type,
		"command_type_version": c.TypeVersion, "correlation": c.Correlation, "request_digest": c.RequestDigest}
	if c.Cause != nil {
		rec["causation"] = named(c.Cause.Kind, c.Cause.ID)
	}
	if c.Target != nil {
		rec["target"] = c.Target.json()
	}
	if r := w.Rejected; r != nil {
		rec["disposition"], rec["rejected"] = "REJECTED", map[string]any{"reason": r.Reason, "detail": r.Detail, "next_action": r.NextAction}
		return rec
	}
	refs := make([]any, len(changed))
	for i, r := range changed {
		refs[i] = r.json()
	}
	rec["disposition"], rec["released"] = "RELEASED", map[string]any{"changed": refs}
	return rec
}

// currentRevision is the record's current revision, or 0.
func currentRevision(ctx context.Context, q queryer, id string) (n int64, err error) {
	return n, q.QueryRowContext(ctx, "SELECT coalesce(max(revision), 0) FROM record_revision WHERE record_id = ?", id).Scan(&n)
}

func stored(ctx context.Context, q queryer, command string) (s Stored, found bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT r.application_sequence, c.bytes FROM command_result f
		JOIN record_revision r ON r.record_id = f.id AND r.revision = f.revision
		JOIN record_content c ON c.digest = r.content WHERE f.id = ?`, command).Scan(&s.Sequence, &s.Result)
	if errors.Is(err, sql.ErrNoRows) {
		return Stored{}, false, nil
	}
	return s, err == nil, err
}

// Result returns the stored result of a command, and whether there is one. A stored result is
// final. RELEASED here does not mean published: the caller decides what a reader may see.
func (d *DB) Result(ctx context.Context, command string) (Stored, bool, error) {
	return stored(ctx, d.read, command)
}

// Write saves everything in w in one transaction, and returns its application sequence and
// its result. It refuses a write that breaks a rule, and then nothing of it is saved. After
// ErrUnclear, only Result can tell whether it was saved.
//
// One Write runs at a time; the others wait. The database's lock keeps each one whole even if
// a second process writes to the same file, but that there is only one is not checked here.
func (d *DB) Write(ctx context.Context, w Write) (s Stored, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("write command %s: %w", w.Command.ID, err)
		}
	}()
	conn, err := d.write.Conn(ctx)
	if err != nil {
		return Stored{}, err
	}
	defer conn.Close()
	saved := false
	defer func() { // a panic comes through here too
		if saved {
			return
		}
		if _, e := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); e != nil {
			// Discard it: while it is still in the transaction, no other write could begin.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	// IMMEDIATE waits for Litestream's lock. A transaction that reads first cannot wait.
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return Stored{}, err
	}
	seq, rows, err := w.decide(ctx, conn, d.schemas)
	if err != nil {
		return Stored{}, err
	}
	d.at("begin")
	if err := d.save(ctx, conn, w.Command.ID, seq, rows, w.Bodies, w.Receipt, w.Audit); err != nil {
		return Stored{}, err
	}
	for _, n := range w.Names {
		if _, err := conn.ExecContext(ctx, "INSERT INTO record_name VALUES (?, ?, ?, ?, ?)", n.Name, n.Revision, n.Digest, n.ID, seq); err != nil {
			return Stored{}, fmt.Errorf("name %q: %w", n.Name, err)
		}
	}
	for _, r := range rows {
		if err := refers(ctx, conn, r.value); err != nil {
			return Stored{}, fmt.Errorf("%s: %w", r.ID, err)
		}
		if err := r.stated(ctx, conn); err != nil {
			return Stored{}, fmt.Errorf("%s: %w", r.ID, err)
		}
	}
	d.at("references")
	if err := d.commit(context.WithoutCancel(ctx), conn); err != nil {
		return Stored{}, fmt.Errorf("%w: %w", ErrUnclear, err)
	}
	saved = true
	d.at("commit")
	return Stored{seq, rows[0].bytes}, nil
}

func commitNow(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, "COMMIT")
	return err
}

// save writes the rows. The foreign keys are checked at the commit, so the order is free.
func (d *DB) save(ctx context.Context, conn *sql.Conn, command string, seq int64, rows []row, bodies [][]byte, p *Receipt, a *Audit) error {
	exec := func(query string, args ...any) error {
		_, err := conn.ExecContext(ctx, query, args...)
		return err
	}
	if err := exec("INSERT INTO application_transaction (sequence, command_id) VALUES (?, ?)", seq, command); err != nil {
		return err
	}
	d.at("sequence")
	if p != nil {
		if err := exec("INSERT INTO publication_receipt VALUES (?, ?, ?, ?, ?) ON CONFLICT (update_id) DO NOTHING", p.Update, p.Generation, p.Sequence, string(p.Body), seq); err != nil {
			return err
		}
		d.at("receipt")
	}
	if a != nil {
		var held any
		if !a.Held.IsZero() {
			held = a.Held.UTC().Format(auditTime)
		}
		if err := exec("INSERT INTO publication_audit VALUES (?, ?, ?, ?, ?) ON CONFLICT (finished_at) DO NOTHING", a.At.UTC().Format(auditTime), int64(a.Position), a.Image, held, seq); err != nil {
			return err
		}
		d.at("audit")
	}
	for _, b := range bodies {
		if err := exec("INSERT INTO artifact_blob (digest, size, bytes) VALUES (?, ?, ?) ON CONFLICT (digest) DO NOTHING", digestOf(b), len(b), b); err != nil {
			return err
		}
	}
	for _, r := range rows {
		if err := exec("INSERT INTO record_content (digest, kind, schema_version, bytes) VALUES (?, ?, ?, ?)",
			r.digest, r.Kind, at(r.value, "schema_version"), r.bytes); err != nil {
			return err
		}
		if err := exec("INSERT INTO record_revision (record_id, revision, kind, content, application_sequence) VALUES (?, ?, ?, ?, ?)",
			r.ID, r.Revision, r.Kind, r.digest, seq); err != nil {
			return err
		}
		d.at("history of a " + r.Kind)
		if err := errors.Join(r.current(exec), r.pin(exec, seq)); err != nil {
			return err
		}
		d.at("current row of a " + r.Kind)
	}
	return nil
}

// claim checks the body that r names, if the database is to hold one, and marks it as named.
// The body is handed in with the write, or an earlier command stored it.
func claim(ctx context.Context, q queryer, r row, handed map[string]int, named map[string]bool) error {
	a, held := r.held()
	if !held {
		return nil
	}
	if err := inside(ctx, q, a, handed); err != nil {
		return err
	}
	named[a.Digest] = true
	return nil
}

// inside checks that the database holds a's bytes, or gets them with this write.
func inside(ctx context.Context, q queryer, a Artifact, handed map[string]int) error {
	size, ok := handed[a.Digest]
	if !ok {
		if err := q.QueryRowContext(ctx, "SELECT size FROM artifact_blob WHERE digest = ?", a.Digest).Scan(&size); errors.Is(err, sql.ErrNoRows) {
			return ErrBody
		} else if err != nil {
			return err
		}
	}
	if a.Location != blobs+a.Digest || a.Size != int64(size) {
		return ErrBody
	}
	return nil
}

// stated refuses a size statement about another Work Item than its attempt's, whether the row is
// the statement or a later revision of the attempt.
func (r row) stated(ctx context.Context, q queryer) error {
	var attempt any
	switch r.Kind {
	case "worker_attempt":
		attempt = r.ID
	case "attempt_report":
		attempt = at(r.value, "worker_attempt/id")
	default:
		return nil
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM worker_attempt a JOIN attempt_report r ON r.worker_attempt_id = a.id
		WHERE a.id = ? AND r.report_type = 'SIZE_STATEMENT' AND r.work_item_id IS NOT a.work_item_id`, attempt).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return ErrStatement
	}
	return nil
}

// refers refuses a value that names, at any depth, a record or a revision that is not stored, or
// states a digest beside the name which is not that of the revision's bytes.
// It asks once the rows are in, so the records of one write may name each other. It cannot ask
// about a kind that has no table: whoever adds the table to recordKinds gets the check with it.
func refers(ctx context.Context, q queryer, value any) error {
	var parts []any
	switch v := value.(type) {
	case []any:
		parts = v
	case map[string]any:
		for name, part := range v {
			if name != "divided_from" { // may name a Work Item that was never in this Factory
				parts = append(parts, part)
			}
		}
		kind, _ := v["kind"].(string)
		if _, tabled := recordKinds[kind]; tabled {
			var n int
			if err := q.QueryRowContext(ctx, "SELECT count(*) FROM record_revision WHERE record_id = ?1 AND (?2 IS NULL OR revision = ?2) AND (?3 IS NULL OR content = ?3)", v["id"], v["revision"], v["digest"]).Scan(&n); err != nil {
				return err
			} else if n == 0 {
				return fmt.Errorf("%v revision %v: %w", v["id"], v["revision"], ErrReference)
			}
		}
	}
	for _, p := range parts {
		if err := refers(ctx, q, p); err != nil {
			return err
		}
	}
	return nil
}
