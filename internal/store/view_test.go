package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestACopyIsCheckedLikeTheDatabase(t *testing.T) {
	d, path := opened(t)
	other := approvedProfile(t)
	other.driver = "v0"
	refused := func(p profile, path, want string) {
		t.Helper()
		if _, err := p.openView(ctx, path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("opening a copy gives %v, want a refusal containing %q", err, want)
		}
	}
	copied := filepath.Join(t.TempDir(), "copy ?#")
	err := d.Copy(ctx, copied)
	if _, extra := unchecked(t, copied).Exec("CREATE TABLE extra (a)"); err != nil || extra != nil {
		t.Fatal(err, extra)
	}
	refused(other, copied, "not v0")
	refused(approvedProfile(t), copied+"2", "unable to open")
	refused(approvedProfile(t), path, "journal_mode answers wal") // the writer's own file
	refused(approvedProfile(t), copied, `"table extra"`)
	nameless := filepath.Join(t.TempDir(), "copy")
	if _, err := d.write.Exec("DELETE FROM factory_identity"); err != nil || d.Copy(ctx, nameless) != nil {
		t.Fatal(err)
	}
	refused(approvedProfile(t), nameless, "names no Factory")
}

func TestACopyIsWholeAndInItsPlaceOrNowhere(t *testing.T) {
	d, _ := opened(t)
	t.Chdir(t.TempDir())
	for _, name := range []string{"file:x", ":memory:"} { // SQLite has its own meaning for both
		err := d.Copy(ctx, name)
		v, unopened := OpenView(ctx, name)
		if err != nil || unopened != nil || v.Discard() != nil {
			t.Errorf("the copy is not in %s: %v %v", name, err, unopened)
		}
	}
	late, stop := context.WithCancel(ctx)
	stop()
	stopped := d.Copy(late, "late")
	_, grown := d.write.Exec("CREATE TABLE large AS SELECT zeroblob(1 << 22) AS b") // more than SQLite keeps in memory
	var was syscall.Rlimit
	err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was)
	limited := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 1 << 14, Max: was.Max})
	cut := d.Copy(ctx, "cut") // it fails while it is written, as on a full disk
	if err := errors.Join(grown, err, limited, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was)); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir("."); err != nil || stopped == nil || cut == nil || len(left) != 0 {
		t.Errorf("copies that fail give %v and %v, and leave %v (%v)", stopped, cut, left, err)
	}
}
