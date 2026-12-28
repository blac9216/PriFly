package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
)

// Each rule that refuses a write has its own error.
var (
	// ErrStoredCommand is returned for a command that already has a stored result.
	ErrStoredCommand = errors.New("the command already has a stored result")
	// ErrKind is returned for a record of a kind that this writer does not write.
	ErrKind = errors.New("this kind of record is not written here")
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
)

// Ref names one record, by its exact revision.
type Ref struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

// Command is the command that a write belongs to.
type Command struct {
	ID      string
	Actor   string // the authenticated actor's ID
	Attempt string // the Worker Attempt it came from, if any
	Route   string // that attempt's Route, if any
}

// Event is one Ledger event. The writer sets its position, cause and sequence.
type Event struct {
	ID, Type    string
	TypeVersion int64
	Subject     Ref
}

// Write is everything one command saves, in one transaction. Records are whole new
// revisions without their provenance.
type Write struct {
	Command Command
	Records []map[string]any
	Events  []Event
}

// Stored is a command's stored result.
type Stored struct {
	Sequence int64 // the application sequence of its transaction
	Result   []byte
}

// row is one record revision that passed every rule, ready to be written.
type row struct {
	Ref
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
// its records, then its events. It writes nothing. q must be the write transaction, because a
// decision made before the lock could be out of date.
func (w Write) decide(ctx context.Context, q queryer, schemas *Schemas) (int64, []row, error) {
	if _, found, err := stored(ctx, q, w.Command.ID); err != nil {
		return 0, nil, err
	} else if found {
		return 0, nil, fmt.Errorf("%s: %w", w.Command.ID, ErrStoredCommand)
	}
	if len(w.Events) == 0 {
		return 0, nil, ErrNoEvent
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
	var rows []row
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
		sum := sha256.Sum256(b)
		r := row{bytes: b, digest: hex.EncodeToString(sum[:])}
		err = json.Unmarshal(b, &r.Ref)
		return r, err
	}
	unnamed := map[Ref]bool{}
	for i, rec := range w.Records {
		r, err := add(rec)
		if err != nil {
			return 0, nil, fmt.Errorf("record %d: %w", i, err)
		}
		if r.Kind != "project" && r.Kind != "repository" {
			return 0, nil, fmt.Errorf("record %d, %s: %w", i, r.Kind, ErrKind)
		}
		current, err := currentRevision(ctx, q, r.ID)
		if err != nil {
			return 0, nil, err
		}
		if r.Revision != current+1 || unnamed[r.Ref] {
			return 0, nil, fmt.Errorf("%s revision %d, where %d is stored: %w", r.ID, r.Revision, current, ErrRevision)
		}
		unnamed[r.Ref] = true
		rows = append(rows, r)
	}
	seen := map[string]bool{}
	for i, e := range w.Events {
		r, err := add(map[string]any{"kind": "ledger_event", "schema_version": 1, "id": e.ID, "revision": 1,
			"event_type": e.Type, "event_type_version": e.TypeVersion, "subject": e.Subject.json(), "event_index": i})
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
	return seq, rows, nil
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
	return stored(ctx, d.db, command)
}
