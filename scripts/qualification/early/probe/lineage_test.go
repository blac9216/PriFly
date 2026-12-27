package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// V10e, a first lineage. Each damage is in the writer's file before Litestream's first file, so the stock restore and
// the rebuild agree on it and every check of the image alone passes. Only the source copy shows it.
func TestFixtureOpensALineageOnlyOnTheSourceCopysRows(t *testing.T) {
	for _, x := range []struct{ name, damage, object string }{
		{"a row changed", "UPDATE record_content SET bytes = CAST(bytes || ' ' AS BLOB) WHERE rowid = 1", "table record_content"},
		{"a row removed", "DELETE FROM ledger_event WHERE rowid = (SELECT max(rowid) FROM ledger_event)", "table ledger_event"},
		{"a row added", "INSERT INTO record_content SELECT lower(hex(randomblob(32))), kind, schema_version, bytes FROM record_content LIMIT 1", "table record_content"},
		{"another application time", "UPDATE schema_migration SET applied_at = '2026-01-01T00:00:00Z'", "table schema_migration"},
		{"a table added", "CREATE TABLE extra (a)", "table extra"},
		{"a table almost named like Litestream's", "CREATE TABLE _litestream_seqs (a)", "table _litestream_seqs"},
		{"a trigger", "CREATE TRIGGER extra AFTER INSERT ON project BEGIN SELECT 1; END", "trigger extra"},
		{"a view", "CREATE VIEW extra AS SELECT 1", "view extra"},
		{"an index gone", "DROP INDEX finding_by_item", "index finding_by_item"},
		{"a table's definition", "PRAGMA writable_schema = ON; UPDATE sqlite_schema SET sql = sql || ' ' WHERE name = 'project'", "table project"},
	} {
		st, o := lineageSetup(t, 1, 1, x.damage)
		stock, _ := os.ReadFile(filepath.Join(st.Dir, "copied", "q13.db"))
		refusesLineage(t, x.name, st, o, `["`+x.object+`"]`)
		if image, _ := os.ReadFile(st.imagePath()); !bytes.Equal(image, stock) {
			t.Errorf("%s: the restore is not the damaged database", x.name)
		} else if err := checkImage(st.imagePath(), st.Lineage, 1, nil); err != nil {
			t.Errorf("%s: another check sees it: %v", x.name, err)
		}
	}
	st, o := lineageSetup(t, 1, 1, "CREATE TABLE _litestream_seq (a); CREATE TABLE _litestream_lock (a)")
	if out, err := fixtureRemote(st, nil); err != nil || out["verification"] != "FULL" || len(o.puts) != 1 {
		t.Errorf("Litestream's own tables: %v %v", out, err)
	}
	st, o = lineageSetup(t, 1, 1, "")
	b, _ := os.ReadFile(filepath.Join(st.Dir, "copied", "q13.db"))
	b[bytes.Index(b, []byte(factoryVersion))] ^= 1
	o.objects["/b/p/"+level0Key(1)] = encode(t, 1, 1, nil, b)
	refusesLineage(t, "a rebuild that differs by one byte", st, o, "not the stock restore's")
}

// refusesLineage is a fixture step that must fail for reason, write no record and stop the run.
func refusesLineage(t *testing.T, name string, st *runState, o *objStore, reason string) {
	t.Helper()
	if _, err := fixtureRemote(st, nil); err == nil || !strings.Contains(err.Error(), reason) || len(o.puts) != 0 || st.Published != nil {
		t.Errorf("%s: %v, %d PUTs, published %+v; want a refusal naming %s", name, err, len(o.puts), st.Published, reason)
	} else {
		refusesLaterSteps(t, st, err)
	}
}

// V10e, a successor lineage, at the level of the check: the source copy is the predecessor's restored copy with its
// recorded digest, and the writer's file differs from it in its own lineage alone.
func TestASuccessorsLineageAloneMayDiffer(t *testing.T) {
	const own = "UPDATE q13_fixture_provenance SET lineage = 'successor'"
	for _, x := range []struct {
		name, damage string
		change       func(*source)
		reason       string
	}{
		{"sound", own, func(*source) {}, ""},
		{"a source that Litestream restored", own, func(s *source) {
			db, _ := openDB(s.path)
			_, err := db.Exec("CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER); CREATE TABLE _litestream_lock (id INTEGER); INSERT INTO _litestream_seq VALUES (1, 1)")
			if cerr := db.Close(); err != nil || cerr != nil {
				t.Fatal(err, cerr)
			}
			s.sha256, _ = fileSHA256(s.path)
		}, ""},
		{"a rotted writer's file", own + "; UPDATE record_content SET bytes = CAST(bytes || ' ' AS BLOB)", func(*source) {}, `["table record_content"]`},
		{"another recorded digest", own, func(s *source) { s.sha256 = strings.Repeat("0", 64) }, "not the recorded"},
		{"another lineage in the row", own + " || 's'", func(*source) {}, "replica lineage"},
		{"another value in the row", own + ", seed = seed + 1", func(*source) {}, `["table q13_fixture_provenance"]`},
		{"a source of another lineage", own, func(s *source) { s.lineage = "other" }, `["table q13_fixture_provenance"]`},
	} {
		st, _ := lineageSetup(t, 1, 1, x.damage)
		st.Lineage = "successor"
		o, _ := st.objects()
		src := source{st.sourcePath(), st.SourceSHA256, testLineage}
		x.change(&src)
		err := openLineage(o, st, 1, src)
		if x.reason == "" && (err != nil || st.Published == nil) || x.reason != "" && (err == nil || !strings.Contains(err.Error(), x.reason) || st.Published != nil) {
			t.Errorf("%s: %v, published %+v, want %q", x.name, err, st.Published, x.reason)
		}
	}
}

// The lineage's first file holds every page. A later one that does is refused, in a rebuild too.
func TestOnlyTheFirstFileMayHoldEveryPage(t *testing.T) {
	c := newChain(t)
	for _, whole := range []bool{false, true} {
		if whole {
			c.files[level0Key(2)] = encode(t, 2, 2, nil, c.db[1])
		}
		im := &image{path: filepath.Join(t.TempDir(), "rebuild.db")}
		_ = os.WriteFile(im.path, nil, 0o600)
		err := im.apply(serveFiles(t, c.files, nil), 2)
		got, _ := os.ReadFile(im.path)
		if !whole && (err != nil || !bytes.Equal(got, c.db[1])) || whole && (err == nil || !strings.Contains(err.Error(), errWholeDatabase.Error()) || len(got) != 0) {
			t.Errorf("position 2 with every page %v: %v, %d bytes", whole, err, len(got))
		}
	}
}

// The layout's tables are STRICT, so no damage above can change a value's type alone.
func TestContentTellsAValuesTypeApart(t *testing.T) {
	seen := map[string]bool{}
	for _, v := range []string{"'1'", "x'31'", "1", "1.0", "NULL"} {
		db, _ := openDB(filepath.Join(t.TempDir(), "t.db"))
		_, err := db.Exec("CREATE TABLE t (a); INSERT INTO t VALUES (" + v + ")")
		held, cerr := content(db, "")
		if db.Close(); err != nil || cerr != nil || seen[held["table t"]] {
			t.Errorf("%s: %v %v, digests %v", v, err, cerr, held)
		}
		seen[held["table t"]] = true
	}
}
