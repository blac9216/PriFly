package release

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type made struct {
	dir, digest string
	Manifest
}

// inputs are images and files that depend on seed.
func inputs(t *testing.T, seed uint64, size int) (images, files map[string]string) {
	t.Helper()
	in, files := t.TempDir(), map[string]string{}
	for _, f := range Files {
		files[f] = filepath.Join(in, f)
		must(t, os.WriteFile(files[f], append([]byte(f), some(seed, 9)...), 0o644))
	}
	return layouts(t, seed, size), files
}

var about = Manifest{Commit: strings.Repeat("a", 40), Database: strings.Repeat("2", 20) + "_first-change", Tools: map[string]string{"x": "1"}}

// build makes a release. The controller's own layer has this size.
func build(t *testing.T, seed uint64, size int) made {
	t.Helper()
	images, files := inputs(t, seed, size)
	dir := filepath.Join(t.TempDir(), "release")
	digest, err := Make(dir, about, images, files)
	must(t, err)
	b, err := os.ReadFile(filepath.Join(dir, manifestFile))
	must(t, err)
	m, err := Parse(b, digest)
	must(t, err)
	return made{dir, digest, m}
}

func TestMake(t *testing.T) {
	r, again, other := build(t, 1, 9), build(t, 1, 9), build(t, 2, 9)
	if r.digest != again.digest || r.digest == other.digest {
		t.Error("the same images and files give another release, or others the same")
	}
	b, err := os.ReadFile(filepath.Join(r.dir, archiveFile))
	must(t, err)
	if sum(b) != r.Archive.SHA256 || len(list(t, r.dir)) != 2+len(Files) {
		t.Errorf("the folder holds %q", list(t, r.dir))
	}
	for name, p := range r.Files {
		if b, err := os.ReadFile(filepath.Join(r.dir, name)); err != nil || sum(b) != p.SHA256 || !bytes.HasPrefix(b, []byte(name)) {
			t.Error(name, err)
		}
	}
	images, files := inputs(t, 3, 9)
	if _, err := Make(r.dir, about, images, files); !errors.Is(err, os.ErrExist) {
		t.Error("made over an old one:", err)
	} else if now, err := os.ReadFile(filepath.Join(r.dir, archiveFile)); err != nil || !bytes.Equal(now, b) {
		t.Error("the old one is changed:", err)
	}
}

// What can't be made whole isn't there at all, so it can't be taken for a release, and can be made again.
func TestNothingIsLeftOfAReleaseThatFails(t *testing.T) {
	for what, spoil := range map[string]func(m *Manifest, images, files map[string]string){
		"no commit":        func(m *Manifest, _, _ map[string]string) { m.Commit = "" },
		"no tools":         func(m *Manifest, _, _ map[string]string) { m.Tools = nil },
		"a missing image":  func(_ *Manifest, images, _ map[string]string) { delete(images, "herdr") },
		"a broken image":   func(_ *Manifest, images, _ map[string]string) { images["herdr"] = t.TempDir() },
		"a missing file":   func(_ *Manifest, _, files map[string]string) { delete(files, "prifly") },
		"a file elsewhere": func(_ *Manifest, _, files map[string]string) { files["prifly"] += "x" },
		"another file":     func(_ *Manifest, _, files map[string]string) { files["../x"] = files["prifly"] },
		"an empty file":    func(_ *Manifest, _, files map[string]string) { must(t, os.WriteFile(files["prifly"], nil, 0o644)) },
	} {
		m := about
		images, files := inputs(t, 1, 9)
		spoil(&m, images, files)
		in := t.TempDir()
		if digest, err := Make(filepath.Join(in, "release"), m, images, files); err == nil || digest != "" || len(list(t, in)) != 0 {
			t.Errorf("%s: %q, %v, and left %q", what, digest, err, list(t, in))
		}
	}
}

func list(t *testing.T, dir string) (names []string) {
	t.Helper()
	all, err := os.ReadDir(dir)
	must(t, err)
	for _, e := range all {
		names = append(names, e.Name())
	}
	return names
}
