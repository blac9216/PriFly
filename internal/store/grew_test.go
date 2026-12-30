package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// still is a copy of the file of an open database.
func still(t *testing.T, path string) string {
	t.Helper()
	db := unchecked(t, path)
	defer db.Close()
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	return altered(t, path)
}

// altered is a copy of a closed database, on which the statements ran without a rule.
func altered(t *testing.T, path string, statements ...string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	to := filepath.Join(t.TempDir(), "x.db")
	if err := errors.Join(err, os.WriteFile(to, b, 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, s := range statements {
		db, err := sql.Open("sqlite", to+"?_pragma=foreign_keys(0)&_pragma=ignore_check_constraints(1)")
		if err == nil {
			_, err = db.Exec(s)
		}
		if err := errors.Join(err, db.Close()); err != nil {
			t.Fatal(s, err)
		}
	}
	return to
}

// Every column of a row that no later command wrote is damaged in turn, beside a command that did write something, and
// every such row is taken away.
func TestADamagedRowIsNoticed(t *testing.T) {
	old := made(t, "BEGIN; "+strings.ReplaceAll(baseData(), "INSERT INTO factory_identity", "UPDATE factory_identity SET singleton = 1; --")+lateData()+" COMMIT;")
	later := revision(id("cmd", 9), 1, 3) + revision(id("evt", 9), 1, 3) + revision(id("prj", 9), 1, 3) + fmt.Sprintf(`INSERT INTO command_result VALUES ('%s', 1, 'x', 1, 'RELEASED');
		INSERT INTO application_transaction VALUES (3, '%[1]s'); INSERT INTO project VALUES ('%s', 1);`, id("cmd", 9), id("prj", 9))
	if err := errors.Join(Grew(ctx, made(t, ""), old), Grew(ctx, old, altered(t, old, later))); err != nil { // the first row of each table, and later ones
		t.Fatal(err)
	}
	db := unchecked(t, old)
	defer db.Close()
	all, _ := columns(t, db)
	tables, tried := map[string]bool{}, 0
	for _, c := range all {
		if strings.HasPrefix(c.table, "sqlite_") {
			continue
		}
		var kind string
		var rowless bool
		if err := db.QueryRow("SELECT i.type, l.wr FROM pragma_table_info(?1) i, pragma_table_list(?1) l WHERE i.name = ?2", c.table, c.name).Scan(&kind, &rowless); err != nil {
			t.Fatal(err)
		}
		stmts := []string{fmt.Sprintf("UPDATE %s SET %s = %s WHERE rowid IN (SELECT min(rowid) FROM %[1]s)", c.table, c.name,
			map[string]string{"TEXT": "coalesce(" + c.name + ", '') || 'x'", "INTEGER": "coalesce(" + c.name + ", 0) + 1", "BLOB": "CAST('x' AS BLOB)"}[kind])}
		if !tables[c.table] {
			stmts = append(stmts, "DELETE FROM "+c.table)
		}
		tables[c.table] = true
		for _, s := range stmts {
			if strings.Contains(s, "UPDATE") && rowless {
				s, _, _ = strings.Cut(s, " WHERE")
			}
			tried++
			if err := Grew(ctx, old, altered(t, old, s, later)); !errors.Is(err, ErrDiffers) {
				t.Errorf("%s: %v", s, err)
			}
		}
	}
	if len(tables) < 30 {
		t.Errorf("%d tables, %d tries", len(tables), tried)
	}
	second := revision(id("prj", 1), 2, 3) + revision(id("wi", 1), 2, 3) + fmt.Sprintf("UPDATE project SET revision = 2 WHERE id = '%s';", id("prj", 1))
	for s, want := range map[string]error{
		"":     nil,
		second: nil,
		second + "UPDATE work_item SET revision = 2, state = 'READY' WHERE state = 'READY'; UPDATE work_item_requirement SET requirement_revision = 7": nil,
		"UPDATE project SET revision = 2":                                                                             ErrDiffers, // nobody wrote it
		second + "UPDATE project SET revision = 3":                                                                    ErrDiffers,
		fmt.Sprintf("INSERT INTO project VALUES ('%s', 1)", id("prj", 8)):                                             ErrDiffers,
		fmt.Sprintf("INSERT INTO artifact VALUES ('r2:b', '%s', 1, 1)", digest(blob)):                                 ErrDiffers,
		fmt.Sprintf("INSERT INTO artifact VALUES ('r2:b', '%s', 1, 3)", digest(blob)):                                 nil,
		fmt.Sprintf("INSERT INTO artifact_pin VALUES ('%s', 1, 'r2:a')", id("wi", 1)):                                 ErrDiffers,
		fmt.Sprintf("INSERT INTO artifact_pin VALUES ('%s', 1, 'r2:a')", id("prj", 9)):                                nil,
		fmt.Sprintf("INSERT INTO delivery_baseline_member VALUES ('%s', '%s', 1)", id("dbl", 1), id("wi", 1)):         ErrDiffers,
		fmt.Sprintf("INSERT INTO artifact_blob VALUES ('%s', 1, CAST('x' AS BLOB))", digest([]byte("y"))):             ErrDiffers,
		fmt.Sprintf("INSERT INTO record_content VALUES ('%s', 'project', 1, CAST('x' AS BLOB))", digest([]byte("y"))): ErrDiffers,
		fmt.Sprintf("INSERT INTO record_name VALUES ('f', 7, 'x', '%s', 3)", id("prj", 9)):                            nil, // the file's revision, not the record's
		"INSERT INTO record_name VALUES ('f', 7, 'x', 'lan_x', 3)":                                                    nil, // which has no record
		fmt.Sprintf("INSERT INTO record_name VALUES ('f', 7, 'x', '%s', 1)", id("wi", 1)):                             ErrDiffers,
		"DROP TABLE artifact_pin": ErrDiffers,
		"CREATE TABLE xlitestream_x (id INTEGER); INSERT INTO xlitestream_x VALUES (1)":     ErrDiffers,
		"CREATE TABLE _litestream_seq (id INTEGER); INSERT INTO _litestream_seq VALUES (1)": nil,
		"UPDATE application_transaction SET sequence = 0 WHERE sequence = 3":                ErrDiffers,
		"UPDATE schema_migration SET applied_at = '2026-01-01T00:00:00Z'":                   ErrDiffers,
	} {
		if err := Grew(ctx, old, altered(t, old, later, s)); !errors.Is(err, want) {
			t.Errorf("%s: %v", s, err)
		}
	}
	torn, _ := os.ReadFile(old)
	copy(torn[len(torn)/2/4096*4096:], strings.Repeat("x", 4096*20))
	path := filepath.Join(t.TempDir(), "torn.db")
	os.WriteFile(path, torn, 0o600)
	if err := Grew(ctx, old, path); !errors.Is(err, ErrDiffers) {
		t.Errorf("a torn file: %v", err)
	}
	if err := Grew(ctx, old, path+"x"); err == nil || errors.Is(err, ErrDiffers) {
		t.Errorf("no file: %v", err)
	}
}

// A database of the size that the storage limits allow for: 48 to 52 MiB.
func TestAFullDatabaseIsCompared(t *testing.T) {
	old := made(t, "BEGIN; "+strings.ReplaceAll(baseData(), "INSERT INTO factory_identity", "UPDATE factory_identity SET singleton = 1; --")+" COMMIT;")
	db := unchecked(t, old)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for n := range 10_500 {
		b := fmt.Appendf(nil, `{"kind":"project","id":"%s","revision":1,"x":"%s"}`, id("prj", 1000+n), strings.Repeat("x", 4000))
		if _, err := tx.Exec("INSERT INTO record_content VALUES (?, 'project', 1, ?)", digest(b), b); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec("INSERT INTO record_revision VALUES (?1, 1, 'project', ?2, 2); INSERT INTO project VALUES (?1, 1)", id("prj", 1000+n), digest(b)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tx.Commit(), db.Close()); err != nil {
		t.Fatal(err)
	}
	s, _ := os.Stat(old)
	begin := time.Now()
	err = Grew(ctx, old, altered(t, old))
	t.Logf("%d bytes in %v", s.Size(), time.Since(begin))
	if err != nil || s.Size() < 48<<20 || s.Size() > 52<<20 {
		t.Errorf("%d bytes: %v", s.Size(), err)
	}
}
