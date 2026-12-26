package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"

	"github.com/blac9216/PriFly/internal/store"
)

// The R2 coordination record, versioned JSON with its own schema (coordination/coordination_record.1.json). Its
// bytes are canonical JSON, as a record's are, and are validated before every write and after every read.

//go:embed coordination
var coordinationFS embed.FS

const coordinationKey = "coordination.json"

// What the probe cannot know honestly: it is a qualification run, not a Factory, so no ownership epoch or
// lifecycle exists to record.
var coordinationUnknown = map[string]any{
	"generation":      "No Factory exists in a qualification run, so there is no ownership epoch to number",
	"lifecycle_state": "No Factory exists in a qualification run, so it has no lifecycle state",
}

func coordinationSchemas() (*store.Schemas, error) {
	return store.CompileSchemas(coordinationFS, "coordination")
}

// coordinationRecord is the record publishing the frontier at application sequence seq, restore position txid.
func coordinationRecord(st *runState, seq int64, txid string) map[string]any {
	return map[string]any{"kind": "coordination_record", "schema_version": 1,
		"factory": map[string]any{"id": st.Factory, "scope": "QUALIFICATION_RUN"}, "generation": "UNKNOWN", "lifecycle_state": "UNKNOWN",
		"published_application_sequence": seq, "restore_position": map[string]any{"txid": txid},
		"replica":     map[string]any{"adapter": "litestream " + litestreamVersion, "lineage": st.Lineage, "bucket_ref": st.BucketRef, "prefix": st.Prefix},
		"predecessor": nil, "unknown": coordinationUnknown}
}

func encodeCoordination(rec map[string]any) ([]byte, error) {
	b, err := store.Canonical(rec)
	if err != nil {
		return nil, err
	}
	_, err = decodeCoordination(b)
	return b, err
}

// coordination is what the probe reads back from a coordination record.
type coordination struct {
	Factory  struct{ ID string }
	Sequence int64                 `json:"published_application_sequence"`
	Position struct{ TXID string } `json:"restore_position"`
	Replica  struct{ Lineage string }
	Receipt  *struct {
		Image         string `json:"image_sha256"`
		Lineage, TXID string
		First         int64 `json:"first_sequence"`
		Last          int64 `json:"last_sequence"`
		Members       []struct{}
	}
}

func decodeCoordination(b []byte) (*coordination, error) {
	s, err := coordinationSchemas()
	if err != nil {
		return nil, err
	}
	if err := s.ValidateRecord(b); err != nil {
		return nil, fmt.Errorf("coordination record: %w", err)
	}
	var c coordination
	if err := json.NewDecoder(bytes.NewReader(b)).Decode(&c); err != nil {
		return nil, err
	}
	// The receipt must be of the position that the record publishes, and a FULL one names that sequence alone. This
	// rule is the probe's own: the product will carry an older receipt on purpose, during a takeover.
	if r := c.Receipt; r != nil && (r.Lineage != c.Replica.Lineage || r.TXID != c.Position.TXID || r.Last != c.Sequence || r.Last-r.First+1 != int64(max(len(r.Members), 1))) {
		return nil, fmt.Errorf("coordination record: its receipt %+v is not of its lineage %s at sequence %d, TXID %s", *r, c.Replica.Lineage, c.Sequence, c.Position.TXID)
	}
	return &c, nil
}
