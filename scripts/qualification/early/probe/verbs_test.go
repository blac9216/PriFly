package main

import (
	"context"
	"encoding/json"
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
)

func TestPlanBoundsAreWithinTheTicketAndUseNothing(t *testing.T) {
	for _, c := range []struct {
		what  string
		bytes int64
		ok    bool
	}{
		{"fixture", 0, true}, {"renewal", 0, true}, {"attempt-result", 1 << 20, true}, {"target-reconciliation", maxObject, true},
		{"fixture", 1, false}, {"renewal", 5, false}, {"attempt-result", 0, false}, {"attempt-result", maxObject + 1, false}, {"other", 5, false},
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
		if b != c.bytes+dbMaxBytes+1<<20 || b > 256<<20 || w < 1 || w > 1024 || r < 1 || r > 8192 {
			t.Errorf("plan %s: bound %d %d %d, want payload + 65 MiB within the 256 MiB/1,024/8,192 ticket", c.what, b, w, r)
		}
		if out["bytes"] != int64(0) || out["writes"] != int64(0) || out["requests"] != int64(0) {
			t.Errorf("plan %s reports remote use %v", c.what, out)
		}
	}
	if out, err := declare(nil); err != nil || out["bytes"] != int64(0) || out["writes"] != int64(0) || out["requests"] != int64(0) {
		t.Errorf("declare %v %v, want no use", out, err)
	}
}

func TestCommitAppliesOneSequenceAfterAnother(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := generate(filepath.Join(dir, "q13.db"), 9216, "L"); err != nil {
		t.Fatal(err)
	}
	st := &runState{Run: 1, Dir: dir, Lineage: "L", Seed: 9216}
	if _, err := commit(st, []string{"1", "1"}); err == nil {
		t.Fatal("a command committed with no uploaded artifact")
	}
	st.Pending = &pending{N: 1, Kind: "package-revision", PayloadSha256: strings.Repeat("a", 64), PayloadBytes: 262144}
	if _, err := commit(st, []string{"1", "2"}); err == nil {
		t.Fatal("command 2 committed with command 1's artifact")
	}
	if _, err := commit(st, []string{"2", "1"}); err == nil {
		t.Fatal("sequence 2 committed onto sequence 0")
	}
	one, err := commit(st, []string{"1", "1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commit(st, []string{"1", "1"}); err == nil {
		t.Fatal("sequence 1 committed twice")
	}
	two, err := commit(st, []string{"2", "0"})
	if err != nil {
		t.Fatal(err)
	}
	st.Pending = &pending{N: 2, Kind: "attempt-result", PayloadSha256: strings.Repeat("c", 64), PayloadBytes: 1}
	three, err := commit(st, []string{"3", "2"})
	if err != nil {
		t.Fatal(err)
	}
	// Commands chain through a renewal: the renewal keeps the token, the next command moves it.
	if one["after"] == one["before"] || two["before"] != one["after"] || two["after"] != two["before"] ||
		three["before"] != one["after"] || three["after"] == three["before"] {
		t.Fatalf("state chain %v -> %v -> %v", one, two, three)
	}
	seq, lineage, err := localSeq(filepath.Join(dir, "q13.db"))
	if err != nil || seq != 3 || lineage != "L" {
		t.Fatalf("database at %d %q %v", seq, lineage, err)
	}
	db, _ := openDB(filepath.Join(dir, "q13.db"))
	defer db.Close()
	var rev int64
	var kinds string
	_ = db.QueryRow("SELECT revision FROM work_items WHERE id = 1").Scan(&rev)
	_ = db.QueryRow("SELECT group_concat(kind || ':' || payload_sha256, ',') FROM commands ORDER BY seq").Scan(&kinds)
	if rev != 1 || kinds != "package-revision:"+strings.Repeat("a", 64)+",renewal:none,attempt-result:"+strings.Repeat("c", 64) {
		t.Fatalf("revision %d commands %q", rev, kinds)
	}
	// A command that would leave the database over the in-run ceiling is refused and rolled back.
	defer func(c int64) { dbCeilingBytes = c }(dbCeilingBytes)
	dbCeilingBytes = dbMinBytes
	if _, err := commit(st, []string{"4", "0"}); err == nil {
		t.Fatal("a command over the database ceiling committed")
	}
	if seq, _, err := localSeq(filepath.Join(dir, "q13.db")); err != nil || seq != 3 {
		t.Fatalf("after the refused command the database is at %d %v, want 3", seq, err)
	}
}

// Litestream writes to the database too (its _litestream_seq table), so a commit can meet another
// connection's write transaction. A commit takes the write lock before it reads the sequence, and waits for
// it within the busy timeout: a transaction that read first and then wrote could not wait, and failed at
// once with SQLITE_BUSY.
func TestCommitWaitsForAnotherWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "q13.db")
	if _, _, err := generate(path, 9216, "L"); err != nil {
		t.Fatal(err)
	}
	other, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Exec("CREATE TABLE writer (x)"); err != nil {
		t.Fatal(err)
	}
	conn, err := other.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "INSERT INTO writer VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := commit(&runState{Run: 1, Dir: dir, Lineage: "L", Seed: 9216}, []string{"1", "0"})
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if _, err := conn.ExecContext(context.Background(), "COMMIT"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("a commit beside another writer failed: %v", err)
	}
	if seq, _, err := localSeq(path); err != nil || seq != 1 {
		t.Fatalf("database at %d %v, want 1", seq, err)
	}
}

// fakeStore is the gateway as cas sees it: one frontier object with an ETag, and a hook between a GET and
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

func casSetup(t *testing.T, seq int64) (*runState, *fakeStore) {
	f := &fakeStore{}
	f.body, _ = json.Marshal(frontier{Seq: seq, Txid: "0000000000000001", Lineage: "L"})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "port"), []byte(u.Port()), 0o600); err != nil {
		t.Fatal(err)
	}
	return &runState{Dir: dir, Bucket: "b", Prefix: "p/", Lineage: "L"}, f
}

func TestCASMovesTheFrontierOnlyFromItsPredecessor(t *testing.T) {
	st, f := casSetup(t, 4)
	out, err := cas(st, []string{"5", "00000000000000aa"})
	if err != nil || out["casSeq"] != int64(5) || out["casTxid"] != "00000000000000aa" {
		t.Fatalf("cas: %v %v", out, err)
	}
	if len(f.ifMatch) != 1 || f.ifMatch[0] != `"v0"` {
		t.Fatalf("PUT carried If-Match %q, want the ETag it read", f.ifMatch)
	}
	for _, c := range [][]string{{"5", "00000000000000ab"}, {"7", "00000000000000ab"}, {"6", "AB"}, {"6", "00000000000000a"}} {
		if _, err := cas(st, c); err == nil {
			t.Errorf("cas %v succeeded", c)
		}
	}
	st, f = casSetup(t, 4)
	st.Lineage = "M"
	if _, err := cas(st, []string{"5", "00000000000000aa"}); err == nil || len(f.ifMatch) != 0 {
		t.Errorf("cas onto another lineage's frontier: %v, %d PUTs", err, len(f.ifMatch))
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
	f.afterPut = func(f *fakeStore) { f.body, _ = json.Marshal(frontier{Seq: 9, Txid: "0000000000000009", Lineage: "L"}) }
	if out, err := cas(st, []string{"5", "00000000000000aa"}); err != nil || out["casSeq"] != int64(9) || out["casTxid"] != "0000000000000009" {
		t.Errorf("cas reports %v (%v), not what it read back", out, err)
	}
	st, f = casSetup(t, 4)
	f.afterPut = func(f *fakeStore) { f.body, _ = json.Marshal(frontier{Seq: 5, Txid: "00000000000000aa", Lineage: "M"}) }
	if _, err := cas(st, []string{"5", "00000000000000aa"}); err == nil {
		t.Error("cas accepted a read-back of another lineage")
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
	if st.Pending == nil || st.Pending.N != 3 || st.Pending.PayloadSha256 != out["payloadSha256"] {
		t.Fatalf("pending %+v", st.Pending)
	}
	if _, err := artifact(st, []string{"3", "finding-review", "65536"}); err == nil {
		t.Fatal("an existing artifact was uploaded over")
	}
	st, o = objSetup(t)
	o.corrupt = true
	if _, err := artifact(st, []string{"3", "finding-review", "65536"}); err == nil || st.Pending != nil {
		t.Fatalf("a read-back that differs was accepted: %v", err)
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

func TestSyncWaitsForTheRemoteAtTheCommittedSequence(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := generate(filepath.Join(dir, "q13.db"), 9216, "L"); err != nil {
		t.Fatal(err)
	}
	st := &runState{Dir: dir, Lineage: "L"}
	fakeLitestream(t, dir, 0x2a, 0x2a)
	out, err := syncStep(st, []string{"0"})
	if err != nil || out["txid"] != "000000000000002a" || out["lineage"] != "L" {
		t.Fatalf("sync %v %v", out, err)
	}
	if _, err := syncStep(st, []string{"1"}); err == nil {
		t.Fatal("sync at a sequence the database is not at")
	}
	dir2 := t.TempDir()
	if _, _, err := generate(filepath.Join(dir2, "q13.db"), 9216, "L"); err != nil {
		t.Fatal(err)
	}
	fakeLitestream(t, dir2, 0x2a, 0x29)
	if _, err := syncStep(&runState{Dir: dir2, Lineage: "L"}, []string{"0"}); err == nil {
		t.Fatal("a sync whose replica is behind was accepted")
	}
	dir3 := t.TempDir()
	if _, _, err := generate(filepath.Join(dir3, "q13.db"), 9216, "L"); err != nil {
		t.Fatal(err)
	}
	// Litestream's own transaction can reach the replica before the sync answers: the replica is ahead, and
	// the step reports the local TXID.
	fakeLitestream(t, dir3, 0x2a, 0x2b)
	if out, err := syncStep(&runState{Dir: dir3, Lineage: "L"}, []string{"0"}); err != nil || out["txid"] != "000000000000002a" {
		t.Fatalf("a sync whose replica is ahead of the database: %v %v, want the local TXID", out, err)
	}
	// The database ahead of SEQ, with a replica that agrees with it: only the sequence check refuses.
	st.Pending = &pending{N: 1, Kind: "attempt-result", PayloadSha256: strings.Repeat("b", 64), PayloadBytes: 1}
	if _, err := commit(st, []string{"1", "1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := syncStep(st, []string{"1"}); err != nil {
		t.Fatalf("sync at the committed sequence: %v", err)
	}
	if _, err := syncStep(st, []string{"0"}); err == nil {
		t.Fatal("a sync at sequence 0 of a database at sequence 1 was accepted")
	}
}

func TestRestoreReadsTheRestoredDatabase(t *testing.T) {
	src := t.TempDir()
	if _, _, err := generate(filepath.Join(src, "q13.db"), 9216, "L"); err != nil {
		t.Fatal(err)
	}
	st := &runState{Dir: src, Lineage: "L", Pending: &pending{N: 1, Kind: "attempt-result", PayloadSha256: strings.Repeat("b", 64), PayloadBytes: 1}}
	if _, err := commit(st, []string{"1", "1"}); err != nil {
		t.Fatal(err)
	}
	db, _ := openDB(filepath.Join(src, "q13.db"))
	_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	db.Close()
	// A stand-in for "litestream restore": copies the database to -o and prints the TXID it was asked for.
	fake := filepath.Join(src, "litestream")
	script := "#!/bin/sh\nwhile [ $# -gt 1 ]; do case $1 in -txid) t=$2;; -o) o=$2;; esac; shift; done\ncp " + filepath.Join(src, "q13.db") + " \"$o\" && printf '{\"txid\":\"%s\"}' \"$t\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	st.Litestream = fake
	out, err := restore(st, []string{"1", "000000000000000b"})
	if err != nil || out["restoreTxid"] != "000000000000000b" || out["restoredSeq"] != int64(1) || out["integrity"] != "ok" || out["restoredPayloadSha256"] != strings.Repeat("b", 64) {
		t.Fatalf("restore %v %v", out, err)
	}
	st.Lineage = "M"
	if out, err := restore(st, []string{"1", "000000000000000b"}); err != nil || out["integrity"] == "ok" {
		t.Fatalf("a restore of another lineage reads integrity %v (%v)", out["integrity"], err)
	}
	if _, err := restore(st, []string{"1", "B"}); err == nil {
		t.Fatal("a malformed TXID was restored")
	}
	if left, _ := filepath.Glob(filepath.Join(src, "restore-*")); len(left) != 0 {
		t.Fatalf("restored files left behind: %v", left)
	}
}

func TestFixtureFrontierIsCreatedOnlyIfAbsent(t *testing.T) {
	st, o := objSetup(t)
	if _, _, err := generate(filepath.Join(st.Dir, "q13.db"), 9216, "L"); err != nil {
		t.Fatal(err)
	}
	fakeLitestream(t, st.Dir, 1, 1)
	out, err := fixtureRemote(st, nil)
	if err != nil || out["lineage"] != "L" || out["litestream"] != litestreamVersion || out["seed"] != int64(9216) {
		t.Fatalf("fixture %v %v", out, err)
	}
	var f frontier
	if err := json.Unmarshal(o.objects["/b/p/"+frontierKey], &f); err != nil || f != (frontier{Seq: 0, Txid: "0000000000000001", Lineage: "L"}) {
		t.Fatalf("frontier %+v %v", f, err)
	}
	if _, err := fixtureRemote(st, nil); err == nil {
		t.Fatal("a second fixture replaced an existing frontier")
	}
	st, o = objSetup(t)
	if _, _, err := generate(filepath.Join(st.Dir, "q13.db"), 9216, "L"); err != nil {
		t.Fatal(err)
	}
	fakeLitestream(t, st.Dir, 2, 1)
	if _, err := fixtureRemote(st, nil); err == nil || len(o.puts) != 0 {
		t.Fatalf("a fixture whose first sync stopped short of the local TXID: %v, %d PUTs", err, len(o.puts))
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
		"part-size: 256MiB", "sign-payload: true", "concurrency: 2", "path: /d/q13.db", "path: /d/l.sock", "access-key-id: probe-gateway"} {
		if !strings.Contains(c, want) {
			t.Errorf("config lacks %q:\n%s", want, c)
		}
	}
}
