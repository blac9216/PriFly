package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/superfly/ltx"
)

// chain is a run of replica positions, 1 to its length: the database at each, as SQLite left it, the level-0 file
// that leads there, by its key in the store, and the results of its commands. The reader writes none of it.
type chain struct {
	dir     string // holds an intact local copy of every file, where Litestream keeps its own
	db      [][]byte
	files   map[string][]byte
	results []string
	seq     []int64 // the last sequence at each position
}

// encode writes the pages of next that differ from prev as a file of positions lo to hi.
func encode(t *testing.T, lo, hi uint64, prev, next []byte) []byte {
	t.Helper()
	const size = 4096
	var b bytes.Buffer
	e, _ := ltx.NewEncoder(&b)
	err := e.EncodeHeader(ltx.Header{Version: ltx.Version, Flags: ltx.HeaderFlagNoChecksum, PageSize: size, Commit: uint32(len(next) / size),
		MinTXID: ltx.TXID(lo), MaxTXID: ltx.TXID(hi)})
	for i := 0; err == nil && i < len(next); i += size {
		if page := next[i : i+size]; i+size > len(prev) || !bytes.Equal(page, prev[i:i+size]) {
			err = e.EncodePage(ltx.PageHeader{Pgno: uint32(i/size + 1)}, page)
		}
	}
	if err := errors.Join(err, e.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// newChain writes a small database on the real layout: commands, growth, pages freed inside it, and an incremental
// vacuum that shrinks it without rewriting every page.
func newChain(t *testing.T) *chain {
	t.Helper()
	c := &chain{dir: t.TempDir(), files: map[string][]byte{}}
	miniDB(t, c.dir)
	path := filepath.Join(c.dir, "q13.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, fixtureSeq, _, err := readState(db)
	st := &runState{Run: 1, Dir: c.dir, Seed: 9216, Lineage: testLineage, FixtureSeq: fixtureSeq}
	local := filepath.Join(c.dir, ".q13.db-litestream", "ltx")
	if err := errors.Join(err, os.MkdirAll(filepath.Join(local, "0000"), 0o700)); err != nil {
		t.Fatal(err)
	}
	var prev []byte
	for i, change := range []string{"PRAGMA auto_vacuum = INCREMENTAL; VACUUM; CREATE TABLE churn (b)", "", "INSERT INTO churn SELECT randomblob(3000) FROM sqlite_schema LIMIT 40", "", "",
		"DELETE FROM churn WHERE rowid % 3 = 1", "PRAGMA incremental_vacuum", ""} {
		if change != "" {
			_, err = db.Exec(change)
		} else if _, err = commit(st, []string{fmt.Sprint(len(c.results) + 1), "0"}); err == nil {
			var r string
			r, err = resultAt(db, fixtureSeq+int64(len(c.results))+1)
			c.results = append(c.results, r)
		}
		_, cerr := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
		next, rerr := os.ReadFile(path)
		key := level0Key(uint64(i + 1))
		c.files[key] = encode(t, uint64(i+1), uint64(i+1), prev, next)
		if err := errors.Join(err, cerr, rerr, os.WriteFile(filepath.Join(local, key), c.files[key], 0o600)); err != nil {
			t.Fatalf("change %d: %v", i, err)
		}
		c.db, c.seq, prev = append(c.db, next), append(c.seq, int64(len(c.results))), next
	}
	return c
}

// seeded is an image holding body, which its record says is the database at position at.
func (c *chain) seeded(t *testing.T, at int, body []byte) *image {
	t.Helper()
	im := &image{path: filepath.Join(t.TempDir(), "image.db"), at: uint64(at), sha256: fmt.Sprintf("%x", sha256.Sum256(c.db[at-1]))}
	if err := os.WriteFile(im.path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return im
}

// broken is the file of a position whose pages leave the database that change makes of the one before it.
func (c *chain) broken(t *testing.T, txid uint64, change string) []byte {
	t.Helper()
	return encode(t, txid, txid, c.db[txid-2], c.changed(t, txid, change))
}

func (c *chain) changed(t *testing.T, txid uint64, change string) []byte {
	t.Helper()
	path := c.seeded(t, int(txid-1), c.db[txid-2]).path
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(change + "; PRAGMA wal_checkpoint(TRUNCATE)")
	next, rerr := os.ReadFile(path)
	if err := errors.Join(err, rerr, db.Close()); err != nil {
		t.Fatal(err)
	}
	return next
}

// serveFiles is a store holding files, where nil is a missing one. A first read gets the version in once, if there is one.
func serveFiles(t *testing.T, files, once map[string][]byte) objects {
	var read sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/")
		b, ok := once[key]
		if _, again := read.LoadOrStore(key, true); again || !ok {
			b = files[key]
		}
		if b == nil {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return objects{base: srv.URL + "/"}
}

func TestImageEqualsTheDatabaseAtEachPosition(t *testing.T) {
	c := newChain(t)
	o := serveFiles(t, c.files, nil)
	for _, step := range []int{1, 2, 7} { // one position at a time, two, and all at once
		im := c.seeded(t, 1, c.db[0])
		for at := 1; at+step <= len(c.db); at += step {
			i, j := c.seq[at-1], c.seq[at+step-1]
			if err := im.verify(o, &runState{Dir: c.dir, Lineage: testLineage}, uint64(at+step), i+1, c.results[i:j]); err != nil {
				t.Fatalf("position %d by %d: %v", at+step, step, err)
			}
			got, _ := os.ReadFile(im.path)
			if !bytes.Equal(got, c.db[at+step-1]) || im.at != uint64(at+step) || im.sha256 != fmt.Sprintf("%x", sha256.Sum256(got)) {
				t.Fatalf("position %d by %d: the image differs from the database: %+v", at+step, step, im)
			}
		}
	}
	if len(c.db[2]) <= len(c.db[1]) || len(c.db[6]) >= len(c.db[5]) {
		t.Fatal("the database did not grow and shrink")
	}
}

// V03c and V03g: each fault is refused and the image discarded with no page written, while the local copy of every
// file stays intact; the last cases fail a check of the image the files made.
func TestImageRefusesDamage(t *testing.T) { refusesDamage(t, newChain(t)) }

func refusesDamage(t *testing.T, c *chain) {
	const at, to = 3, 7
	seed, first, results := c.db[at-1], c.seq[at-1]+1, c.results[c.seq[at-1]:c.seq[to-1]]
	flip := func(b []byte, i int) []byte { b = bytes.Clone(b); b[i] ^= 1; return b }
	k, before, last, n := level0Key(to), level0Key(to-1), c.files[level0Key(to)], len(c.files[level0Key(to)])
	unseen := flip(seed, bytes.Index(seed, []byte(factoryVersion)))
	if err := checkImage(c.seeded(t, at, unseen).path, testLineage, first, nil); err != nil {
		t.Fatalf("a check of the content sees the changed byte: %v", err)
	}
	type remote = map[string][]byte
	for _, x := range []struct {
		name          string
		remote        remote
		image         []byte
		to            uint64
		lineage       string
		results       []string
		reason, after string // the refusal before a page is written, or after
	}{
		{"corrupt page", remote{k: flip(last, n/2)}, seed, to, testLineage, results, k, ""},
		{"corrupt header", remote{k: flip(last, 40)}, seed, to, testLineage, results, k, ""},
		{"corrupt checksum", remote{before: flip(c.files[before], len(c.files[before])-1)}, seed, to, testLineage, results, "checksum mismatch", ""},
		{"removed", remote{k: nil}, seed, to, testLineage, results, "status 404", ""},
		{"truncated", remote{k: last[:n-1]}, seed, to, testLineage, results, k, ""},
		{"swapped for an older file", remote{level0Key(at + 1): c.files[level0Key(at)]}, seed, to, testLineage, results, "holds positions", ""},
		{"reordered", remote{k: c.files[before], before: last}, seed, to, testLineage, results, "holds positions", ""},
		{"from an older position", remote{k: encode(t, to-1, to, c.db[to-2], c.db[to-1])}, seed, to, testLineage, results, "holds positions", ""},
		{"to a newer position", remote{k: encode(t, to, to+1, c.db[to-2], c.db[to-1])}, seed, to, testLineage, results, "holds positions", ""},
		{"every page, after a VACUUM", remote{k: encode(t, to, to, nil, c.changed(t, to, "VACUUM"))}, seed, to, testLineage, results, errWholeDatabase.Error(), ""},
		{"every page, resent before other files", remote{level0Key(at + 2): encode(t, at+2, at+2, nil, c.db[at+1])}, seed, to, testLineage, results, errWholeDatabase.Error(), ""},
		{"image byte no other check sees", nil, unseen, to, testLineage, results, "not the recorded", ""},
		{"image cut short", nil, seed[:len(seed)-4096], to, testLineage, results, "not the recorded", ""},
		{"no new position", nil, seed, at, testLineage, nil, "is not after", ""},
		{"integrity", remote{k: c.broken(t, to, `PRAGMA writable_schema = ON; UPDATE sqlite_schema SET rootpage =
			(SELECT rootpage FROM sqlite_schema WHERE name = 'project') WHERE name = 'requirement'`)}, seed, to, testLineage, results, "", "integrity check"},
		{"a row's own rule", remote{k: c.broken(t, to, `PRAGMA ignore_check_constraints = ON; UPDATE schema_migration SET factory_version = ''`)}, seed, to, testLineage, results, "", "integrity check"},
		{"foreign key", remote{k: c.broken(t, to, `PRAGMA foreign_keys = OFF; UPDATE requirement SET project_id = 'none'
			WHERE id = (SELECT min(id) FROM requirement)`)}, seed, to, testLineage, results, "", "1 foreign-key violations"},
		{"migration lineage", remote{k: c.broken(t, to, "UPDATE schema_migration SET checksum = '"+strings.Repeat("0", 64)+"'")},
			seed, to, testLineage, results, "", "0 foreign-key violations, migration lineage"},
		{"another lineage", nil, seed, to, strings.Repeat("f", 32), results, "", "replica lineage"},
		{"a member missing", nil, seed, to, testLineage, append(results[:len(results):len(results)], "x"), "", "ends at sequence"},
		{"a member unlisted", nil, seed, to, testLineage, results[:len(results)-1], "", "ends at sequence"},
		{"another result", nil, seed, to, testLineage, append([]string{"x"}, results[1:]...), "", "has result"},
		{"another last result", nil, seed, to, testLineage, append(results[:len(results)-1:len(results)-1], "x"), "", "has result"},
	} {
		t.Run(x.name, func(t *testing.T) {
			files := maps.Clone(c.files)
			maps.Copy(files, x.remote)
			im := c.seeded(t, at, x.image)
			kept := im.path + ".kept" // a second name for the same file, which still shows it once the image is removed
			if err := os.Link(im.path, kept); err != nil {
				t.Fatal(err)
			}
			err := im.verify(serveFiles(t, files, nil), &runState{Dir: c.dir, Lineage: x.lineage}, x.to, first, x.results)
			left, _ := os.ReadFile(kept)
			if err == nil || !strings.Contains(err.Error(), x.reason+x.after) {
				t.Fatalf("got %v, want a refusal naming %q", err, x.reason+x.after)
			}
			if _, serr := os.Stat(im.path); !os.IsNotExist(serr) || im.sha256 != "" || im.at != 0 {
				t.Errorf("the image was kept: %+v %v", im, serr)
			}
			if x.after == "" && !bytes.Equal(left, x.image) {
				t.Error("a page was written before the refusal")
			}
		})
	}
}

// A file with every page but one is an ordinary file, though its pages are the same as the refused one's.
func TestImageAcceptsEveryPageButOne(t *testing.T) {
	c := newChain(t)
	const to = 8
	last, next := c.db[to-2], c.db[to-1]
	kept := -1
	other := bytes.Clone(next)
	for i := range other {
		other[i] ^= 1
	}
	for i := 4096; kept < 0; i += 4096 { // a page that this position leaves as it was
		if bytes.Equal(last[i:i+4096], next[i:i+4096]) {
			kept = i
			copy(other[i:], next[i:i+4096])
		}
	}
	for _, x := range []struct {
		prev []byte
		want error
	}{{other, nil}, {nil, errWholeDatabase}} {
		im := c.seeded(t, to-1, last)
		c.files[level0Key(to)] = encode(t, to, to, x.prev, next)
		err := im.verify(serveFiles(t, c.files, nil), &runState{Dir: c.dir, Lineage: testLineage}, to, c.seq[to-2]+1, c.results[c.seq[to-2]:])
		if !errors.Is(err, x.want) {
			t.Fatalf("without page %d: %v, want %v", kept/4096+1, err, x.want)
		}
		if got, _ := os.ReadFile(im.path); x.want == nil && !bytes.Equal(got, next) {
			t.Fatal("the image differs from the database")
		}
	}
}

// lz4 v4.1.23 is retracted for a fault in a method that ltx does not call (source register, S82), so nothing here may
// call lz4 itself.
func TestProbeDoesNotImportLZ4(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", "{{.Imports}} {{.TestImports}}", "./...").Output()
	if err != nil || !strings.Contains(string(out), "superfly/ltx") || strings.Contains(string(out), "pierrec/lz4") {
		t.Fatalf("direct imports %s %v", out, err)
	}
}
