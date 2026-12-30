package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestSameRows(t *testing.T) {
	view := func(statements ...string) *View {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "x.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		for _, s := range append([]string{
			"CREATE TABLE a (n INTEGER PRIMARY KEY, s ANY) STRICT", "CREATE TABLE b (k TEXT) STRICT", "CREATE TABLE _litestream_seq (n)", "CREATE TABLE xlitestream_ (n)",
			"INSERT INTO a VALUES (2, 'y'), (1, NULL)", "INSERT INTO b VALUES ('p'), ('p'), ('q')", "CREATE TABLE d (k TEXT PRIMARY KEY)", "INSERT INTO d VALUES ('x'), ('y')"}, statements...) {
			if _, err := db.Exec(s); err != nil {
				t.Fatal(err)
			}
		}
		return &View{db: db}
	}
	base := view()
	for _, c := range []struct{ change, want string }{
		{"INSERT INTO _litestream_seq VALUES (1)", ""},
		{"DELETE FROM a; INSERT INTO a VALUES (1, NULL); INSERT INTO a VALUES (2, 'y')", ""},
		{"DELETE FROM d; INSERT INTO d VALUES ('y'); INSERT INTO d VALUES ('x')", ""},
		{"UPDATE a SET s = 'z' WHERE n = 2", "table a: row 2 "},
		{"UPDATE a SET s = '' WHERE n = 1", "table a: row 1 "},
		{"UPDATE a SET s = CAST('y' AS BLOB) WHERE n = 2", "table a: row 2 "},
		{"INSERT INTO a VALUES (3, 1)", "table a: row 3 "},
		{"DELETE FROM b WHERE rowid = 1", "table b: row 2 "},
		{"UPDATE b SET k = 'q' WHERE rowid = 2", "table b: row 2 "},
		{"INSERT INTO xlitestream_ VALUES (1)", "table xlitestream_: row 1 "},
		{"CREATE TABLE c (n)", "the tables: row 3 "},
		{"ALTER TABLE b ADD COLUMN more TEXT", "the tables: row 2 "},
	} {
		o := view(c.change)
		for _, err := range []error{base.SameRows(t.Context(), o), o.SameRows(t.Context(), base)} {
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.HasPrefix(err.Error(), c.want)) {
				t.Errorf("%s: %v", c.change, err)
			}
		}
	}
	base.db.Close()
	if base.SameRows(t.Context(), view()) == nil {
		t.Error("a closed file has the same rows")
	}
}
