package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/store"
)

const testLineage = "0123456789abcdef0123456789abcdef"

func TestPlanBoundsAreWithinTheTicketAndUseNothing(t *testing.T) {
	for _, c := range []struct {
		what  string
		bytes int64
		ok    bool
	}{
		{"fixture", 0, true}, {"renewal", 0, true}, {"group", 0, true}, {"attempt-result", 1 << 20, true}, {"target-reconciliation", maxObject, true},
		{"fixture", 1, false}, {"renewal", 5, false}, {"audit", 5, false}, {"attempt-result", 0, false}, {"attempt-result", maxObject + 1, false}, {"other", 5, false},
	} {
		out, err := plan([]string{"1", c.what, fmt.Sprint(c.bytes), "0", "0", "0"})
		if (err == nil) != c.ok {
			t.Errorf("plan %s %d: %v, want ok %v", c.what, c.bytes, err, c.ok)
			continue
		}
		if !c.ok {
			continue
		}
		b, w, r := out["planBytes"].(int64), out["planWrites"].(int), out["planRequests"].(int)
		want := c.bytes + 65<<20
		if w, ok := map[string]int64{"fixture": 129, "group": 132, "renewal": 132}[c.what]; ok {
			want = w << 20
		}
		if b != want || b > 256<<20 || w < 1 || w > 1024 || r < 1 || r > 8192 {
			t.Errorf("plan %s: bound %d %d %d, want %d bytes within the 256 MiB/1,024/8,192 ticket", c.what, b, w, r, want)
		}
		if out["bytes"] != int64(0) || out["writes"] != int64(0) || out["requests"] != int64(0) {
			t.Errorf("plan %s reports remote use %v", c.what, out)
		}
	}
	// The fixture's own first file, a compaction of it inside the step, and the record after both: all fit, at the ceiling.
	out, _ := plan([]string{"1", "fixture", "0", "0", "0", "0"})
	m := &meter{}
	s, _ := m.begin(lane, out["planBytes"].(int64), int64(out["planWrites"].(int)), int64(out["planRequests"].(int)))
	for _, body := range []int64{dbMaxBytes, dbMaxBytes, 1 << 20} {
		if err := m.admit(s, true, body); err != nil {
			t.Errorf("a fixture with a compaction inside it: %d bytes: %v", body, err)
		}
	}
	if out, err := plan([]string{"1", "audit", "0", "0", "0", "0"}); err != nil || out["planBytes"] != int64(0) || out["planWrites"] != 0 || out["planRequests"] != planRequests {
		t.Errorf("plan audit %v %v, want requests and no upload", out, err)
	}
	if out, err := declare(nil); err != nil || out["bytes"] != int64(0) || out["writes"] != int64(0) || out["requests"] != int64(0) {
		t.Errorf("declare %v %v, want no use", out, err)
	}
}

// fakeStore is the gateway as cas sees it: one coordination record with an ETag, and a hook between a GET and
// the next PUT.
type fakeStore struct {
	mu       sync.Mutex
	body     []byte
	version  int
	ifMatch  []string
	noETag   bool
	afterGet func(*fakeStore)
	afterPut func(*fakeStore)
}

func (f *fakeStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	etag := fmt.Sprintf(`"v%d"`, f.version)
	switch r.Method {
	case "GET":
		if !f.noETag {
			w.Header().Set("ETag", etag)
		}
		_, _ = w.Write(f.body)
		if f.afterGet != nil {
			f.afterGet(f)
			f.afterGet = nil
		}
	case "PUT":
		f.ifMatch = append(f.ifMatch, r.Header.Get("If-Match"))
		if r.Header.Get("If-Match") != etag {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		f.body, _ = io.ReadAll(r.Body)
		f.version++
		if f.afterPut != nil {
			f.afterPut(f)
			f.afterPut = nil
		}
	}
}

// casState is a run whose fixture ends at application sequence 100.
func casState(dir string) *runState {
	return &runState{Dir: dir, Bucket: "b", BucketRef: "bucket:example", Prefix: "p/", Lineage: testLineage, Factory: "fac_" + strings.Repeat("1", 32),
		FixtureSeq: 100}
}

func coordinationAt(t *testing.T, st *runState, seq int64, txid string, change func(map[string]any)) []byte {
	t.Helper()
	rec := coordinationRecord(st, st.FixtureSeq+seq, txid)
	if change != nil {
		change(rec)
	}
	b, err := store.Canonical(rec)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func casSetup(t *testing.T, seq int64) (*runState, *fakeStore) {
	f := &fakeStore{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "port"), []byte(u.Port()), 0o600); err != nil {
		t.Fatal(err)
	}
	st := casState(dir)
	f.body = coordinationAt(t, st, seq, "0000000000000001", nil)
	return st, f
}

func TestCASMovesTheCoordinationRecordOnlyFromItsPredecessor(t *testing.T) {
	st, f := casSetup(t, 4)
	_ = os.WriteFile(filepath.Join(st.Dir, "litestream.yml"), nil, 0o600)
	f.body = coordinationAt(t, st, 4, "0000000000000001", func(r map[string]any) { // the fixture's; the one-command path writes none
		r["receipt"], _ = receipt(st, &position{4, 1, strings.Repeat("a", 64)}, nil)
	})
	out, err := cas(st, []string{"5", "00000000000000aa"})
	if err != nil || out["casSeq"] != int64(5) || out["casTxid"] != "00000000000000aa" {
		t.Fatalf("cas: %v %v", out, err)
	}
	if len(f.ifMatch) != 1 || f.ifMatch[0] != `"v0"` {
		t.Fatalf("PUT carried If-Match %q, want the ETag it read", f.ifMatch)
	}
	if string(f.body) != string(coordinationAt(t, st, 5, "00000000000000aa", nil)) {
		t.Fatalf("wrote %s", f.body)
	}
	for _, c := range [][]string{{"5", "00000000000000ab"}, {"7", "00000000000000ab"}, {"6", "AB"}, {"6", "00000000000000a"}} {
		if _, err := cas(st, c); err == nil {
			t.Errorf("cas %v succeeded", c)
		}
	}
	for name, change := range map[string]func(*runState){
		"another lineage's record":     func(st *runState) { st.Lineage = strings.Repeat("f", 32) },
		"another Factory's record":     func(st *runState) { st.Factory = "fac_" + strings.Repeat("2", 32) },
		"a record at another sequence": func(st *runState) { st.FixtureSeq = 99 },
	} {
		st, f = casSetup(t, 4)
		change(st)
		if _, err := cas(st, []string{"5", "00000000000000aa"}); err == nil || len(f.ifMatch) != 0 {
			t.Errorf("cas onto %s: %v, %d PUTs", name, err, len(f.ifMatch))
		}
	}
	st, f = casSetup(t, 4)
	f.body = coordinationAt(t, st, 4, "0000000000000001", func(r map[string]any) { r["generation"] = 1 })
	if _, err := cas(st, []string{"5", "00000000000000aa"}); err == nil || len(f.ifMatch) != 0 {
		t.Errorf("cas onto a record its schema refuses: %v, %d PUTs", err, len(f.ifMatch))
	}
	st, f = casSetup(t, 4)
	f.afterGet = func(f *fakeStore) { f.version++ } // another writer between the read and the write
	if _, err := cas(st, []string{"5", "00000000000000aa"}); err == nil {
		t.Error("cas succeeded after losing the race")
	}
	if len(f.ifMatch) != 1 {
		t.Errorf("a lost CAS was retried: %d PUTs", len(f.ifMatch))
	}
	st, f = casSetup(t, 4)
	f.afterPut = func(f *fakeStore) { f.body = coordinationAt(t, st, 9, "0000000000000009", nil) }
	if out, err := cas(st, []string{"5", "00000000000000aa"}); err != nil || out["casSeq"] != int64(9) || out["casTxid"] != "0000000000000009" {
		t.Errorf("cas reports %v (%v), not what it read back", out, err)
	}
	for name, change := range map[string]func(map[string]any){
		"another lineage": func(r map[string]any) { r["replica"].(map[string]any)["lineage"] = strings.Repeat("f", 32) },
		"another Factory": func(r map[string]any) { r["factory"].(map[string]any)["id"] = "fac_" + strings.Repeat("2", 32) },
		"no schema":       func(r map[string]any) { r["generation"] = 1 },
	} {
		st, f = casSetup(t, 4)
		f.afterPut = func(f *fakeStore) { f.body = coordinationAt(t, st, 5, "00000000000000aa", change) }
		if _, err := cas(st, []string{"5", "00000000000000aa"}); err == nil {
			t.Errorf("cas accepted a read-back of %s", name)
		}
	}
	st, f = casSetup(t, 4)
	f.noETag = true // a store that gives no ETag leaves nothing to make the write conditional on
	if _, err := cas(st, []string{"5", "00000000000000aa"}); err == nil || len(f.ifMatch) != 0 {
		t.Errorf("cas with no ETag: %v, %d PUTs", err, len(f.ifMatch))
	}
}

// objStore is the gateway as artifact and fixture see it: PUT with If-None-Match, GET, and a hook that
// changes what a GET returns.
type objStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	puts    []string
	corrupt bool
}

func (o *objStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := r.URL.Path
	switch r.Method {
	case "PUT":
		o.puts = append(o.puts, key+" "+r.Header.Get("If-None-Match"))
		if _, ok := o.objects[key]; ok && r.Header.Get("If-None-Match") == "*" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		o.objects[key], _ = io.ReadAll(r.Body)
	case "GET":
		b, ok := o.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if o.corrupt {
			b = append([]byte{'x'}, b[1:]...)
		}
		_, _ = w.Write(b)
	}
}

func objSetup(t *testing.T) (*runState, *objStore) {
	o := &objStore{objects: map[string][]byte{}}
	srv := httptest.NewServer(o)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "port"), []byte(u.Port()), 0o600); err != nil {
		t.Fatal(err)
	}
	return &runState{Dir: dir, Bucket: "b", Prefix: "p/", Lineage: "L", Seed: 9216}, o
}

func TestArtifactUploadsOnceAndVerifiesTheReadBack(t *testing.T) {
	st, o := objSetup(t)
	out, err := artifact(st, []string{"3", "finding-review", "65536"})
	if err != nil {
		t.Fatal(err)
	}
	want := payload(9216, 3, "finding-review", 65536)
	key := "/b/p/artifacts/" + out["payloadSha256"].(string)
	if !bytesEqual(o.objects[key], want) || out["payloadBytes"] != int64(65536) || len(o.puts) != 1 || o.puts[0] != key+" *" {
		t.Fatalf("upload %v puts %v", out, o.puts)
	}
	if b, err := os.ReadFile(st.staged(3)); err != nil || !strings.Contains(string(b), `"N":3,"Kind":"finding-review","PayloadSha256":"`+out["payloadSha256"].(string)) {
		t.Fatalf("staged %s %v", b, err)
	}
	if _, err := artifact(st, []string{"3", "finding-review", "65536"}); err == nil {
		t.Fatal("an existing artifact was uploaded over")
	}
	st, o = objSetup(t)
	o.corrupt = true
	if _, err := artifact(st, []string{"3", "finding-review", "65536"}); err == nil {
		t.Fatalf("a read-back that differs was accepted: %v", err)
	}
	if _, err := os.Stat(st.staged(3)); err == nil {
		t.Fatal("a read-back that differs was staged")
	}
	st, _ = objSetup(t)
	for _, bad := range [][]string{{"0", "finding-review", "10"}, {"1", "renewal", "10"}, {"1", "finding-review", "0"}, {"1", "finding-review", "134217729"}} {
		if _, err := artifact(st, bad); err == nil {
			t.Errorf("artifact %v accepted", bad)
		}
	}
}

func bytesEqual(a, b []byte) bool { return string(a) == string(b) }

// fakeLitestream answers the control socket's /sync with the given TXIDs.
func fakeLitestream(t *testing.T, dir string, txid, replicated uint64) {
	ln, err := net.Listen("unix", filepath.Join(dir, "l.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/sync" || req["wait"] != true || req["path"] != filepath.Join(dir, "q13.db") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, `{"status":"ok","txid":%d,"replicated_txid":%d}`, txid, replicated)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
}

// settings reads the connection's own values, and refuses each one that is not P4's.
func TestSettingsAreReadBackAndOnlyP4sPass(t *testing.T) {
	dir := t.TempDir()
	miniDB(t, dir)
	db, err := openDB(filepath.Join(dir, "q13.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got, err := settings(db); err != nil || got != "sqlite=3.54.1 journal_mode=wal synchronous=2 foreign_keys=1" {
		t.Fatalf("settings %q, %v", got, err)
	}
	for _, c := range []struct{ change, want, back string }{
		{"PRAGMA foreign_keys=0", "foreign_keys=0", "PRAGMA foreign_keys=1"},
		{"PRAGMA synchronous=NORMAL", "synchronous=1", "PRAGMA synchronous=FULL"},
		{"PRAGMA synchronous=EXTRA", "synchronous=3", "PRAGMA synchronous=FULL"},
		{"PRAGMA journal_mode=DELETE", "journal_mode=delete", "PRAGMA journal_mode=WAL"},
	} {
		if _, err := db.Exec(c.change); err != nil {
			t.Fatal(err)
		}
		if got, err := settings(db); err == nil || got != "" || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: settings %q, %v; want a refusal naming %s", c.change, got, err, c.want)
		}
		if _, err := db.Exec(c.back); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := settings(db); err != nil {
		t.Errorf("P4's settings restored: %v", err)
	}
	// SQLite cannot give an in-memory database a WAL, and says so only when asked what is in force.
	if mem, err := openDB(":memory:"); err == nil || mem != nil || !strings.Contains(err.Error(), "journal_mode=memory") {
		t.Errorf("openDB of a database that cannot hold a WAL: %v, %v; want a refusal", mem, err)
	}
}

// miniDB is a database with Item L's layout, the provenance table and one command at application sequence 1,
// for the steps that read the sequence but not the fixture.
func miniDB(t *testing.T, dir string) {
	t.Helper()
	db, err := openDB(filepath.Join(dir, "q13.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lin, err := store.Lineage()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyDisposable(context.Background(), db, lin, factoryVersion, time.Now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(provenanceDDL); err != nil {
		t.Fatal(err)
	}
	tx, _ := db.Begin()
	defer tx.Rollback()
	w, err := newWriter(tx, 9216, nil, randomID)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{w: w, seed: 9216}
	if err := f.planning(); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO q13_fixture_provenance VALUES (1, 'g', 9216, ?, ?)", testLineage, w.seq); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// put refuses a record its family's schema refuses, and a record that is not canonical JSON.
func TestWriterRefusesARecordItsSchemaRefuses(t *testing.T) {
	dir := t.TempDir()
	miniDB(t, dir)
	db, _ := openDB(filepath.Join(dir, "q13.db"))
	defer db.Close()
	tx, _ := db.Begin()
	defer tx.Rollback()
	w, err := newWriter(tx, 9216, nil, randomID)
	if err != nil {
		t.Fatal(err)
	}
	w.begin("2026-01-01T00:00:00Z")
	good := map[string]any{"kind": "work_item_dependency", "schema_version": 1, "id": w.newID("dep"), "revision": 1, "provenance": w.provenance(),
		"work_item": ref("wi_"+testLineage, "work_item"), "prerequisite": rref("wi_"+testLineage, "work_item", 1), "condition": "c"}
	if err := w.put(good); err != nil {
		t.Fatalf("a valid record: %v", err)
	}
	delete(good, "condition")
	if err := w.put(good); err == nil {
		t.Fatal("a record without a required field was accepted")
	}
	good["condition"] = 1.5
	if err := w.put(good); err == nil {
		t.Fatal("a record with a non-integer number was accepted")
	}
	if len(w.queued) != 1 {
		t.Fatalf("%d records queued, want the valid one", len(w.queued))
	}
}

// renewOnce commits a renewal on a mini database: one more application sequence.
func renewOnce(t *testing.T, dir string) {
	t.Helper()
	db, _ := openDB(filepath.Join(dir, "q13.db"))
	defer db.Close()
	tx, _ := db.Begin()
	defer tx.Rollback()
	w, err := newWriter(tx, 9216, nil, randomID)
	if err != nil {
		t.Fatal(err)
	}
	w.begin(time.Now().UTC().Format(time.RFC3339Nano))
	if err := w.end(renewalType, "test", "test"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestSyncWaitsForTheRemoteAtTheCommittedSequence(t *testing.T) {
	sync := func(txid, replicated uint64, seq string) (map[string]any, error) {
		dir := t.TempDir()
		miniDB(t, dir)
		fakeLitestream(t, dir, txid, replicated)
		return syncStep(&runState{Dir: dir, Lineage: testLineage}, []string{seq})
	}
	if out, err := sync(0x2a, 0x2a, "0"); err != nil || out["txid"] != "000000000000002a" || out["lineage"] != testLineage {
		t.Fatalf("sync %v %v", out, err)
	}
	if _, err := sync(0x2a, 0x2a, "1"); err == nil {
		t.Fatal("sync at a sequence the database is not at")
	}
	if _, err := sync(0x2a, 0x29, "0"); err == nil {
		t.Fatal("a sync whose replica is behind was accepted")
	}
	if _, err := sync(0, 0, "0"); err == nil {
		t.Fatal("a sync that reports TXID 0 was accepted")
	}
	// Litestream's own transaction can reach the replica before the sync answers: the replica is ahead, and
	// the step reports the local TXID.
	if out, err := sync(0x2a, 0x2b, "0"); err != nil || out["txid"] != "000000000000002a" {
		t.Fatalf("a sync whose replica is ahead of the database: %v %v, want the local TXID", out, err)
	}
	// The database ahead of SEQ, with a replica that agrees with it: only the sequence check refuses.
	dir := t.TempDir()
	miniDB(t, dir)
	renewOnce(t, dir)
	fakeLitestream(t, dir, 0x2a, 0x2a)
	st := &runState{Dir: dir, Lineage: testLineage}
	if _, err := syncStep(st, []string{"1"}); err != nil {
		t.Fatalf("sync at the committed sequence: %v", err)
	}
	if _, err := syncStep(st, []string{"0"}); err == nil {
		t.Fatal("a sync at sequence 0 of a database at sequence 1 was accepted")
	}
}

// fakeRestore makes the run's Litestream a stand-in whose "restore" copies the database in from to -o and prints the
// TXID it was asked for, if it is given the step's name.
func fakeRestore(t *testing.T, st *runState, from string) {
	t.Helper()
	db, _ := openDB(filepath.Join(from, "q13.db"))
	_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	db.Close()
	st.Litestream, st.step = filepath.Join(st.Dir, "litestream"), "lane-7"
	script := "#!/bin/sh\n[ \"$PROBE_STEP\" = lane-7 ] || exit 1\nwhile [ $# -gt 1 ]; do case $1 in -txid) t=$2;; -o) o=$2;; esac; shift; done\ncp " + filepath.Join(from, "q13.db") + " \"$o\" && printf '{\"txid\":\"%s\"}' \"$t\"\n"
	if err := os.WriteFile(st.Litestream, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

// lineageSetup is a run whose source copy is finished, and whose writer's file then takes damage before the stand-in
// for Litestream replicates it as the lineage's first file.
func lineageSetup(t *testing.T, txid, replicated uint64, damage string) (*runState, *objStore) {
	t.Helper()
	st, o := objSetup(t)
	miniDB(t, st.Dir)
	// The writer's file moves on after the copy that the restore makes, so their digests differ.
	copied := filepath.Join(st.Dir, "copied")
	_ = os.Mkdir(copied, 0o700)
	db, _ := openDB(filepath.Join(st.Dir, "q13.db"))
	db.SetMaxOpenConns(1)
	_, err := db.Exec("VACUUM INTO ?", st.sourcePath())
	_, err2 := db.Exec("PRAGMA foreign_keys = OFF;" + damage)
	_, err3 := db.Exec("VACUUM INTO ?", filepath.Join(copied, "q13.db"))
	_, err4 := db.Exec("PRAGMA user_version = 1")
	if err := errors.Join(err, err2, err3, err4, db.Close()); err != nil {
		t.Fatal(damage, err)
	}
	st.SourceSHA256, _ = fileSHA256(st.sourcePath())
	fakeRestore(t, st, copied)
	serveCopied(t, st, o)
	_, seq, _, _ := localState(filepath.Join(st.Dir, "q13.db"))
	st.Lineage, st.Factory, st.BucketRef, st.FixtureSeq, st.Generator = testLineage, "fac_"+strings.Repeat("1", 32), "bucket:example", seq, "g"
	_ = os.WriteFile(filepath.Join(st.Dir, "litestream.yml"), nil, 0o600)
	fakeLitestream(t, st.Dir, txid, replicated)
	return st, o
}

// serveCopied stores the lineage's first file, which holds every page of the database that the restore copies.
func serveCopied(t *testing.T, st *runState, o *objStore) {
	b, _ := os.ReadFile(filepath.Join(st.Dir, "copied", "q13.db"))
	o.objects["/b/p/"+level0Key(1)] = encode(t, 1, 1, nil, b)
}

func TestFixtureCoordinationRecordIsCreatedOnlyIfAbsent(t *testing.T) {
	st, o := lineageSetup(t, 1, 1, "")
	out, err := fixtureRemote(st, nil)
	if err != nil || out["lineage"] != testLineage || out["litestream"] != litestreamVersion || out["seed"] != int64(9216) || out["generator"] != "g" {
		t.Fatalf("fixture %v %v", out, err)
	}
	// The record carries the FULL receipt of the image, which is what the stock restore made.
	image, _ := fileSHA256(st.imagePath())
	stock, _ := fileSHA256(filepath.Join(st.Dir, "copied", "q13.db"))
	writer, _ := fileSHA256(filepath.Join(st.Dir, "q13.db"))
	want := coordinationAt(t, st, 0, "0000000000000001", func(r map[string]any) {
		r["receipt"], _ = receipt(st, &position{0, 1, stock}, nil)
	})
	if got := o.objects["/b/p/"+coordinationKey]; string(got) != string(want) || image != stock || image == writer || out["image"] != stock || out["verification"] != "FULL" || o.puts[0] != "/b/p/"+coordinationKey+" *" {
		t.Fatalf("coordination record %s, want %s; image %s, writer %s; puts %v", got, want, image, writer, o.puts)
	}
	if _, err := fixtureRemote(st, nil); err == nil {
		t.Fatal("a second fixture replaced an existing coordination record")
	}
	for name, c := range map[string]struct {
		txid, replicated uint64
		change           func(*runState)
		reason           string
	}{
		"a replica behind": {2, 1, func(*runState) {}, "replicated TXID 1 of 2"},
		"TXID 0":           {0, 0, func(*runState) {}, "replicated TXID 0 of 0"},
		"a record its schema refuses (no bucket reference)": {1, 1, func(st *runState) { st.BucketRef = "" }, "coordination record"},
		"a restore that fails":                              {1, 1, func(st *runState) { st.Litestream = "/bin/false" }, "litestream restore"},
		"a restore of another position": {1, 1, func(st *runState) {
			b, _ := os.ReadFile(st.Litestream)
			_ = os.WriteFile(st.Litestream, bytes.Replace(b, []byte(`"$t"`), []byte("0000000000000002"), 1), 0o700)
		}, "restored TXID"},
		"a restore of another sequence": {1, 1, func(st *runState) {
			other := *st
			other.Dir = filepath.Join(st.Dir, "copied")
			if _, err := commit(&other, []string{"1", "0"}); err != nil {
				t.Fatal(err)
			}
			serveCopied(t, st, o)
		}, "ends at sequence 1, not 0"},
		"a restore of another lineage": {1, 1, func(st *runState) { st.Lineage = strings.Repeat("f", 32) }, "replica lineage"},
	} {
		st, o = lineageSetup(t, c.txid, c.replicated, "")
		c.change(st)
		if _, err := fixtureRemote(st, nil); err == nil || !strings.Contains(err.Error(), c.reason) || len(o.puts) != 0 {
			t.Errorf("a fixture with %s: %v, %d PUTs", name, err, len(o.puts))
		}
	}
}

func TestFixtureRefusesABucketReferenceNotTheOperators(t *testing.T) {
	for _, c := range []struct{ env, arg string }{{"", ""}, {"bucket:a", "bucket:b"}, {"", "bucket:a"}} {
		t.Setenv("Q13_BUCKET_REF", c.env)
		if _, err := prepareFixture(1, []string{c.arg, "p/", "9216", filepath.Join(t.TempDir(), "run")}); err == nil || !strings.Contains(err.Error(), "Q13_BUCKET_REF") {
			t.Errorf("Q13_BUCKET_REF %q, fixture bucket %q: %v", c.env, c.arg, err)
		}
	}
}

func TestLitestreamConfig(t *testing.T) {
	c := litestreamConfig("/d", 4242, "bkt", "p/run1/")
	for _, want := range []string{"retention:\n  enabled: false", "endpoint: http://127.0.0.1:4242", "bucket: bkt", "path: p/run1\n",
		"part-size: 256MiB", "sign-payload: true", "concurrency: 2", "path: /d/q13.db", "path: /d/l.sock", "access-key-id: ${PROBE_STEP:-probe-gateway}"} {
		if !strings.Contains(c, want) {
			t.Errorf("config lacks %q:\n%s", want, c)
		}
	}
}

// The generator refuses any database that is not new, including one that already carries Item L's migration and
// nothing else: the applier would accept that one, so only the generator's own check keeps a fixture from being
// written over another migration ledger.
func TestGeneratorRefusesADatabaseThatIsNotNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q13.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	lin, err := store.Lineage()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyDisposable(context.Background(), db, lin, factoryVersion, time.Now); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, _, err := generate(path, 9216, testLineage, time.Now()); err == nil || !strings.Contains(err.Error(), "must be new") {
		t.Fatalf("generating over a migrated database: %v", err)
	}
}
