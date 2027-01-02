package replica

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/superfly/ltx"
)

// shelf is the storage. answer may give another status than what is there says.
type shelf struct {
	files  map[string][]byte
	answer func(key string) int
	read   []string
}

func (s *shelf) Place(context.Context) (func(), error) { return func() {}, nil }

func (s *shelf) Send(_ context.Context, r storage.Request) (storage.Answer, error) {
	s.read = append(s.read, r.Key)
	if status := s.answer(r.Key); status != 0 {
		return storage.Answer{Status: status}, nil
	} else if b, there := s.files[r.Key]; there {
		return storage.Answer{Status: 200, Body: b}, nil
	}
	return storage.Answer{Status: 404}, nil
}

func id(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

// history is a database at the positions 1 to 5: new, and after each of four commands. The files are on the shelf.
func history(t *testing.T) (at [][]byte, s *shelf) {
	t.Helper()
	path, s := filepath.Join(t.TempDir(), "factory.db"), &shelf{files: map[string][]byte{}, answer: func(string) int { return 0 }}
	var f struct{ Valid []map[string]any }
	b, err := os.ReadFile("../store/testdata/records/project.json")
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	raw, err2 := sql.Open("sqlite", path)
	if err := errors.Join(err, err2, d.Decode(&f), store.Create(t.Context(), path, id("fac", 1), "v-test", time.Now)); err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	record, last := f.Valid[0], []byte(nil)
	delete(record, "provenance")
	record["documentation_locations"], record["baseline_policy"] = []any{}, map[string]any{"kind": "policy", "id": id("pol", 1), "revision": 1}
	records := []map[string]any{record, {"kind": "policy", "schema_version": 1, "id": id("pol", 1), "revision": 1, "project": map[string]any{"kind": "project", "id": id("prj", 1)}, "statement": "no paid API"}}
	for n := range 5 {
		if record["revision"] = n; n > 0 {
			_, err = db.Write(t.Context(), store.Write{Records: records,
				Command: store.Command{ID: id("cmd", n), Type: "project.change", TypeVersion: 1, Actor: id("act", 1), Correlation: "test", RequestDigest: strings.Repeat("a", 64)},
				Events:  []store.Event{{ID: id("evt", n), Type: "project.changed", TypeVersion: 1, Subject: store.Ref{Kind: "project", ID: id("prj", 1), Revision: int64(n)}}}})
			records = records[:1]
		}
		_, cerr := raw.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
		next, rerr := os.ReadFile(path)
		if err := errors.Join(err, cerr, rerr); err != nil {
			t.Fatal(err)
		}
		s.files["db/"+replicatest.Name(uint64(n+1))] = replicatest.File(uint64(n+1), last, next)
		at, last = append(at, next), next
	}
	return at, s
}

func seeded(t *testing.T, b []byte, at uint64) *Image {
	im := &Image{Path: filepath.Join(t.TempDir(), "image.db"), At: at}
	err := os.WriteFile(im.Path, b, 0o600)
	if im.SHA256, _ = digest(im.Path); err != nil {
		t.Fatal(err)
	}
	return im
}

func (im *Image) is(b []byte, at uint64) bool {
	got, err := os.ReadFile(im.Path)
	sum, _ := digest(im.Path)
	return err == nil && bytes.Equal(got, b) && im.At == at && im.SHA256 == sum
}

func ends(at int64) func(*store.View) error {
	return func(v *store.View) error {
		if v.Factory() != id("fac", 1) || v.Sequence() != at {
			return fmt.Errorf("Factory %s at %d", v.Factory(), v.Sequence())
		}
		return nil
	}
}

func TestTheImageIsTheDatabaseAtEachPosition(t *testing.T) {
	at, s := history(t)
	im := seeded(t, nil, 0) // a rebuild from nothing takes the first file, which holds every page
	for _, to := range []uint64{1, 2, 4, 4, 5} {
		if err := im.Advance(t.Context(), s, "db/", to, ends(int64(to-1))); err != nil || !im.is(at[to-1], to) {
			t.Fatalf("position %d: %v, image at %d", to, err, im.At)
		}
	}
	if len(s.read) != 5 {
		t.Errorf("read %q", s.read)
	}
	im = seeded(t, append(bytes.Clone(at[1]), make([]byte, 40*4096)...), 2) // the database became smaller
	if err := im.Advance(t.Context(), s, "db/", 3, ends(2)); err != nil || !im.is(at[2], 3) {
		t.Errorf("a smaller database: %v", err)
	}
	gone, stop := context.WithCancel(t.Context())
	stop()
	if err := im.Advance(gone, s, "db/", 3, ends(2)); err != nil || !im.is(at[2], 3) {
		t.Errorf("a caller that leaves with nothing to read: %v", err)
	}
	if left, _ := filepath.Glob(im.Path + "*"); len(left) != 1 {
		t.Errorf("beside the image: %q", left)
	}
}

// Follow takes any file and holds few in memory. Nothing looks at the image: what counts is its digest at the end.
func TestARecoveryFollowsEveryFile(t *testing.T) {
	at, s := history(t)
	s.files["db/"+replicatest.Name(3)] = replicatest.File(3, nil, at[2]) // the whole database
	for n := uint64(6); n <= 2*batch+1; n++ {
		s.files["db/"+replicatest.Name(n)] = replicatest.File(n, at[4], at[4])
	}
	end := uint64(2*batch + 1)
	follow := func(im *Image, to uint64) error {
		s.read = nil
		return im.Follow(t.Context(), s, "db/", to)
	}
	fresh := seeded(t, at[4], 0) // what lies there without a position is not used
	os.WriteFile(fresh.Path+"-wal", nil, 0o600)
	for _, im := range []*Image{{Path: filepath.Join(t.TempDir(), "new.db")}, fresh, seeded(t, at[1], 2)} {
		from := im.At
		if err := follow(im, end); err != nil || !im.is(at[4], end) || len(s.read) != int(end-from) {
			t.Errorf("from %d: %v, image at %d, %d files", from, err, im.At, len(s.read))
		}
		if left, _ := filepath.Glob(im.Path + "*"); len(left) != 1 {
			t.Errorf("beside the image: %q", left)
		}
	}
	const kept = 2 + 64 // the last file of the first batch
	name := "db/" + replicatest.Name(kept+3)
	sound := s.files[name]
	for what, c := range map[string]struct {
		file   []byte
		status int
		broken bool
	}{"missing": {nil, 0, true}, "cut short": {sound[:len(sound)-1], 0, true}, "of another position": {s.files["db/"+replicatest.Name(9)], 0, true}, "not readable now": {sound, 403, false}} {
		if s.files[name] = c.file; c.file == nil {
			delete(s.files, name)
		}
		s.answer = func(key string) int { return map[bool]int{true: c.status}[key == name] }
		im, broken := seeded(t, at[1], 2), (*Broken)(nil)
		err := follow(im, end)
		if !im.is(at[4], kept) || len(im.files) != 0 || errors.As(err, &broken) != c.broken || errors.Is(err, ErrDoubt) != c.broken || c.broken && broken.At != kept+3 || c.file == nil && !errors.Is(err, storage.ErrMissing) || err == nil || s.read[len(s.read)-1] != name {
			t.Errorf("a file that is %s: %v, image at %d", what, err, im.At)
		}
		s.files[name], s.answer = sound, func(string) int { return 0 }
		if err := follow(im, end); err != nil || !im.is(at[4], end) || len(s.read) != int(end-kept) {
			t.Errorf("a file that was %s: %v, image at %d", what, err, im.At)
		}
	}
	im := seeded(t, at[1], 2)
	s.files["db/"+replicatest.Name(3)] = replicatest.File(3, nil, rotted(t, at[2]))
	if err := im.Advance(t.Context(), s, "db/", 3, ends(2)); !errors.Is(err, ErrMismatch) {
		t.Errorf("a proof took a damaged row: %v", err)
	}
	s.answer = func(key string) int { return map[bool]int{true: 403}[key == "db/"+replicatest.Name(4)] }
	if err := follow(im, 4); !errors.Is(err, storage.ErrFinal) || im.At != 2 {
		t.Error(err)
	}
	if err := im.Advance(t.Context(), s, "db/", 3, ends(2)); !errors.Is(err, ErrMismatch) || im.At != 2 {
		t.Errorf("a proof after a recovery took a damaged row: %v", err)
	}
	if err := follow(im, 3); err != nil || im.At != 3 {
		t.Errorf("a recovery compared rows: %v", err)
	}
	os.WriteFile(im.Path, at[2], 0o600)
	if err := follow(im, 2); !errors.Is(err, ErrDoubt) || errors.As(err, new(*Broken)) || im.At != 0 {
		t.Errorf("another file in its place: %v", err)
	}
	if err := follow(&Image{Path: filepath.Join(t.TempDir(), "no", "folder.db")}, 1); err == nil || errors.Is(err, ErrDoubt) || len(s.read) != 0 {
		t.Errorf("no place for an image: %v", err)
	}
}

func TestAnyDoubtDiscardsTheImage(t *testing.T) {
	third, fourth := "db/"+replicatest.Name(3), "db/"+replicatest.Name(4)
	header := func(size uint32, first, last ltx.TXID) ltx.Header {
		return ltx.Header{PageSize: size, MinTXID: first, MaxTXID: last}
	}
	for what, damage := range map[string]func(at [][]byte, s *shelf, im *Image){
		"one byte":         func(_ [][]byte, s *shelf, _ *Image) { s.files[fourth][30] ^= 1 }, // of the header: some in the pages change nothing
		"its last byte":    func(_ [][]byte, s *shelf, _ *Image) { s.files[fourth][len(s.files[fourth])-1] ^= 1 },
		"another position": func(at [][]byte, s *shelf, _ *Image) { s.files[fourth] = replicatest.File(9, at[2], at[3]) },
		"the one before too": func(at [][]byte, s *shelf, _ *Image) {
			s.files[fourth] = replicatest.Encode(header(4096, 3, 4), at[2], at[3])
		},
		"the next one too": func(at [][]byte, s *shelf, _ *Image) {
			s.files[fourth] = replicatest.Encode(header(4096, 4, 5), at[2], at[3])
		},
		"pages of 8192 bytes": func(at [][]byte, s *shelf, _ *Image) {
			s.files[fourth] = replicatest.Encode(header(8192, 4, 4), nil, at[3][:8*8192])
		},
		"cut short":     func(_ [][]byte, s *shelf, _ *Image) { s.files[fourth] = s.files[fourth][:900] },
		"empty":         func(_ [][]byte, s *shelf, _ *Image) { s.files[fourth] = nil },
		"missing":       func(_ [][]byte, s *shelf, _ *Image) { delete(s.files, fourth) },
		"a gap":         func(_ [][]byte, s *shelf, _ *Image) { delete(s.files, third) },
		"an older file": func(_ [][]byte, s *shelf, _ *Image) { s.files[fourth] = s.files[third] },
		"swapped": func(_ [][]byte, s *shelf, _ *Image) {
			s.files[fourth], s.files[third] = s.files[third], s.files[fourth]
		},
		"pages left out": func(at [][]byte, s *shelf, _ *Image) {
			s.files[fourth] = replicatest.File(4, at[3][:len(at[3])-4096], at[3][:len(at[3])-4096])
		},
		"one too early": func([][]byte, *shelf, *Image) {},
		"one too late":  func([][]byte, *shelf, *Image) {},
		"behind":        func([][]byte, *shelf, *Image) {},
		"the image, where no check looks": func(at [][]byte, _ *shelf, im *Image) {
			b := bytes.Clone(at[1])
			b[60] ^= 1 // the user version
			os.WriteFile(im.Path, b, 0o600)
		},
		"a log beside the image": func(_ [][]byte, _ *shelf, im *Image) { os.WriteFile(im.Path+"-wal", []byte("x"), 0o600) },
		"a link to the image": func(_ [][]byte, _ *shelf, im *Image) {
			os.Rename(im.Path, filepath.Dir(im.Path)+"/other.db")
			os.Symlink("other.db", im.Path)
		},
		"no image": func(_ [][]byte, _ *shelf, im *Image) { os.Rename(im.Path, im.Path+".old") }, // a crash can leave that
	} {
		at, s := history(t)
		im := seeded(t, at[1], 2)
		damage(at, s, im)
		to, last := uint64(4), int64(3)
		switch what {
		case "one too early":
			to = 3
		case "one too late":
			to = 5
		case "behind": // though the image would pass there
			to, last = 1, 1
		}
		err := im.Advance(t.Context(), s, "db/", to, ends(last))
		if !errors.Is(err, ErrDoubt) || im.At != 0 || im.SHA256 != "" || im.files != nil || strings.HasPrefix(what, "pages of") && !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v, image at %d", what, err, im.At)
		}
		if left, _ := filepath.Glob(im.Path + "*"); len(left) != 0 {
			t.Errorf("%s: %q is still there", what, left)
		}
		s.read = nil
		if err := im.Advance(t.Context(), s, "db/", 4, ends(3)); !errors.Is(err, ErrDoubt) || len(s.read) != 0 {
			t.Errorf("%s: and then, with no image: %v, read %q", what, err, s.read)
		}
	}
	at, s := history(t)
	im := seeded(t, at[1], 2)
	os.MkdirAll(im.Path+"-wal/x", 0o700)
	if err := im.Advance(t.Context(), s, "db/", 4, ends(3)); !errors.Is(err, ErrDoubt) || !strings.Contains(err.Error(), "remove "+im.Path+"-wal") {
		t.Errorf("what can't be removed is not told: %v", err)
	}
}

func TestWhatIsNoDoubtKeepsTheImage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at, s := history(t)
		im := seeded(t, at[1], 2)
		for status, want := range map[int]error{503: storage.ErrRanOut, 403: storage.ErrFinal} {
			s.answer = func(key string) int {
				if key == "db/"+replicatest.Name(4) {
					return status
				}
				return 0
			}
			if err := im.Advance(t.Context(), s, "db/", 4, ends(3)); !errors.Is(err, want) || errors.Is(err, ErrDoubt) || !im.is(at[1], 2) {
				t.Errorf("status %d: %v", status, err)
			}
		}
		s.answer, s.read = func(string) int { return 0 }, nil
		fifth := "db/" + replicatest.Name(5)
		good := s.files[fifth]
		s.files[fifth] = replicatest.File(5, nil, at[4])
		os.Mkdir(im.Path+".old", 0o700)
		if err := im.Advance(t.Context(), s, "db/", 5, ends(4)); err == nil || errors.Is(err, ErrDoubt) || errors.Is(err, ErrMismatch) || !im.is(at[1], 2) {
			t.Errorf("no place for the image before: %v", err)
		}
		s.files[fifth] = good
		delete(im.files, fifth)
		if err := im.Advance(t.Context(), s, "db/", 5, ends(4)); err != nil || !im.is(at[4], 5) || len(s.read) != 3 {
			t.Errorf("afterwards: %v, read %q", err, s.read) // the third file is not read again
		}
		im = seeded(t, at[1], 2)
		s.answer = func(key string) int { return map[string]int{fifth: 403}[key] }
		if err := im.Advance(t.Context(), s, "db/", 5, ends(4)); !errors.Is(err, storage.ErrFinal) || !im.is(at[1], 2) {
			t.Errorf("refused: %v", err)
		}
		if err := im.Advance(t.Context(), s, "other/", 4, ends(3)); !errors.Is(err, ErrDoubt) {
			t.Errorf("another replica was brought up to date with this one's files: %v", err)
		}
	})
}

// rotted is the database with a row changed that no command writes, as damage on the disk would leave it.
func rotted(t *testing.T, b []byte) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.db")
	werr := os.WriteFile(path, b, 0o600)
	db, err := sql.Open("sqlite", path)
	if err == nil {
		_, err = db.Exec("UPDATE schema_migration SET factory_version = 'x' WHERE id = (SELECT min(id) FROM schema_migration)")
	}
	err = errors.Join(werr, err, db.Close())
	b, rerr := os.ReadFile(path)
	if err := errors.Join(err, rerr); err != nil {
		t.Fatal(err)
	}
	return b
}

// A file with every page is taken wherever it stands among the files, when every row is what the image before it had or
// a later command wrote.
func TestAWholeDatabaseIsComparedWithTheImageBefore(t *testing.T) {
	for _, whole := range []uint64{3, 4, 5} {
		at, s := history(t)
		name := "db/" + replicatest.Name(whole)
		s.files[name] = replicatest.File(whole, nil, at[whole-1])
		im := seeded(t, at[1], 2)
		if err := im.Advance(t.Context(), s, "db/", 5, ends(4)); err != nil || !im.is(at[4], 5) {
			t.Errorf("a whole file at %d: %v", whole, err)
		}
		if left, _ := filepath.Glob(im.Path + "*"); len(left) != 1 {
			t.Errorf("beside the image: %q", left)
		}
		s.files[name] = replicatest.File(whole, nil, rotted(t, at[whole-1]))
		im = seeded(t, at[1], 2)
		for range 2 { // and again: nothing makes it right
			if err := im.Advance(t.Context(), s, "db/", 5, ends(4)); !errors.Is(err, ErrMismatch) || !im.is(at[1], 2) {
				t.Errorf("a damaged row at %d: %v", whole, err)
			}
		}
		if left, _ := filepath.Glob(im.Path + "*"); len(left) != 1 {
			t.Errorf("beside the image: %q", left)
		}
	}
}
