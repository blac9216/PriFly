package bundle

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestContentsReadsAllOrNothing(t *testing.T) {
	dir, names := t.TempDir(), []map[string]string{}
	add := func(name string, size int64) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		names = append(names, map[string]string{"path": name})
	}
	look := func(want string, count int) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"artifacts": names})
		if err := os.WriteFile(filepath.Join(dir, "bundle.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if files, reason := Contents(dir); reason != want || len(files) != count {
			t.Errorf("%d files, %q; want %d, %q", len(files), reason, count, want)
		}
	}
	for n := range int64(MaxArtifactBytes / MaxFileBytes) {
		add(fmt.Sprint(n), MaxFileBytes)
	}
	look("", len(names)+1)
	add("more", 1)
	look("its files are too large together", 0)
	names = []map[string]string{{"path": "0"}, {"path": "none"}}
	look("a file that bundle.json names does not resolve to a file inside the bundle directory", 0)
	names[1]["path"] = "out"
	outside, link := filepath.Join(t.TempDir(), "x"), filepath.Join(dir, "out")
	if err := errors.Join(os.WriteFile(outside, nil, 0o600), os.Symlink(outside, link)); err != nil {
		t.Fatal(err)
	}
	look("a file that bundle.json names does not resolve to a file inside the bundle directory", 0)
	for at, want := range map[string]string{outside: "the bundle directory cannot be opened", t.TempDir(): "bundle.json does not resolve to a file inside the bundle directory",
		writeBundle(t, zeros(524289)): "bundle.json holds too many JSON values", writeBundle(t, zeros(524288)): ""} {
		if files, reason := Contents(at); reason != want || (files == nil) != (want != "") {
			t.Errorf("%s: %d files, %q", at, len(files), reason)
		}
	}
}
