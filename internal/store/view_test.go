package store

import (
	"path/filepath"
	"strings"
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
	if err := d.Copy(ctx, copied); err != nil {
		t.Fatal(err)
	}
	refused(other, copied, "not v0")
	refused(approvedProfile(t), copied+"2", "unable to open")
	refused(approvedProfile(t), path, "journal_mode answers wal") // the writer's own file
	if _, err := unchecked(t, copied).Exec("CREATE TABLE extra (a)"); err != nil {
		t.Fatal(err)
	}
	refused(approvedProfile(t), copied, `"table extra"`)
}
