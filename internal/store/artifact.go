package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrUnproved is returned for a record that needs an external artifact which nobody has proved to
// be stored, or whose place holds another one, and for a proof that no record needs.
var ErrUnproved = errors.New("the artifact is not proved to be stored")

// Artifact is one artifact in external storage, as a record names it. In Write.Proofs it says that
// the caller read exactly these bytes back from that place, which cannot be checked here.
type Artifact struct {
	Digest, Location string
	Size             int64
}

// Needs lists, once each, the external artifacts that the records of w require. A place that an
// earlier write proved is listed too: only Write can know that. A malformed record has none, and
// Write refuses it.
func (w Write) Needs() (out []Artifact) {
	for _, rec := range w.Records {
		if b, err := Canonical(rec); err == nil {
			v, _ := decodeRecord(b)
			external, _ := required(v)
			out = append(out, external...)
		}
	}
	slices.SortFunc(out, func(a, b Artifact) int {
		return strings.Compare(fmt.Sprint(a.Location, a.Digest, a.Size), fmt.Sprint(b.Location, b.Digest, b.Size))
	})
	return slices.Compact(out)
}

// required lists the REQUIRED artifacts that a decoded record names, at any depth: those in
// external storage, and those whose bytes the database itself holds. An OPTIONAL one is never
// waited for, proved or pinned.
func required(value any) (external, held []Artifact) {
	var parts []any
	switch v := value.(type) {
	case []any:
		parts = v
	case map[string]any:
		if a := artifact(v); v["requirement"] == "REQUIRED" && strings.HasPrefix(a.Location, blobs) {
			return nil, []Artifact{a}
		} else if v["requirement"] == "REQUIRED" && a.Location != "" {
			return []Artifact{a}, nil
		}
		for _, part := range v {
			parts = append(parts, part)
		}
	}
	for _, part := range parts {
		e, h := required(part)
		external, held = append(external, e...), append(held, h...)
	}
	return external, held
}

// artifact is what a decoded artifact reference says.
func artifact(ref any) (a Artifact) {
	a.Digest, _ = at(ref, "digest").(string)
	a.Location, _ = at(ref, "location").(string)
	n, _ := at(ref, "size").(json.Number)
	a.Size, _ = n.Int64() // Canonical has refused one that does not fit
	return a
}

// proved refuses rows that require an artifact which is not known to be stored: an external one
// needs a proof, from this write or an earlier one, and one inside the database its bytes. A
// place holds one artifact for ever, so another one there is refused, also with a proof.
func proved(ctx context.Context, q queryer, rows []row, proofs []Artifact, handed map[string]int, claimed map[string]bool) error {
	used, known := map[Artifact]bool{}, map[string]Artifact{}
	for _, r := range rows {
		external, held := required(r.value)
		for _, a := range held {
			if err := inside(ctx, q, a, handed); err != nil {
				return fmt.Errorf("%s needs %q: %w", r.ID, a.Location, err)
			}
			claimed[a.Digest] = true
		}
		for _, a := range external {
			there, seen := known[a.Location]
			if !seen {
				there.Location = a.Location
				err := q.QueryRowContext(ctx, "SELECT digest, size FROM artifact WHERE location = ?", a.Location).Scan(&there.Digest, &there.Size)
				if errors.Is(err, sql.ErrNoRows) && slices.Contains(proofs, a) {
					there, err = a, nil
				}
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				known[a.Location] = there
			}
			if there != a {
				return fmt.Errorf("%s needs %s at %q: %w", r.ID, a.Digest, a.Location, ErrUnproved)
			}
			used[a] = true
		}
	}
	for _, p := range proofs {
		if !used[p] {
			return fmt.Errorf("no record needs %s at %q: %w", p.Digest, p.Location, ErrUnproved)
		}
	}
	return nil
}

// pin saves which external artifacts the row requires.
func (r row) pin(exec func(string, ...any) error, seq int64) error {
	external, _ := required(r.value)
	for _, a := range external {
		if err := exec("INSERT INTO artifact (location, digest, size, application_sequence) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING", a.Location, a.Digest, a.Size, seq); err != nil {
			return err
		}
		if err := exec("INSERT INTO artifact_pin (record_id, revision, location) VALUES (?, ?, ?) ON CONFLICT DO NOTHING", r.ID, r.Revision, a.Location); err != nil {
			return err
		}
	}
	return nil
}
