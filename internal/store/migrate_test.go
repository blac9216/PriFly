package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	_ "modernc.org/sqlite"
)

// wantFingerprint is the schema fingerprint of a database created fresh from the lineage.
// A change to any migration, or a new one, changes it, and must change it here as well.
const wantFingerprint = "7c798c6a733e9f486fbbf04b9d42300020395aa3f6d072385612cf867d770eb1"

var fixedNow = func() time.Time { return time.Date(2026, 12, 13, 15, 53, 29, 67753000, time.FixedZone("x", 3600)) }

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func lineage(t *testing.T) []Migration {
	t.Helper()
	l, err := Lineage()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestReadLineageRefusesBadNames(t *testing.T) {
	ok := "20261213155329067753_first-layout.sql"
	for name, files := range map[string][]string{
		"no slug":             {"20261213155329067753.sql"},
		"19 digits":           {"2026121315532906775_first.sql"},
		"21 digits":           {"202612131553290677530_first.sql"},
		"month 13":            {"20261313155329067753_first.sql"},
		"day 32":              {"20261232155329067753_first.sql"},
		"hour 24":             {"20261213245329067753_first.sql"},
		"February 30":         {"20260230155329067753_first.sql"},
		"second 60":           {"20261213155360067753_first.sql"},
		"upper-case slug":     {"20261213155329067753_First.sql"},
		"underscore in slug":  {"20261213155329067753_first_layout.sql"},
		"trailing hyphen":     {"20261213155329067753_first-.sql"},
		"double hyphen":       {"20261213155329067753_first--layout.sql"},
		"other extension":     {"20261213155329067753_first.SQL"},
		"stray file":          {ok, "README.md"},
		"duplicate timestamp": {ok, "20261213155329067753_other.sql"},
		"empty lineage":       {},
	} {
		fsys := fstest.MapFS{"m": &fstest.MapFile{Mode: fs.ModeDir | 0o755}}
		for _, f := range files {
			fsys["m/"+f] = &fstest.MapFile{Data: []byte("SELECT 1;")}
		}
		if _, err := ReadLineage(fsys, "m"); err == nil {
			t.Errorf("%s: accepted %v", name, files)
		}
	}
	link := fstest.MapFS{"m/20261213155329067753_first.sql": {Data: []byte("SELECT 1;"), Mode: fs.ModeSymlink}}
	if _, err := ReadLineage(link, "m"); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a symbolic link: %v", err)
	}
	fsys := fstest.MapFS{
		"m/20261213155329067754_b.sql":   {Data: []byte("SELECT 2;")},
		"m/20261213155329067753_a-b.sql": {Data: []byte("SELECT 1;")},
	}
	got, err := ReadLineage(fsys, "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "20261213155329067753_a-b" || got[1].ID != "20261213155329067754_b" {
		t.Fatalf("order: %+v", got)
	}
	if sum := sha256.Sum256([]byte("SELECT 1;")); got[0].Checksum != hex.EncodeToString(sum[:]) || got[0].SQL != "SELECT 1;" {
		t.Fatalf("checksum %q of %q", got[0].Checksum, got[0].SQL)
	}
}

func TestEmbeddedLineageIsValid(t *testing.T) {
	l := lineage(t)
	for i := 1; i < len(l); i++ {
		if l[i-1].ID[:20] >= l[i].ID[:20] {
			t.Fatalf("lineage out of order at %s", l[i].ID)
		}
	}
}

func TestFreshCreation(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	l := lineage(t)
	applied, err := ApplyDisposable(ctx, db, l, "v-test", fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != len(l) {
		t.Fatalf("applied %v of %d", applied, len(l))
	}
	fp, err := Fingerprint(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if fp != wantFingerprint {
		t.Fatalf("fresh fingerprint %s, want %s", fp, wantFingerprint)
	}
	rows, err := db.Query("SELECT id, checksum, applied_at, factory_version, baseline FROM schema_migration ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	i := 0
	for ; rows.Next(); i++ {
		var id, sum, at, ver, base string
		if err := rows.Scan(&id, &sum, &at, &ver, &base); err != nil {
			t.Fatal(err)
		}
		if id != l[i].ID || sum != l[i].Checksum || at != "2026-12-13T14:53:29.067753Z" || ver != "v-test" || base != "empty" {
			t.Fatalf("ledger row %d: %s %s %s %s %s", i, id, sum, at, ver, base)
		}
	}
	if i != len(l) {
		t.Fatalf("ledger has %d rows, want %d", i, len(l))
	}
	var fk string
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != "1" {
		t.Fatalf("foreign_keys on the applier's connection: %q %v", fk, err)
	}
	again, err := ApplyDisposable(ctx, db, l, "v-test", fixedNow)
	if err != nil || len(again) != 0 {
		t.Fatalf("second apply: %v %v", again, err)
	}
}

// TestMigrationsKeepTheRows stops before each migration that finds records, fills every table there
// is, one record with two revisions from two transactions, and compares the old columns and indexes once the rest is applied. The links must still hold.
func TestMigrationsKeepTheRows(t *testing.T) {
	l := lineage(t)
	for n := 2; n < len(l); n++ {
		db := openDB(t)
		text := func(q string) (s string) {
			t.Helper()
			if err := db.QueryRow(q).Scan(&s); err != nil {
				t.Fatal(err)
			}
			return s
		}
		if _, err := ApplyDisposable(ctx, db, l[:n], "v-test", fixedNow); err != nil {
			t.Fatal(err)
		}
		all, _ := columns(t, db)
		old := map[string][]string{}
		for _, c := range all {
			old[c.table] = append(old[c.table], c.name)
		}
		stmts := strings.Split(baseData()+lateData()+revision(id("wi", 1), 2, 2)+revision(id("cmd", 2), 1, 2)+
			"INSERT INTO command_result VALUES ('"+id("cmd", 2)+"', 1, 'import', 1, 'RELEASED');\nINSERT INTO application_transaction VALUES (2, '"+id("cmd", 2)+"')", ";\n")
		stmts = slices.DeleteFunc(stmts, func(s string) bool {
			_, table, _ := strings.Cut(s, "INSERT INTO ")
			table, _, _ = strings.Cut(table, " ")
			return table != "" && old[table] == nil
		})
		for p, k := range kinds {
			if old[strings.Replace(k, "constraint", "plan_constraint", 1)] == nil {
				stmts = slices.DeleteFunc(stmts, func(s string) bool { return strings.Contains(s, "('"+p+"_") })
			}
		}
		if _, err := db.Exec("BEGIN; " + strings.Join(stmts, ";\n") + "; COMMIT;"); err != nil {
			t.Fatalf("before %s: %v", l[n].ID, err)
		}
		state := func() []string {
			s := strings.Split(text("SELECT group_concat(sql, ';') FROM (SELECT replace(sql, ' WHERE step <> ''RELEASED''', '') AS sql FROM sqlite_schema WHERE type = 'index' AND sql IS NOT NULL ORDER BY name)"), ";") // a released user is free since attempt-end
			for table, names := range old {
				if table != "schema_migration" {
					s = append(s, text("SELECT group_concat(r, char(10)) FROM (SELECT concat_ws(' ', '"+table+"', quote("+strings.Join(names, "), quote(")+")) AS r FROM "+table+" ORDER BY 1)"))
				}
			}
			return s
		}
		before := state()
		if _, err := ApplyDisposable(ctx, db, l, "v-test", fixedNow); err != nil {
			t.Fatal(err)
		}
		after := state()
		for _, s := range before {
			if !slices.Contains(after, s) {
				t.Errorf("%s changed or lost %s", l[n].ID, s)
			}
		}
		if s := text("SELECT count(*) FROM pragma_foreign_key_check"); s != "0" {
			t.Errorf("after %s, %s links are broken", l[n].ID, s)
		}
	}
}

// synthetic is a two-migration lineage whose first migration creates the ledger table
// with the real layout's definition.
func synthetic(t *testing.T) []Migration {
	t.Helper()
	real := lineage(t)[0].SQL
	start := strings.Index(real, "CREATE TABLE schema_migration")
	end := start + strings.Index(real[start:], ") STRICT;") + len(") STRICT;")
	fsys := fstest.MapFS{
		"m/20260101000000000001_one.sql": {Data: []byte(real[start:end] + "\nCREATE TABLE t1 (x INTEGER PRIMARY KEY) STRICT;\n")},
		"m/20260101000000000002_two.sql": {Data: []byte("CREATE TABLE t2 (x INTEGER) STRICT;\nCREATE TABLE factory_identity (singleton INTEGER PRIMARY KEY, id TEXT) STRICT;\n")},
	}
	l, err := ReadLineage(fsys, "m")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func ledgerIDs(t *testing.T, db *sql.DB) string {
	t.Helper()
	var s sql.NullString
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'schema_migration'").Scan(&n); err != nil || n == 0 {
		return "no ledger"
	}
	if err := db.QueryRow("SELECT group_concat(id, ',') FROM (SELECT id FROM schema_migration ORDER BY id)").Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s.String
}

func mustRefuse(t *testing.T, db *sql.DB, l []Migration, want string) {
	t.Helper()
	before, _ := Fingerprint(context.Background(), db)
	ledger := ledgerIDs(t, db)
	applied, err := ApplyDisposable(context.Background(), db, l, "v-test", fixedNow)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v %v, want a refusal containing %q", applied, err, want)
	}
	if len(applied) != 0 {
		t.Fatalf("applied %v before refusing", applied)
	}
	after, _ := Fingerprint(context.Background(), db)
	if before != after || ledger != ledgerIDs(t, db) {
		t.Fatal("a refusal changed the database")
	}
}

func TestRefusesChangedContents(t *testing.T) {
	db := openDB(t)
	l := lineage(t)
	if _, err := ApplyDisposable(context.Background(), db, l, "v-test", fixedNow); err != nil {
		t.Fatal(err)
	}
	tampered := append([]Migration(nil), l...)
	tampered[0].SQL += "\n"
	tampered[0].Checksum = strings.Repeat("0", 64)
	mustRefuse(t, db, tampered, "recorded migration "+l[0].ID+" has checksum "+l[0].Checksum+", but its contents now have "+strings.Repeat("0", 64))
}

func TestRefusesALedgerThatIsNotAnOrderedPrefix(t *testing.T) {
	ctx := context.Background()
	l := synthetic(t)

	// A migration the lineage no longer has.
	db := openDB(t)
	if _, err := ApplyDisposable(ctx, db, l, "v-test", fixedNow); err != nil {
		t.Fatal(err)
	}
	if again, err := ApplyDisposable(ctx, db, l, "v-test", fixedNow); err != nil || len(again) != 0 {
		t.Fatalf("a second apply of two migrations: %v %v", again, err)
	}
	mustRefuse(t, db, l[:1], "the ledger records 2 migrations but the lineage has 1")

	// A lower ID arriving after a higher one was applied.
	db = openDB(t)
	if _, err := ApplyDisposable(ctx, db, l[:1], "v-test", fixedNow); err != nil {
		t.Fatal(err)
	}
	late := []Migration{{ID: "20251231000000000000_late", Checksum: l[1].Checksum, SQL: l[1].SQL}, l[0], l[1]}
	mustRefuse(t, db, late, "recorded migration 1 is "+l[0].ID+", but the lineage has 20251231000000000000_late there")

	// A gap: the second migration recorded without the first.
	if _, err := db.Exec("UPDATE schema_migration SET id = ?, checksum = ?", l[1].ID, l[1].Checksum); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, db, l, "recorded migration 1 is "+l[1].ID+", but the lineage has "+l[0].ID+" there")

	// Another baseline.
	if _, err := db.Exec("UPDATE schema_migration SET id = ?, checksum = ?, baseline = 'consolidated-1'", l[0].ID, l[0].Checksum); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, db, l, `is under baseline "consolidated-1", not "empty"`)
}

func TestRefusesANonEmptyDatabaseWithoutALedger(t *testing.T) {
	db := openDB(t)
	if _, err := db.Exec("CREATE VIEW v AS SELECT 1"); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, db, lineage(t), "the database has 1 schema objects but no migration ledger")
}

func TestRefusesAnEmptyFactoryVersion(t *testing.T) {
	db := openDB(t)
	applied, err := ApplyDisposable(context.Background(), db, lineage(t), "", fixedNow)
	if err == nil || err.Error() != "apply migrations: the Factory version is empty" || len(applied) != 0 || ledgerIDs(t, db) != "no ledger" {
		t.Fatalf("applied %v, err %v", applied, err)
	}
}

func TestAFailedMigrationLeavesNoTrace(t *testing.T) {
	ctx := context.Background()
	l := synthetic(t)
	for _, c := range []struct{ name, sql, want string }{
		{"error", "CREATE TABLE t2 (x INTEGER) STRICT; CREATE TABLE t2 (y INTEGER);", "table t2 already exists"},
		{"foreign key violation", "PRAGMA defer_foreign_keys = ON; CREATE TABLE t2 (x INTEGER REFERENCES t1 (x)) STRICT; INSERT INTO t2 VALUES (7);", "1 foreign key violations"},
		{"ends the transaction", "CREATE TABLE t2 (x INTEGER) STRICT; COMMIT;", "ends the applier's transaction"},
		{"rolls the transaction back", "CREATE TABLE t2 (x INTEGER) STRICT; ROLLBACK;", "ends the applier's transaction"},
		{"commits and reopens", "CREATE TABLE t2 (x INTEGER) STRICT; COMMIT; BEGIN; CREATE TABLE t3 (x INTEGER) STRICT;", "ends the applier's transaction"},
		{"ends and reopens immediate", "CREATE TABLE t2 (x INTEGER) STRICT; END; BEGIN IMMEDIATE; CREATE TABLE t3 (x INTEGER) STRICT;", "ends the applier's transaction"},
		{"rolls back and reopens", "CREATE TABLE t2 (x INTEGER) STRICT; ROLLBACK; BEGIN; CREATE TABLE t3 (x INTEGER) STRICT;", "ends the applier's transaction"},
	} {
		db := openDB(t)
		if _, err := ApplyDisposable(ctx, db, l[:1], "v-test", fixedNow); err != nil {
			t.Fatal(err)
		}
		bad := []Migration{l[0], {ID: l[1].ID, Checksum: l[1].Checksum, SQL: c.sql}}
		applied, err := ApplyDisposable(ctx, db, bad, "v-test", fixedNow)
		if err == nil || !strings.Contains(err.Error(), c.want) || len(applied) != 0 {
			t.Fatalf("%s: applied %v, err %v, want %q", c.name, applied, err, c.want)
		}
		if got := ledgerIDs(t, db); got != l[0].ID {
			t.Fatalf("%s: ledger %q", c.name, got)
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 't2'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		// Only a migration that commits its own statements leaves them behind, and the
		// refusal says so. Nothing after the reopening survives the refusal.
		wantT2 := c.name == "ends the transaction" || c.name == "commits and reopens" || c.name == "ends and reopens immediate"
		if (n == 1) != wantT2 {
			t.Fatalf("%s: t2 count %d", c.name, n)
		}
		if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 't3'").Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: t3 count %d, %v", c.name, n, err)
		}
	}
}

func TestFingerprintSeesEverySchemaChange(t *testing.T) {
	ctx := context.Background()
	base := func() *sql.DB {
		db := openDB(t)
		if _, err := db.Exec("CREATE TABLE a (x INTEGER); CREATE INDEX ai ON a (x)"); err != nil {
			t.Fatal(err)
		}
		return db
	}
	want, err := Fingerprint(ctx, base())
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := Fingerprint(ctx, base()); again != want {
		t.Fatal("the same schema gave two fingerprints")
	}
	for name, stmt := range map[string]string{
		"another table":  "CREATE TABLE b (x INTEGER)",
		"another index":  "CREATE INDEX aj ON a (x DESC)",
		"another column": "ALTER TABLE a ADD COLUMN y TEXT",
		"a view":         "CREATE VIEW v AS SELECT 1",
		"a trigger":      "CREATE TRIGGER tr AFTER INSERT ON a BEGIN SELECT 1; END",
		"dropped index":  "DROP INDEX ai",
	} {
		db := base()
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
		if got, _ := Fingerprint(ctx, db); got == want {
			t.Errorf("%s: fingerprint unchanged", name)
		}
	}
	db := base()
	if _, err := db.Exec("CREATE TABLE c (x INTEGER PRIMARY KEY, y TEXT UNIQUE); INSERT INTO a VALUES (1); DROP TABLE c"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Fingerprint(ctx, db); got != want {
		t.Error("rows, or a table created and dropped again, changed the fingerprint")
	}
}

// Whoever makes record_revision anew writes its two lists of kinds out again. One that is left out is refused from then on, or can change.
func TestNoMigrationForgetsAKind(t *testing.T) {
	lists := []*regexp.Regexp{regexp.MustCompile(`WHEN '\w+' THEN '\w+'`), regexp.MustCompile(`kind NOT IN \(([^)]*)\)`)}
	was := make([][]string, len(lists))
	for _, m := range lineage(t) {
		for i, list := range lists {
			now := list.FindAllString(m.SQL, -1)
			if i == 1 && len(now) > 0 {
				now = regexp.MustCompile(`'\w+'`).FindAllString(now[len(now)-1], -1)
			}
			if len(now) == 0 {
				continue // this one leaves the table as it is
			}
			for _, kind := range was[i] {
				if !slices.Contains(now, kind) {
					t.Errorf("%s leaves out %s", m.ID, kind)
				}
			}
			was[i] = now
		}
	}
	if len(was[0]) < 20 || len(was[1]) < 7 {
		t.Error("the lists aren't found any more:", was)
	}
}
