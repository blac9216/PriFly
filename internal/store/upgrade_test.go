package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// before is a database with rows in every table that a PriFly with the first n migrations made.
func before(t *testing.T, p profile, n int, stmt string) string {
	t.Helper()
	p.lineage = p.lineage[:n]
	path := madeFrom(t, p, "DELETE FROM factory_identity")
	db := unchecked(t, path)
	defer db.Close()
	filled(t, db)
	if _, err := db.Exec("PRAGMA ignore_check_constraints = ON; INSERT OR REPLACE INTO factory_identity VALUES (1, '" + testFactory + "'); " + stmt); err != nil {
		t.Fatal(err)
	}
	return path
}

func copied(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(t.TempDir(), "copy.db")
	if err := os.WriteFile(to, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return to
}

// notUpgraded fails unless the upgrade is refused with want and leaves the file as it was.
func notUpgraded(t *testing.T, p profile, path, want string, now func() time.Time) {
	t.Helper()
	old, _ := os.ReadFile(path)
	if ids, err := p.upgrade(ctx, path, testFactory, "v-new", now); err == nil || !strings.Contains(err.Error(), want) || ids != nil {
		t.Errorf("upgrading gives %v %v, want a refusal containing %q", ids, err, want)
	}
	if is, _ := os.ReadFile(path); !bytes.Equal(old, is) {
		t.Errorf("a refused upgrade changed the file (%q)", want)
	}
}

// early fails if a migration is applied at all.
func early(t *testing.T) func() time.Time {
	return func() time.Time { t.Error("a migration was applied before the refusal"); return fixedNow() }
}

// Every earlier layout with an identity is brought to this one. Neither PriFly opens the other's layout.
func TestEveryEarlierLayoutIsUpgraded(t *testing.T) {
	p := approvedProfile(t)
	for n := 2; n < len(p.lineage); n++ {
		path := before(t, p, n, "")
		older := p
		older.lineage = p.lineage[:n]
		refuses(t, p, path, "is pending, and opening never upgrades")
		ids, err := Upgrade(ctx, path, testFactory, "v-new", fixedNow)
		if err != nil || len(ids) != len(p.lineage)-n || ids[0] != p.lineage[n].ID || ids[len(ids)-1] != p.lineage[len(p.lineage)-1].ID {
			t.Fatalf("from %d migrations: %v %v", n, ids, err)
		}
		d, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if fp, err := Fingerprint(ctx, d.write); err != nil || fp != wantFingerprint {
			t.Errorf("from %d migrations, the layout is %s (%v)", n, fp, err)
		}
		var was, is int
		if err := d.read.QueryRow("SELECT count(*) FILTER (WHERE factory_version = 'v-test'), count(*) FILTER (WHERE factory_version = 'v-new') FROM schema_migration").Scan(&was, &is); err != nil || was != n || is != len(ids) {
			t.Errorf("the list has %d earlier and %d new migrations (%v), not %d and %d", was, is, err, n, len(ids))
		}
		d.Close()
		refuses(t, older, path, "migrations but the lineage has")
		notUpgraded(t, older, path, "migrations but the lineage has", early(t)) // never back
		if ids, err := Upgrade(ctx, path, testFactory, "v-newer", time.Now); err != nil || len(ids) != 0 {
			t.Errorf("upgrading again gives %v %v", ids, err)
		}
	}
}

func TestAnUpgradeIsRefusedBeforeItBegins(t *testing.T) {
	p := approvedProfile(t)
	n := len(p.lineage) - 1
	first, last := p.lineage[0], p.lineage[n-1]
	for stmt, want := range map[string]string{
		"UPDATE schema_migration SET checksum = '" + strings.Repeat("0", 64) + "' WHERE id = '" + first.ID + "'": "recorded migration " + first.ID + " has checksum",
		"UPDATE schema_migration SET id = '20270101000000000000_x' WHERE id = '" + last.ID + "'":                 "not an ordered prefix",
		"DELETE FROM schema_migration":                                        "holds no layout",
		"CREATE TABLE extra (a)":                                              `"table extra", which is not an approved one`,
		"DROP INDEX finding_by_item":                                          `no "index finding_by_item"`,
		"UPDATE factory_identity SET id = '" + tid("fac", 2) + "'":            "not \"" + testFactory,
		"DELETE FROM factory_identity":                                        "no rows",
		"UPDATE project SET revision = 7":                                     "name others that are not there",
		"UPDATE application_transaction SET sequence = -1 WHERE sequence = 1": "CHECK constraint failed",
	} {
		notUpgraded(t, p, before(t, p, n, stmt), want, early(t))
	}
	path := before(t, p, n, "")
	late := p
	late.lineage = slices.Insert(slices.Clone(p.lineage), n-1, Migration{ID: last.ID[:20] + "_a", Checksum: last.Checksum, SQL: last.SQL})
	notUpgraded(t, late, path, "not an ordered prefix", early(t))
	merged := p // the same layout from one migration
	merged.lineage = []Migration{{ID: p.lineage[n].ID}}
	for _, m := range p.lineage {
		merged.lineage[0].SQL += m.SQL + "\n"
	}
	for _, had := range []int{2, n} {
		path := before(t, p, had, "")
		refuses(t, merged, path, "but the lineage has 1")
		notUpgraded(t, merged, path, "but the lineage has 1", early(t))
	}
	if _, err := Upgrade(ctx, path, testFactory, "", fixedNow); err == nil || !strings.Contains(err.Error(), "version is empty") {
		t.Errorf("without a version: %v", err)
	}
	p.sqlite = "3.54.2"
	notUpgraded(t, p, path, "sqlite_version()", early(t))
	p = approvedProfile(t)
	p.driver = "v0"
	notUpgraded(t, p, path, "the SQLite driver is", early(t))
	if _, err := Upgrade(ctx, path+"x", testFactory, "v-new", fixedNow); err == nil {
		t.Error("a missing file is upgraded")
	}
	if _, err := os.Lstat(path + "x"); !os.IsNotExist(err) {
		t.Errorf("a missing file: %v", err)
	}
}

// Nothing is saved beside an upgrade: not while a PriFly has the database open, and not while the upgrade runs.
func TestAnUpgradeIsAlone(t *testing.T) {
	p := approvedProfile(t)
	older := p
	older.lineage = p.lineage[:len(p.lineage)-1]
	path := before(t, p, len(older.lineage), "")
	d, err := older.open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	quick := func(p profile) profile {
		p.settings = strings.Replace(p.settings, "10000", "10", 1) // how long it waits for the lock
		return p
	}
	notUpgraded(t, quick(p), path, "locked", early(t))
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	tried := false
	p.identity = func() {
		tried = true
		if _, err := quick(older).open(ctx, path); err == nil || !strings.Contains(err.Error(), "locked") {
			t.Errorf("opening beside an upgrade gives %v", err)
		}
		if _, err := quick(p).upgrade(ctx, path, testFactory, "v-other", fixedNow); err == nil || !strings.Contains(err.Error(), "locked") {
			t.Errorf("a second upgrade gives %v", err)
		}
	}
	if _, err := p.upgrade(ctx, path, testFactory, "v-new", fixedNow); err != nil || !tried {
		t.Fatal(tried, err)
	}
	if d, err = Open(ctx, path); err != nil {
		t.Fatal(err)
	}
	d.Close()
}

// A migration that fails, or doesn't end at this layout, leaves the earlier one.
func TestABadMigrationIsUndone(t *testing.T) {
	good := approvedProfile(t)
	n := len(good.lineage) - 1
	path := before(t, good, n, "")
	for text, want := range map[string]string{
		"UPDATE project SET revision = 9": "foreign key violations",
		"SELECT * FROM none":              "no such table",
	} {
		p := good
		p.lineage = slices.Clone(good.lineage)
		p.lineage[n].SQL += "\n;" + text + ";"
		notUpgraded(t, p, path, want, fixedNow)
	}
	p := good
	p.lineage = slices.Clone(good.lineage)
	p.lineage[n].SQL += "\n;CREATE TABLE more (a CHECK (a > 0)); PRAGMA ignore_check_constraints = ON; INSERT INTO more VALUES (0); PRAGMA ignore_check_constraints = OFF;"
	notUpgraded(t, p, path, "CHECK constraint failed in more", fixedNow)
	// What a migration makes depends on what it finds, and here that isn't what a new database has.
	p.lineage[n].SQL = good.lineage[n].SQL + "\n;PRAGMA writable_schema = ON; DELETE FROM sqlite_schema WHERE name = 'finding_by_item' AND EXISTS (SELECT 1 FROM project);"
	notUpgraded(t, p, path, `no "index finding_by_item"`, fixedNow)
	if _, err := Upgrade(ctx, path, testFactory, "v-new", fixedNow); err != nil {
		t.Errorf("after the bad ones: %v", err)
	}
}

// Whoever calls it goes on with the earlier PriFly after an error, unless the error says that the new layout may be there.
func TestAnUpgradeSaysWhatItLeft(t *testing.T) {
	p := approvedProfile(t)
	n := len(p.lineage) - 1
	source := before(t, p, n, "")
	stopped, stop := context.WithCancel(ctx)
	path := copied(t, source)
	p.identity = stop // the last check is done, and only the COMMIT is left
	if ids, err := p.upgrade(stopped, path, testFactory, "v-new", fixedNow); err != nil || len(ids) != 1 {
		t.Errorf("cancelled when it is saved: %v %v", ids, err)
	}
	if ids, err := Upgrade(ctx, path, testFactory, "v-new", fixedNow); err != nil || len(ids) != 0 {
		t.Errorf("then the new layout isn't there: %v %v", ids, err)
	}
	stopped, stop = context.WithCancel(ctx)
	path = copied(t, source)
	if ids, err := p.upgrade(stopped, path, testFactory, "v-new", func() time.Time { stop(); return fixedNow() }); !errors.Is(err, context.Canceled) || errors.Is(err, ErrMaybeUpgraded) || ids != nil {
		t.Errorf("cancelled in a migration: %v %v", ids, err)
	}
	refuses(t, p, path, "is pending, and opening never upgrades")
	p.identity = func() { // the COMMIT fails, because its file can't be written any more
		fds, _ := filepath.Glob("/proc/self/fd/*")
		wal, _ := os.Open(path + "-wal")
		defer wal.Close()
		for _, fd := range fds {
			if to, _ := os.Readlink(fd); to == path+"-wal" {
				n, _ := strconv.Atoi(filepath.Base(fd))
				_ = syscall.Dup3(int(wal.Fd()), n, syscall.O_CLOEXEC)
			}
		}
	}
	if ids, err := p.upgrade(ctx, path, testFactory, "v-new", fixedNow); !errors.Is(err, ErrMaybeUpgraded) || ids != nil {
		t.Errorf("a COMMIT that fails: %v %v", ids, err)
	}
	if _, err := Upgrade(ctx, path, testFactory, "v-new", fixedNow); err != nil {
		t.Errorf("upgrading again: %v", err)
	}
}

// A kill before the commit leaves the earlier layout with every row, and the upgrade can be done again.
func TestAKilledUpgrade(t *testing.T) {
	p := approvedProfile(t)
	n := len(p.lineage) - 3
	if path := os.Getenv("STORE_KILLED_UPGRADE"); path != "" {
		left := int(os.Getenv("STORE_KILL_AT")[0] - '0')
		step := func() {
			if left--; left == 0 {
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
		}
		p.identity = step
		_, _ = p.upgrade(ctx, path, testFactory, "v-new", func() time.Time { step(); return fixedNow() })
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	older := p
	older.lineage = p.lineage[:n]
	source := before(t, p, n, "")
	for _, at := range []string{"1", "2", "3", "4", "9"} { // in each migration, at the end, and after the commit
		path := copied(t, source)
		cmd := exec.Command(os.Args[0], "-test.run=^TestAKilledUpgrade$")
		cmd.Env = append(os.Environ(), "STORE_KILLED_UPGRADE="+path, "STORE_KILL_AT="+at)
		if err := cmd.Run(); err == nil || err.Error() != "signal: killed" {
			t.Fatalf("the child ended with %v", err)
		}
		if at != "9" {
			refuses(t, p, path, "is pending, and opening never upgrades")
			d, err := older.open(ctx, path)
			if err != nil {
				t.Fatalf("killed at %s: %v", at, err)
			}
			d.Close()
		}
		if ids, err := Upgrade(ctx, path, testFactory, "v-new", fixedNow); err != nil || (len(ids) == 0) != (at == "9") {
			t.Errorf("after a kill at %s: %v %v", at, ids, err)
		}
	}
}
