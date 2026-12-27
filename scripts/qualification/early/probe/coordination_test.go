package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/store"
)

// canonicalOf re-encodes a decoded JSON record as canonical bytes, with receipt r unless r is nil.
func canonicalOf(t *testing.T, raw json.RawMessage, r map[string]any) []byte {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v map[string]any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	if r != nil {
		v["receipt"] = r
	}
	b, err := store.Canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// testReceipt is the receipt of st's fixture at a position.
func testReceipt(t *testing.T, st *runState, txid uint64) map[string]any {
	t.Helper()
	st.Dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(st.Dir, "litestream.yml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := receipt(st, &position{0, txid, strings.Repeat("a", 64)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The coordination record's schema fixtures: each valid record is accepted, and each adverse one is refused by
// the schema (not for its encoding, and not only by the Go decoding after it).
func TestCoordinationRecordFixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/coordination_record.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Valid   []json.RawMessage
		Adverse []struct {
			Name   string
			Record json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	if len(fx.Valid) != 4 || len(fx.Adverse) != 70 {
		t.Fatalf("%d valid and %d adverse fixtures, want 4 and 70", len(fx.Valid), len(fx.Adverse))
	}
	s, err := coordinationSchemas()
	if err != nil {
		t.Fatal(err)
	}
	// The records are written without their receipt, which receipt_test.go covers. Each valid one needs it.
	r := testReceipt(t, &runState{Lineage: testLineage, FixtureSeq: 6830}, 0x2a)
	for i, v := range fx.Valid {
		if _, err := decodeCoordination(canonicalOf(t, v, r)); err != nil {
			t.Errorf("valid %d refused: %v", i, err)
		}
		if err := s.ValidateRecord(canonicalOf(t, v, nil)); err == nil || !strings.Contains(err.Error(), "receipt") {
			t.Errorf("valid %d without its receipt: %v, want it refused", i, err)
		}
	}
	// The schema itself must refuse each adverse record: decodeCoordination's struct decoding would also refuse
	// a field of the wrong JSON type, which would leave the schema's own type rules unpinned.
	for _, a := range fx.Adverse {
		err := s.ValidateRecord(canonicalOf(t, a.Record, r))
		if err == nil || errors.Is(err, store.ErrNotCanonical) {
			t.Errorf("adverse %q: %v", a.Name, err)
		}
	}
	if _, err := decodeCoordination(append(canonicalOf(t, fx.Valid[0], r), ' ')); !errors.Is(err, store.ErrNotCanonical) {
		t.Errorf("non-canonical bytes: %v", err)
	}
}

// The probe's record declares its Factory identity a per-run qualification identity and records the generation
// and lifecycle state as UNKNOWN, with exactly those two reasons; it names the run's replica and no predecessor.
func TestCoordinationRecordNamesWhatItCannotKnow(t *testing.T) {
	st := &runState{Factory: "fac_" + testLineage, Lineage: testLineage, BucketRef: "bucket:example", Prefix: "q13/run1/", FixtureSeq: 7}
	rec := coordinationRecord(st, 7, "000000000000002a")
	rec["receipt"] = testReceipt(t, st, 0x2a)
	receipt, _ := store.Canonical(rec["receipt"])
	b, err := encodeCoordination(rec)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := `{"factory":{"id":"fac_` + testLineage + `","scope":"QUALIFICATION_RUN"},"generation":"UNKNOWN","kind":"coordination_record",` +
		`"lifecycle_state":"UNKNOWN","predecessor":null,"published_application_sequence":7,"receipt":` + string(receipt) + `,` +
		`"replica":{"adapter":"litestream 0.5.20","bucket_ref":"bucket:example","lineage":"` + testLineage + `","prefix":"q13/run1/"},` +
		`"restore_position":{"txid":"000000000000002a"},"schema_version":1,` +
		`"unknown":{"generation":"No Factory exists in a qualification run, so there is no ownership epoch to number",` +
		`"lifecycle_state":"No Factory exists in a qualification run, so it has no lifecycle state"}}`
	if string(b) != want {
		t.Fatalf("coordination record\n%s\nwant\n%s", b, want)
	}
	c, err := decodeCoordination(b)
	if err != nil || c.Sequence != 7 || c.Position.TXID != "000000000000002a" || c.Replica.Lineage != testLineage || c.Factory.ID != st.Factory {
		t.Fatalf("decoded %+v %v", c, err)
	}
}
