package release

import (
	"bytes"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/storage"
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

// stored is a stand-in for the storage that holds all of a release, and the way to it with one grant's room.
func stored(t *testing.T, r made) (*replicatest.S3, storage.Transport) {
	t.Helper()
	s := &replicatest.S3{Objects: map[string][]byte{}, Page: 10}
	back := httptest.NewServer(s)
	t.Cleanup(back.Close)
	at, err := url.Parse(back.URL)
	must(t, err)
	a := r2transport.Adapter{Name: "a"}
	account, err := a.Open(r2transport.Grant{ID: "g", Adapter: "a", Class: r2transport.Ordinary, Prefixes: []string{Prefix}, Room: r2transport.Room{Requests: 10_000}, Until: time.Now().Add(9 * time.Minute)})
	must(t, err)
	left := readFile(t, r.dir, archiveFile)
	for _, p := range r.Archive.Parts {
		s.Objects[Prefix+p.SHA256], left = left[:p.Size:p.Size], left[p.Size:]
	}
	for _, f := range append([]string{manifestFile}, Files...) {
		b := readFile(t, r.dir, f)
		s.Objects[Prefix+sum(b)] = b
	}
	return s, r2transport.New(r2transport.Transport{Storage: at, Bucket: "b", Region: "auto", Clients: map[string]r2transport.Client{"c": {Prefix: Prefix}},
		Charge: func(_ string, r r2transport.Request) (func(r2transport.Record), error) { return account.Charge(r) }, Done: func(r2transport.Record) {}}, &http.Transport{}).For("c")
}

func TestInstallAgain(t *testing.T) {
	r := build(t, 1, 2*alone)
	s, to := stored(t, r)
	dir := t.TempDir()
	at := filepath.Join(dir, r.digest)
	must(t, os.MkdirAll(filepath.Join(at+".new", archiveFile, "of a run that was killed"), 0o700))
	install := func() int {
		t.Helper()
		s.Seen = nil
		m, err := Install(t.Context(), to, r.digest, dir)
		must(t, err)
		if _, err := Check(at, r.digest); err != nil || len(list(t, dir)) != 1 || m.Commit != r.Commit {
			t.Errorf("not whole: %v, %q, %+v", err, list(t, dir), m)
		}
		return len(s.Seen)
	}
	if install() != len(s.Objects) || install() != 0 {
		t.Error("not each object was fetched once")
	}
	for _, f := range append([]string{archiveFile, manifestFile}, Files...) {
		b := readFile(t, at, f)
		b[len(b)/2] ^= 1
		must(t, os.WriteFile(filepath.Join(at, f), b, 0o600))
		s.Answer = func(q *http.Request) int { // to all but the manifest
			if strings.HasSuffix(q.URL.Path, r.digest) {
				return 0
			}
			return 403
		}
		if _, err := Install(t.Context(), to, r.digest, dir); !errors.Is(err, storage.ErrFinal) || errors.Is(err, ErrFolder) || errors.Is(err, ErrNotIt) || errors.Is(err, storage.ErrMissing) {
			t.Error("the storage refuses:", err)
		} else if len(list(t, dir)) != 1 || !bytes.Equal(b, readFile(t, at, f)) {
			t.Errorf("a run that failed left %q, or changed what was there", list(t, dir))
		}
		s.Answer = nil
		if install() == 0 {
			t.Error(f, "is damaged, and nobody saw it")
		}
		must(t, os.Remove(filepath.Join(at, f)))
		if install() == 0 {
			t.Error(f, "is gone, and nobody saw it")
		}
	}
	must(t, os.Rename(at, at+".new")) // killed just before the folder got its name
	install()
	if _, err := Install(t.Context(), to, r.digest, filepath.Join(dir, "none")); !errors.Is(err, ErrFolder) {
		t.Error("no folder:", err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	must(t, os.Mkdir(gone, 0o700))
	s.Answer = func(*http.Request) int { must(t, os.RemoveAll(gone)); return 0 }
	if _, err := Install(t.Context(), to, r.digest, gone); !errors.Is(err, ErrFolder) {
		t.Error("the folder goes while the manifest is fetched:", err)
	}
	s.Answer = nil
	if _, err := Install(t.Context(), to, "../"+filepath.Base(dir), dir); !errors.Is(err, ErrNotIt) || len(list(t, dir)) != 1 {
		t.Error("a name that is no digest:", err)
	}
}

// TestTwoRunsAtATime starts a second run for each object that the first one asks for, and between its check and the name.
func TestTwoRunsAtATime(t *testing.T) {
	r := build(t, 1, 2*alone)
	s, to := stored(t, r)
	other, more := stored(t, r)
	dir := t.TempDir()
	at := filepath.Join(dir, r.digest)
	seconds := 0
	second := func() {
		seconds++
		before := list(t, dir)
		if m, err := Install(t.Context(), more, r.digest, dir); !errors.Is(err, ErrFolder) || !errors.Is(err, syscall.EWOULDBLOCK) || m.Schema != "" {
			t.Error("a second run wasn't refused:", err)
		} else if !slices.Equal(before, list(t, dir)) || len(other.Seen) != 0 {
			t.Errorf("a second run asked for %q, and left %q of %q", other.Seen, list(t, dir), before)
		}
	}
	s.Answer = func(*http.Request) int { second(); return 0 }
	checkedHook = func() {
		if _, err := os.Stat(at); !errors.Is(err, os.ErrNotExist) {
			t.Error("it has its name too early:", err)
		}
		checkedHook = func() {} // for a second run that isn't refused
		second()
	}
	t.Cleanup(func() { checkedHook = func() {} })
	_, err := Install(t.Context(), to, r.digest, dir)
	must(t, err)
	if _, err := Check(at, r.digest); err != nil || seconds != len(s.Objects)+1 {
		t.Error("what has the name isn't what the first run checked:", err, seconds)
	}
	d, err := os.Open(dir) // another run, which may be about to replace what is there
	must(t, err)
	defer d.Close()
	must(t, syscall.Flock(int(d.Fd()), syscall.LOCK_EX))
	second()
	must(t, d.Close())
	if _, err := Install(t.Context(), more, r.digest, dir); err != nil || len(other.Seen) != 0 {
		t.Error("the claim outlives its run:", err)
	}
}

func TestAStoredObjectIsSpoiled(t *testing.T) {
	r := build(t, 1, 2*alone)
	s, to := stored(t, r)
	refused := func(what, last, digest string, missing bool) { // last is what is asked for last
		t.Helper()
		dir := t.TempDir()
		s.Seen = nil
		if m, err := Install(t.Context(), to, digest, dir); errors.Is(err, storage.ErrMissing) != missing || errors.Is(err, ErrNotIt) == missing || errors.Is(err, ErrFolder) || m.Schema != "" || s.Seen[len(s.Seen)-1] != "GET "+last {
			t.Error(what, "and installed:", err)
		} else if left := list(t, dir); len(left) != 0 {
			t.Error(what, "and something is left:", left)
		}
	}
	for key, body := range maps.Clone(s.Objects) {
		for what, bad := range map[string][]byte{"changed": append([]byte{body[0] ^ 1}, body[1:]...), "longer": append(slices.Clone(body), 0), "shorter": body[1:]} {
			s.Objects[key] = bad
			refused(key+" is "+what, key, r.digest, false)
		}
		delete(s.Objects, key)
		refused(key+" is gone", key, r.digest, true)
		s.Objects[key] = body
	}
	r.Archive.SHA256 = sum(nil) // each part is right, and the whole isn't
	b, err := r.Bytes()
	must(t, err)
	s.Objects[Prefix+sum(b)] = b
	refused("the archive isn't its parts", Prefix+r.Files[Files[len(Files)-1]].SHA256, sum(b), false)
	s.Objects[Prefix+r.digest] = b
	refused("another release's manifest", Prefix+r.digest, r.digest, false)
}
