package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var (
	ctx         = context.Background()
	testFactory = tid("fac", 1)
)

func approvedProfile(t *testing.T) profile {
	t.Helper()
	p, err := approved()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// made is a closed database that Create made, with stmt run on it.
func made(t *testing.T, stmt string) string { return madeFrom(t, approvedProfile(t), stmt) }

func madeFrom(t *testing.T, p profile, stmt string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a?b%20 #.db")
	if err := p.create(ctx, path, testFactory, "v-test", fixedNow); err != nil {
		t.Fatal(err)
	}
	db := unchecked(t, path)
	defer db.Close()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
	return path
}

func unchecked(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath())
	if err != nil {
		t.Fatal(err)
	}
	return db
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

func TestCreateThenOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.db")
	if err := Create(ctx, path, testFactory, "v-test", fixedNow); err != nil {
		t.Fatal(err)
	}
	if i, err := os.Stat(path); err != nil || i.Mode().Perm() != 0o600 {
		t.Fatalf("the new file is %v %v, not private to its user", i, err)
	}
	d, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if fp, err := Fingerprint(ctx, d.write); err != nil || fp != wantFingerprint {
		t.Fatalf("fingerprint %s %v", fp, err)
	}
	for range 3 {
		c, err := d.read.Conn(ctx)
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
	if _, err := d.write.Exec("CREATE TABLE written (a)"); err != nil {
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
		if _, err := p.open(ctx, path); errors.Is(err, ErrVersion) == strings.HasPrefix(want, "PRAGMA") {
			t.Errorf("%q: %v", want, err)
		}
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
		"CREATE TABLE extra (a)": `"table extra"`, "DROP TABLE schema_migration": "no migration ledger",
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
		path := made(t, stmt)
		refuses(t, approvedProfile(t), path, want)
		if _, err := Open(ctx, path); errors.Is(err, ErrVersion) {
			t.Errorf("%s: a schema that isn't approved counts as another version: %v", stmt, err)
		}
	}
}

// Damage isn't another version: no other program helps then, and the database has to be restored.
func TestADamagedFileIsNoOtherVersion(t *testing.T) {
	for lost, at := range map[string]int{"the first page": 0, "the list of migrations": 4096} {
		path := made(t, "")
		file, _ := os.ReadFile(path)
		clear(file[at : at+4096])
		wrote := os.WriteFile(path, file, 0o600)
		if _, err := Open(ctx, path); wrote != nil || err == nil || errors.Is(err, ErrVersion) {
			t.Errorf("without %s: %v %v", lost, wrote, err)
		}
	}
}

func TestOpenRefusesAnyOtherMigrationHistory(t *testing.T) {
	p := approvedProfile(t)
	p.lineage = synthetic(t)
	last := p.lineage[1]
	for stmt, want := range map[string]string{
		"DELETE FROM schema_migration WHERE id = '" + last.ID + "'":  "migration " + last.ID + " is pending",
		"DELETE FROM schema_migration":                               "holds no layout",
		"DELETE FROM schema_migration WHERE id <> '" + last.ID + "'": "not an ordered prefix",
		"INSERT INTO schema_migration SELECT '20270101000000000000_x', checksum, applied_at, factory_version, baseline FROM schema_migration LIMIT 1": "records 3 migrations",
		"UPDATE schema_migration SET checksum = '" + p.lineage[0].Checksum + "' WHERE id = '" + last.ID + "'":                                         "has checksum",
		"UPDATE schema_migration SET baseline = 'other'":                                                                                              "under baseline",
	} {
		path := madeFrom(t, p, stmt)
		refuses(t, p, path, want)
		if _, err := p.open(ctx, path); errors.Is(err, ErrVersion) != (want != "holds no layout") {
			t.Errorf("%q: %v", want, err)
		}
	}
}

// The layout to compare with is kept for the next opening, but only for the same migrations, whatever their IDs and checksums say.
func TestAKeptLayoutIsOfItsOwnLineage(t *testing.T) {
	stopped, stop := context.WithCancel(ctx)
	stop()
	of := func(ctx context.Context, l []Migration, tables int) {
		t.Helper()
		got, err := layoutOf(ctx, l)
		_, first := got["table a"]
		_, second := got["table b"]
		if n := len(got); (err != nil) != (tables < 0) || err != nil && n > 0 || err == nil && (first != (tables > 0) || second != (tables > 1)) {
			t.Errorf("the layout is %v (%v), want %d tables", got, err, tables)
		}
	}
	l := synthetic(t)
	real := l[1].SQL
	for i, sql := range []string{"", "CREATE TABLE a (x)", "CREATE TABLE a (x); CREATE TABLE b (x)"} {
		l[1].SQL = real + ";" + sql // in place, so what is kept must be a copy
		of(stopped, l, -1)
		of(ctx, l, i)
		of(stopped, l, i) // kept: it isn't applied again
	}
	l[1].SQL += "; broken"
	of(ctx, l, -1)
	of(ctx, l, -1)
	of(ctx, l[:1], 0)
	l[1].SQL = real
	var other sync.WaitGroup
	var done atomic.Bool
	other.Go(func() { // databases of two lineages, opened at once
		for !done.Load() {
			of(ctx, l[:1], 0)
		}
	})
	for range 5 {
		of(ctx, l, 0)
	}
	done.Store(true)
	other.Wait()
}

func TestCreateRefusesAnExistingPath(t *testing.T) {
	p, empty := approvedProfile(t), filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{made(t, ""), empty} {
		before, _ := os.ReadFile(path)
		if err := p.create(ctx, path, testFactory, "v-test", fixedNow); !errors.Is(err, fs.ErrExist) || !strings.Contains(err.Error(), cutShort) {
			t.Fatalf("creating over a file gives %v", err)
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
			t.Fatalf("creating changed the file (%v)", err)
		}
	}
	refuses(t, p, empty, cutShort)
	if err := p.create(ctx, empty+"2\x00junk", testFactory, "v-test", fixedNow); err == nil || !strings.Contains(err.Error(), "NUL byte") {
		t.Fatalf("creating at a path with a NUL byte gives %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		path := filepath.Join(t.TempDir(), "d.db")
		if err := os.WriteFile(path+suffix, []byte("other"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := p.create(ctx, path, testFactory, "v-test", fixedNow)
		if left, _ := os.ReadFile(path + suffix); !errors.Is(err, fs.ErrExist) || string(left) != "other" {
			t.Fatalf("creating beside a %s file gives %v and leaves %q", suffix, err, left)
		}
	}
}

// One transaction for the whole list gives what one for each migration gives.
func TestCreateMatchesOneMigrationAtATime(t *testing.T) {
	p := approvedProfile(t)
	p.lineage = synthetic(t)
	a, b := unchecked(t, madeFrom(t, p, "")), openDB(t)
	defer a.Close()
	if _, err := ApplyDisposable(ctx, b, p.lineage, "v-test", fixedNow); err != nil {
		t.Fatal(err)
	}
	dump := func(db *sql.DB) (out string) {
		fp, err := Fingerprint(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT group_concat(id || checksum || applied_at || factory_version || baseline) FROM schema_migration").Scan(&out); err != nil {
			t.Fatal(err)
		}
		return fp + out
	}
	if dump(a) != dump(b) {
		t.Fatalf("%s\n%s", dump(a), dump(b))
	}
}

func TestAFailedCreationLeavesNoFile(t *testing.T) {
	p := approvedProfile(t)
	p.lineage = synthetic(t)
	p.lineage[1].SQL = "CREATE TABLE t1 (x)"
	dir := t.TempDir()
	if err := p.create(ctx, filepath.Join(dir, "d.db"), testFactory, "v-test", fixedNow); err == nil || !strings.Contains(err.Error(), p.lineage[1].ID) {
		t.Fatalf("a failing second migration gives %v", err)
	}
	p.lineage = p.lineage[:1]
	if err := p.create(ctx, filepath.Join(dir, "d.db"), testFactory, "v-test", fixedNow); err == nil || !strings.Contains(err.Error(), "factory_identity") {
		t.Fatalf("a layout with no place for the identity gives %v", err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Fatalf("a failed creation left %v %v", left, err)
	}
	if err := p.create(ctx, filepath.Join(dir, "d.db"), testFactory, "", fixedNow); err == nil {
		t.Fatal("a creation without a Factory version is accepted")
	}
}

func TestCreateMakesItsOwnChecks(t *testing.T) {
	for want, change := range map[string]func(*profile){
		"no build information":                      func(p *profile) { p.build = func() (*debug.BuildInfo, bool) { return nil, false } },
		"is v1.64.0 (replaced: false), not v1.64.1": func(p *profile) { p.driver = "v1.64.1" },
		"PRAGMA synchronous answers 1":              func(p *profile) { p.settings = strings.Replace(p.settings, "(FULL)", "(NORMAL)", 1) },
		// This way of reaching files has no shared memory, so SQLite stays in DELETE mode and reports no error.
		`the journal mode is "delete"`: func(p *profile) { p.settings += "&vfs=unix-none" },
	} {
		p, dir := approvedProfile(t), t.TempDir()
		change(&p)
		if err := p.create(ctx, filepath.Join(dir, "d.db"), testFactory, "v-test", fixedNow); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("creating gives %v, want a refusal containing %q", err, want)
		}
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("a creation refused for %q left %v %v", want, left, err)
		}
	}
	if err := Create(ctx, filepath.Join(t.TempDir(), "none", "d.db"), testFactory, "v-test", fixedNow); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("creating in a folder that doesn't exist gives %v", err)
	}
}

// A creation that is killed leaves a complete database, or one that Open refuses.
func TestAKilledCreation(t *testing.T) {
	p := approvedProfile(t)
	p.lineage = synthetic(t)
	if path := os.Getenv("STORE_KILLED_CREATION"); path != "" {
		n := int(os.Getenv("STORE_KILL_AT")[0] - '0')
		step := func() {
			if n--; n == 0 {
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
		}
		p.identity = step
		_ = p.create(ctx, path, testFactory, "v-test", func() time.Time { step(); return fixedNow() })
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	for at, want := range map[string]string{"1": "holds no layout" + cutShort, "2": "holds no layout" + cutShort, "3": "holds no layout" + cutShort, "9": ""} {
		path := filepath.Join(t.TempDir(), "d.db")
		cmd := exec.Command(os.Args[0], "-test.run=^TestAKilledCreation$")
		cmd.Env = append(os.Environ(), "STORE_KILLED_CREATION="+path, "STORE_KILL_AT="+at)
		if err := cmd.Run(); err == nil || err.Error() != "signal: killed" {
			t.Fatalf("the child ended with %v", err)
		}
		if err := p.create(ctx, path, testFactory, "v-test", fixedNow); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("creating over what a kill left gives %v", err)
		}
		if want != "" {
			refuses(t, p, path, want)
		} else if d, err := p.open(ctx, path); err != nil {
			t.Fatal(err)
		} else {
			d.Close()
		}
	}
}

func TestTheFactoryIdentity(t *testing.T) {
	p := approvedProfile(t)
	d, _ := opened(t)
	if d.Factory() != testFactory {
		t.Errorf("opening gives Factory %q", d.Factory())
	}
	if _, err := d.write.Exec("INSERT INTO factory_identity VALUES (2, ?)", tid("fac", 2)); err == nil {
		t.Error("a second identity is stored")
	}
	refuses(t, p, made(t, "DELETE FROM factory_identity"), "names no Factory")
	good := testFactory
	for _, id := range []string{"", "x" + good, "prj" + good[3:], "fac" + good[4:], good[:35], good + "0", strings.ToUpper(good), "fac_" + strings.Repeat("A", 32), good[:35] + "g", good + "\n"} {
		dir := t.TempDir()
		if err := p.create(ctx, filepath.Join(dir, "d.db"), id, "v-test", fixedNow); err == nil || !strings.Contains(err.Error(), "not a Factory ID") {
			t.Errorf("creating for %q gives %v", id, err)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("creating for %q left %v", id, left)
		}
	}
}
