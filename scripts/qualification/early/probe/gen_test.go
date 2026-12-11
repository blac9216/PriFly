package main

import (
	"bytes"
	"crypto/sha256"
	"path/filepath"
	"testing"
)

func TestFixtureIsTheP13WorkloadAndReproducible(t *testing.T) {
	dir := t.TempDir()
	g1, s1, err := generate(filepath.Join(dir, "a.db"), 9216, "lineage-a")
	if err != nil {
		t.Fatal(err)
	}
	g2, s2, err := generate(filepath.Join(dir, "b.db"), 9216, "lineage-b")
	if err != nil {
		t.Fatal(err)
	}
	if g1 != g2 || s1 != s2 {
		t.Fatalf("same seed, different identity: %s %d / %s %d", g1, s1, g2, s2)
	}
	// Golden: seed 9216's identity and size under the pinned driver. A change to the schema (an index or a
	// constraint dropped), the rows or the generator moves it, and so must be a new generatorVersion.
	if g1 != "prifly-q13-p13/v1:sha256:80fac85ae71ebb6382551df1be3d47cfb0da0c36b23a55d59fcf2b5a786428dc" || s1 != 52453376 {
		t.Fatalf("seed 9216 gives %s at %d bytes, not the recorded identity", g1, s1)
	}
	g3, _, err := generate(filepath.Join(dir, "c.db"), 9217, "lineage-a")
	if err != nil || g3 == g1 {
		t.Fatalf("another seed gave the same identity %s (%v)", g3, err)
	}
	assign := func(name string) string { // the seeded assignment of findings and Ledger events to Work Items
		db, err := openDB(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var s string
		_ = db.QueryRow("SELECT (SELECT group_concat(item) FROM findings) || '/' || (SELECT group_concat(item) FROM ledger)").Scan(&s)
		return s
	}
	if assign("a.db") != assign("b.db") || assign("a.db") == assign("c.db") {
		t.Fatal("the Work Item assignment is not a function of the seed")
	}
	if _, _, err := generate(filepath.Join(dir, "a.db"), 9216, "x"); err == nil {
		t.Fatal("generating over an existing database succeeded")
	}
	db, err := openDB(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for q, want := range map[string]int64{
		"SELECT count(*) FROM work_items":                                                                                  500,
		"SELECT count(*) FROM work_items WHERE status = 'integrated'":                                                      300,
		"SELECT count(*) FROM work_items WHERE status = 'blocked'":                                                         100,
		"SELECT count(*) FROM work_items WHERE status = 'awaiting-release'":                                                50,
		"SELECT count(*) FROM work_items WHERE status = 'eligible'":                                                        50,
		"SELECT count(DISTINCT p.item) FROM prerequisites p JOIN work_items w ON w.id = p.item WHERE w.status = 'blocked'": 100,
		"SELECT count(*) FROM prerequisites":                                                                               100,
		"SELECT count(*) FROM findings":                                                                                    1000,
		"SELECT count(*) FROM findings WHERE resolved = 0":                                                                 200,
		"SELECT count(*) FROM targets":                                                                                     100,
		"SELECT count(*) FROM ledger":                                                                                      10000,
		"SELECT count(*) FROM commands":                                                                                    0,
		"SELECT seq FROM application_sequence":                                                                             0,
		"SELECT count(*) FROM padding WHERE length(body) != 65536":                                                         0,
		"PRAGMA foreign_key_check":                                                                                         0,
	} {
		var got int64
		if err := db.QueryRow(q).Scan(&got); err != nil && !(q == "PRAGMA foreign_key_check" && err.Error() == "sql: no rows in result set") {
			t.Errorf("%s: %v", q, err)
		} else if got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	var lineage, mode string
	if err := db.QueryRow("SELECT value FROM meta WHERE key = 'lineage'").Scan(&lineage); err != nil || lineage != "lineage-a" {
		t.Errorf("lineage %q %v", lineage, err)
	}
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode %q %v, want wal", mode, err)
	}
	var sync, fk int64
	_ = db.QueryRow("PRAGMA synchronous").Scan(&sync)
	_ = db.QueryRow("PRAGMA foreign_keys").Scan(&fk)
	if sync != 2 || fk != 1 {
		t.Errorf("synchronous %d foreign_keys %d, want FULL (2) and on", sync, fk)
	}
}

func TestGeneratorRefusesASizeOutsideTheFixture(t *testing.T) {
	defer func(f int64) { dbFillBytes = f }(dbFillBytes)
	for _, fill := range []int64{dbMaxInitial + 1<<20, dbMinBytes - 1<<20} { // fills that cannot land inside 48-52 MiB
		dbFillBytes = fill
		if _, size, err := generate(filepath.Join(t.TempDir(), "q13.db"), 9216, "L"); err == nil {
			t.Fatalf("a %d-byte database was accepted", size)
		}
	}
}

func TestPayloadsAreDistinctAndExact(t *testing.T) {
	seen := map[[32]byte]bool{}
	for n := 1; n <= 150; n++ {
		kind := validKinds[(n-1)%4]
		p := payload(9216, n, kind, 16<<10+n)
		if len(p) != 16<<10+n {
			t.Fatalf("payload %d is %d bytes", n, len(p))
		}
		s := sha256.Sum256(p)
		if seen[s] {
			t.Fatalf("payload %d repeats an earlier one", n)
		}
		seen[s] = true
	}
	if !bytes.Equal(payload(9216, 3, "finding-review", 100), payload(9216, 3, "finding-review", 100)) {
		t.Fatal("payload is not deterministic")
	}
	if bytes.Equal(payload(9216, 3, "finding-review", 100), payload(9217, 3, "finding-review", 100)) {
		t.Fatal("payload ignores the seed")
	}
}
