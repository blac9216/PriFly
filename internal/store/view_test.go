package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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
		if err != nil || unopened != nil || v.Factory() != testFactory || v.Discard() != nil {
			t.Errorf("the copy is not in %s: %v %v", name, err, unopened)
		}
	}
	late, stop := context.WithCancel(ctx)
	stop()
	stopped := d.Copy(late, "late")
	_, grown := d.write.Exec("CREATE TABLE large AS SELECT zeroblob(1 << 22) AS b") // more than SQLite keeps in memory
	var was syscall.Rlimit
	err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was)
	limited := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 1 << 20, Max: was.Max})
	cut := d.Copy(ctx, "cut") // it fails while it is written, as on a full disk
	if err := errors.Join(grown, err, limited, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was)); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir("."); err != nil || stopped == nil || cut == nil || len(left) != 0 {
		t.Errorf("copies that fail give %v and %v, and leave %v (%v)", stopped, cut, left, err)
	}
}

// Reads don't wait for a write that is running, closing leaves none of SQLite's own files, and
// opening passes on an error in reading the Factory's identity.
func TestReadsCloseAndIdentity(t *testing.T) {
	d, path := opened(t)
	d.at = func(point string) {
		if point != "references" {
			return
		}
		soon, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, found, err := d.Result(soon, tid("cmd", 1))
		pending, err2 := d.After(soon, 0)
		if err := errors.Join(err, err2, d.Copy(soon, path+".copy")); err != nil || found || len(pending) != 0 {
			t.Errorf("during a write, reads give %t %v %v", found, pending, err)
		}
	}
	must(t, d, change(1))
	if err := d.Close(); err != nil || d.write.Ping() == nil || d.read.Ping() == nil {
		t.Errorf("closing gives %v, or leaves a connection open", err)
	}
	if left, _ := filepath.Glob(path + "-*"); len(left) != 0 {
		t.Errorf("closing leaves %v", left)
	}
	refuses(t, approvedProfile(t), made(t, `PRAGMA writable_schema = ON; UPDATE sqlite_schema SET rootpage =
		(SELECT rootpage FROM sqlite_schema WHERE name = 'worker_attempt_by_item') WHERE name = 'factory_identity'`), "malformed")
}

func TestNowSeesWhatIsCommitted(t *testing.T) {
	d, _ := opened(t)
	for n := range 2 {
		if err := d.Now(ctx, func(v *View) error {
			_, found, err := v.Record(ctx, tid("prj", 1))
			if v.Sequence() != int64(n) || found != (n == 1) {
				t.Errorf("after %d commits: sequence %d, found %t", n, v.Sequence(), found)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Write(ctx, change(n+1, project(t, int64(n+1)))); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	if d.Now(ctx, nil) == nil {
		t.Error("a closed database is read")
	}
}
