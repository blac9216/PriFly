package store

import (
	"bytes"
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

var ctx = context.Background()

func approvedProfile(t *testing.T) profile {
	t.Helper()
	p, err := approved()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// made is a closed database of the lineage, in WAL mode, with stmt run on it.
func made(t *testing.T, stmt string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a?b%20 #.db")
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := ApplyDisposable(ctx, db, lineage(t), "v-test", fixedNow); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
	return path
}

// refuses fails unless opening path is refused with want and leaves the file as it was.
func refuses(t *testing.T, p profile, path, want string) {
	t.Helper()
	before, _ := os.ReadFile(path)
	db, err := p.open(ctx, path)
	if err == nil {
		db.Close()
	}
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("opening gives %v, want a refusal containing %q", err, want)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Errorf("opening changed the file (refusal %q)", want)
	}
}

func TestOpenSetsEveryConnection(t *testing.T) {
	d, err := Open(ctx, made(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for range 3 {
		c, err := d.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close() // held, so that the next one is another connection
		var got string
		err = c.QueryRowContext(ctx, `SELECT sqlite_version() || (SELECT ' ' || journal_mode FROM pragma_journal_mode)
			|| (SELECT ' ' || synchronous FROM pragma_synchronous) || (SELECT ' ' || foreign_keys FROM pragma_foreign_keys)
			|| (SELECT ' ' || timeout FROM pragma_busy_timeout)`).Scan(&got)
		if err != nil || got != "3.54.1 wal 2 1 10000" {
			t.Fatalf("a connection reads back %q %v", got, err)
		}
	}
	if _, err := d.db.Exec("CREATE TABLE written (a)"); err != nil {
		t.Fatalf("an opened database can't be written: %v", err)
	}
}

func TestOpenNeverCreatesOrConverts(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none.db")
	refuses(t, approvedProfile(t), missing, "unable to open")
	if left, err := os.ReadDir(filepath.Dir(missing)); err != nil || len(left) != 0 {
		t.Fatalf("opening a missing path left %v %v", left, err)
	}
	refuses(t, approvedProfile(t), made(t, "")+"\x00junk", "NUL byte")
	refuses(t, approvedProfile(t), made(t, "PRAGMA journal_mode = DELETE"), "PRAGMA journal_mode answers delete")
}

func TestOpenRefusesEachSettingAndVersion(t *testing.T) {
	path := made(t, "")
	build := func(deps ...*debug.Module) func(*profile) {
		return func(p *profile) {
			p.build = func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Deps: deps}, deps != nil }
		}
	}
	set := func(old, to string) func(*profile) {
		return func(p *profile) { p.settings = strings.Replace(p.settings, old, to, 1) }
	}
	for want, change := range map[string]func(*profile){
		"PRAGMA synchronous answers 1":              set("synchronous(FULL)", "synchronous(NORMAL)"),
		"PRAGMA foreign_keys answers 0":             set("foreign_keys(1)", "foreign_keys(0)"),
		"PRAGMA busy_timeout answers 9999":          set("busy_timeout(10000)", "busy_timeout(9999)"),
		"sqlite_version() answers 3.54.1":           func(p *profile) { p.sqlite = "3.54.2" },
		"no build information":                      build(),
		"does not name modernc.org/sqlite":          build(&debug.Module{Path: "x"}),
		"is v1.64.1 (replaced: false), not v1.64.0": build(&debug.Module{Path: driverModule, Version: "v1.64.1"}),
		"is v1.64.0 (replaced: true), not v1.64.0":  build(&debug.Module{Path: driverModule, Version: driverVersion, Replace: &debug.Module{}}),
	} {
		p := approvedProfile(t)
		change(&p)
		refuses(t, p, path, want)
	}
}

func TestOpenChecksTheSchema(t *testing.T) {
	seq, lock := litestream["table _litestream_seq"], litestream["table _litestream_lock"]
	for _, stmt := range []string{"", seq, lock, seq + ";" + lock} {
		d, err := Open(ctx, made(t, stmt))
		if err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
		d.Close()
	}
	for stmt, want := range map[string]string{
		"CREATE TABLE extra (a)": `"table extra"`,
		"CREATE TRIGGER t AFTER INSERT ON project BEGIN SELECT 1; END":             `"trigger t"`,
		"CREATE INDEX i ON project (revision)":                                     `"index i"`,
		"DROP INDEX finding_by_item":                                               `no "index finding_by_item"`,
		"DROP INDEX finding_by_item; CREATE INDEX finding_by_item ON finding (id)": `has "index finding_by_item"`,
		"DROP TABLE delivery_baseline_member":                                      "delivery_baseline_member",
		"ALTER TABLE project ADD COLUMN extra TEXT":                                `has "table project"`,
		"CREATE TABLE _litestream_seqs (id INTEGER PRIMARY KEY, seq INTEGER)":      `"table _litestream_seqs"`,
		"CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER, x)":    `"table _litestream_seq"`,
		"CREATE TABLE _litestream_lock (id INTEGER UNIQUE)":                        "_litestream_lock",
		"ANALYZE":                   "sqlite_stat",
		"CREATE VIEW v AS SELECT 1": `"view v"`,
		"PRAGMA writable_schema = ON; INSERT INTO sqlite_schema VALUES ('view', 'sqlite_autoindex_project_1', 'project', 2, '')":               `"view sqlite_autoindex_project_1"`,
		"PRAGMA writable_schema = ON; INSERT INTO sqlite_schema SELECT * FROM sqlite_schema WHERE name = 'sqlite_autoindex_project_1' LIMIT 1": "twice",
	} {
		refuses(t, approvedProfile(t), made(t, stmt), want)
	}
}
