//go:build !race

// The reader against files that the pinned Litestream wrote. tests/qualification/early_publication/test-probe.sh
// runs these, and names the Litestream executable and its local S3 stand-in in the environment.

package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// replica is a small database on the real layout that Litestream replicates through the gateway to the stand-in,
// with compactions and snapshots every few seconds.
type replica struct {
	t   *testing.T
	st  *runState
	o   objects
	db  *sql.DB // the writer's
	cmd *exec.Cmd
	seq int64
}

func newReplica(t *testing.T, before ...func(*replica)) *replica {
	t.Helper()
	ls := os.Getenv("Q13_LITESTREAM")
	if ls == "" {
		t.Skip("needs the Litestream executable and the stand-in that test-probe.sh provides")
	}
	up, err := upstreamFromEnv()
	if err != nil || up.endpoint.Hostname() != "127.0.0.1" {
		t.Fatalf("the store must be the local stand-in: %v", err)
	}
	if _, err := checkLitestream(ls); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "img") // short, because l.sock must fit a Unix socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	miniDB(t, dir)
	r := &replica{t: t, st: &runState{Run: 1, Dir: dir, Bucket: os.Getenv("Q13_S3_BUCKET"), Prefix: "image-" + randomID("t") + "/",
		Lineage: testLineage, Seed: 9216, Litestream: ls}}
	if r.db, err = openDB(filepath.Join(dir, "q13.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.db.Close() })
	_, r.st.FixtureSeq, _, err = readState(r.db)
	if _, cerr := r.db.Exec("PRAGMA auto_vacuum = INCREMENTAL; VACUUM; CREATE TABLE churn (b)"); err != nil || cerr != nil {
		t.Fatal(err, cerr)
	}
	for _, f := range before { // on the writer's file, before Litestream first reads it
		f(r)
	}
	m := &meter{}
	s, _ := m.begin(lane, math.MaxInt64, math.MaxInt64, math.MaxInt64)
	r.st.step = s.name
	srv := serveGateway(newGateway(m, up, r.st.Bucket, r.st.Prefix, http.DefaultClient, func(string, ...any) {}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	config := litestreamConfig(dir, port, r.st.Bucket, r.st.Prefix) + "snapshot:\n  interval: 9s\nlevels:\n  - interval: 1s\n  - interval: 3s\n  - interval: 7s\n"
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "port"), []byte(u.Port()), 0o600),
		os.WriteFile(filepath.Join(dir, "litestream.yml"), []byte(config), 0o600)); err != nil {
		t.Fatal(err)
	}
	if r.o, err = r.st.objects(); err != nil {
		t.Fatal(err)
	}
	r.cmd = r.litestream("replicate")
	if err := r.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.cmd.Process.Kill(); _ = r.cmd.Wait() })
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(filepath.Join(dir, "l.sock")); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return r
}

func (r *replica) litestream(verb string, args ...string) *exec.Cmd {
	cmd := exec.Command(r.st.Litestream, append([]string{verb, "-config", filepath.Join(r.st.Dir, "litestream.yml")}, args...)...)
	cmd.Env, cmd.Dir = []string{"PATH=/usr/bin:/bin", "HOME=" + r.st.Dir}, r.st.Dir
	return cmd
}

// write commits a command or, in turn, a change that grows the database, frees pages inside it or shrinks it, and
// returns the position that Litestream has then replicated.
func (r *replica) write(i int) uint64 {
	r.t.Helper()
	q := map[int]string{1: "INSERT INTO churn SELECT randomblob(3000) FROM sqlite_schema LIMIT 30", 3: "DELETE FROM churn WHERE rowid % 3 = 1"}[i%5]
	if i%50 == 49 {
		q = "PRAGMA incremental_vacuum"
	}
	var err error
	if q == "" {
		r.seq++
		_, err = commit(r.st, []string{fmt.Sprint(r.seq), "0"})
	} else {
		_, err = r.db.Exec(q)
	}
	if err != nil {
		r.t.Fatalf("write %d: %v", i, err)
	}
	txid, replicated, err := litestreamSync(r.st)
	if err != nil || txid == 0 || replicated < txid {
		r.t.Fatalf("sync %d of %d: %v", replicated, txid, err)
	}
	return txid
}

// stock is Litestream's own restore of one position, and the results of its commands after a sequence.
func (r *replica) stock(txid uint64, after int64) (body []byte, results []string) {
	r.t.Helper()
	path := filepath.Join(r.st.Dir, "stock.db")
	defer os.Remove(path)
	if out, err := r.litestream("restore", "-txid", fmt.Sprintf("%016x", txid), "-o", path, filepath.Join(r.st.Dir, "q13.db")).CombinedOutput(); err != nil {
		r.t.Fatalf("stock restore of %d: %v %s", txid, err, out)
	}
	body, err := os.ReadFile(path)
	db := openImmutable(r.t, path)
	seq, fixtureSeq, _, serr := readState(db)
	err = errors.Join(err, serr)
	for s := after + 1; err == nil && s <= seq; s++ {
		var d string
		d, err = resultAt(db, fixtureSeq+s)
		results = append(results, d)
	}
	if err := errors.Join(err, db.Close()); err != nil {
		r.t.Fatal(err)
	}
	return body, results
}

func openImmutable(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// ends is the last position of every file that Litestream wrote at a level, by the file's key.
func (r *replica) ends(level string) map[string]uint64 {
	r.t.Helper()
	port, _ := os.ReadFile(filepath.Join(r.st.Dir, "port"))
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%s/%s?list-type=2&prefix=%s", port, r.st.Bucket, url.QueryEscape(r.st.Prefix+level+"/")), nil)
	resp, err := http.DefaultClient.Do(inLane(req))
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || bytes.Contains(body, []byte("<IsTruncated>true")) {
		r.t.Fatalf("level %s listing: %v %.200s", level, err, body)
	}
	txids := map[string]uint64{}
	for _, m := range regexp.MustCompile(level+`/[0-9a-f]{16}-([0-9a-f]{16})\.ltx`).FindAllSubmatch(body, -1) {
		txids[string(m[0])], _ = strconv.ParseUint(string(m[1]), 16, 64)
	}
	return txids
}

// V03d: the image equals a stock restore at every one of at least 500 positions, across compactions at each level
// and snapshots. At the last one its rows equal the writer's, a comparison that does not pass through the ltx library.
func TestImageEqualsAStockRestoreAtEachLitestreamPosition(t *testing.T) {
	r := newReplica(t)
	start := r.write(0)
	size, shrank, seq := 0, 0, int64(0)
	body, results := r.stock(start, 0)
	im := &image{path: filepath.Join(t.TempDir(), "image.db"), at: start, sha256: fmt.Sprintf("%x", sha256.Sum256(body))}
	if err := os.WriteFile(im.path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	advance := func(to uint64) {
		for seq += int64(len(results)); im.at < to; seq += int64(len(results)) {
			at := im.at + 1
			body, results = r.stock(at, seq)
			if err := im.verify(r.o, r.st, at, seq+1, results); err != nil {
				t.Fatalf("position %d: %v", at, err)
			}
			if want := fmt.Sprintf("%x", sha256.Sum256(body)); im.sha256 != want || im.at != at {
				t.Fatalf("position %d: the image is %s at %d, the stock restore %s", at, im.sha256, im.at, want)
			}
			if len(body) < size {
				shrank++
			}
			size = len(body)
		}
		results = nil
	}
	for i := 1; im.at < start+500; i++ {
		advance(r.write(i))
	}
	// Litestream replicates what is left as it stops, so its last level-0 file holds the writer's last state.
	_ = r.cmd.Process.Signal(syscall.SIGTERM)
	if err := r.cmd.Wait(); err != nil {
		t.Fatalf("Litestream stopped with %v", err)
	}
	for _, txid := range r.ends("0000") {
		advance(max(txid, im.at))
	}
	for _, level := range []string{"0001", "0002", "0003", "0009"} {
		inside := 0
		for _, txid := range r.ends(level) {
			if txid > start && txid < im.at {
				inside++
			}
		}
		if t.Logf("level %s: %d files end inside the run", level, inside); inside == 0 {
			t.Errorf("Litestream wrote no level %s file during the run", level)
		}
	}
	if shrank == 0 || seq != r.seq {
		t.Errorf("the database shrank %d times, and the image is at command %d of %d", shrank, seq, r.seq)
	}
	db := openImmutable(t, im.path)
	defer db.Close()
	got, err := content(db, "")
	want, werr := content(r.db, "")
	if err != nil || werr != nil || !maps.Equal(got, want) {
		t.Errorf("the image's rows differ from the writer's (%v, %v):\n%v\n%v", err, werr, got, want)
	}
	_, err = r.db.Exec("UPDATE churn SET b = 'x' WHERE rowid = (SELECT max(rowid) FROM churn)")
	if want, werr = content(r.db, ""); err != nil || werr != nil || maps.Equal(got, want) {
		t.Errorf("a changed row goes unseen: %v %v", err, werr)
	}
	t.Logf("%d positions equal, %d to %d; %d commands; shrank %d times; %d objects equal the writer's", im.at-start, start+1, im.at, seq, shrank, len(got))
}

// V03c, V03e and V03g on files that Litestream wrote: every case of refusesDamage and of reseeds, with Litestream's own local copy of
// each file intact.
func TestImageRefusesDamageToLitestreamFiles(t *testing.T) {
	r := newReplica(t)
	c := &chain{dir: r.st.Dir, files: map[string][]byte{}}
	for i := 0; len(c.db) < 8; i++ {
		for to := r.write(i); uint64(len(c.db)) < to; {
			at := uint64(len(c.db) + 1)
			body, results := r.stock(at, int64(len(c.results)))
			file, _, err := r.o.get(level0Key(at))
			local, lerr := os.ReadFile(filepath.Join(c.dir, ".q13.db-litestream", "ltx", "0", filepath.Base(level0Key(at))))
			if err := errors.Join(err, lerr); err != nil || !bytes.Equal(local, file) {
				t.Fatalf("Litestream's local copy of position %d: %v", at, err)
			}
			c.results = append(c.results, results...)
			c.db, c.seq, c.files[level0Key(at)] = append(c.db, body), append(c.seq, int64(len(c.results))), file
		}
	}
	refusesDamage(t, c)
	reseeds(t, c)
}

// The reseed and the audit with the pinned Litestream. The audit passes at a position that is no longer the last, and
// fails once each compacted file is damaged, which is what a stock restore of that position reads.
func TestImageReseedAndAuditWithLitestream(t *testing.T) {
	r := newReplica(t)
	st := r.st
	st.Factory, st.BucketRef = "fac_"+randomID("x")[2:], "bucket:example"
	for i := 0; len(r.ends("0002")) == 0; i += 5 {
		r.write(i % 45)
	}
	at := r.write(0)
	body, _ := r.stock(at, 0)
	chosen := &position{r.seq, at, fmt.Sprintf("%x", sha256.Sum256(body))}
	st.Published = chosen
	r.o.do(http.MethodPut, coordinationKey, recordOf(t, st, *chosen), nil)
	audit := func(p *position, sum, reason string) {
		t.Helper()
		out, err := auditStep(st, []string{fmt.Sprint(p.Seq), fmt.Sprintf("%016x", p.TXID), sum})
		if (err == nil) != (reason == "") || err != nil && !strings.Contains(err.Error(), reason) || err == nil && out["restoredImage"] != p.SHA256 {
			t.Errorf("audit of %+v: %v %v, want a failure naming %q", p, out, err, reason)
		}
	}
	audit(chosen, chosen.SHA256, "")
	if _, err := group(st, []string{fmt.Sprint(r.seq + 1), "0"}); err != nil { // and no image: verify must reseed
		t.Fatal(err)
	}
	to, _, err := litestreamSync(st)
	args := []string{fmt.Sprint(r.seq + 1), fmt.Sprintf("%016x", to)}
	out, verr := verify(st, args)
	_, perr := publish(st, args)
	body, _ = r.stock(to, 0)
	if want := fmt.Sprintf("%x", sha256.Sum256(body)); errors.Join(err, verr, perr) != nil || out["image"] != want || out["reseeded"] == "" {
		t.Fatalf("a save without an image: %v %v, want %s", out, errors.Join(err, verr, perr), want)
	}
	audit(chosen, chosen.SHA256, "")
	sound := map[string][]byte{}
	for _, level := range []string{"0001", "0002", "0003", "0009"} {
		for key := range r.ends(level) {
			sound[key], _, _ = r.o.get(key)
			r.o.do(http.MethodPut, key, sound[key][:len(sound[key])/2], nil)
		}
	}
	audit(chosen, chosen.SHA256, "failed: litestream restore: exit status 1")
	for key, b := range sound {
		r.o.do(http.MethodPut, key, b, nil)
	}
	audit(chosen, strings.Repeat("0", 64), "restores as "+chosen.SHA256)
	r.o.do(http.MethodPut, coordinationKey, recordOf(t, st, position{st.Published.Seq, st.Published.TXID, chosen.SHA256}), nil)
	audit(st.Published, st.Published.SHA256, "digest of sequence")
}

// A VACUUM makes Litestream write every page into one level-0 file, and the image refuses it.
func TestImageRefusesLitestreamsWholeDatabaseFile(t *testing.T) {
	r := newReplica(t)
	start := r.write(0)
	body, _ := r.stock(start, 0)
	im := &image{path: filepath.Join(t.TempDir(), "image.db"), at: start, sha256: fmt.Sprintf("%x", sha256.Sum256(body))}
	if err := os.WriteFile(im.path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec("VACUUM"); err != nil {
		t.Fatal(err)
	}
	to, _, err := litestreamSync(r.st)
	if err != nil {
		t.Fatal(err)
	}
	if err := im.verify(r.o, r.st, to, r.seq+1, nil); !errors.Is(err, errWholeDatabase) {
		t.Fatalf("a VACUUM's file at position %d: %v", to, err)
	}
}

// V10e on files that Litestream wrote: a sound writer's file opens with a FULL receipt, and one that rotted before
// Litestream first read it is refused with no record.
func TestImageOpensALitestreamLineageOnlyOnTheSourceCopysRows(t *testing.T) {
	for _, rot := range []string{"", "UPDATE record_content SET bytes = CAST(bytes || ' ' AS BLOB) WHERE rowid = 1"} {
		r := newReplica(t, func(r *replica) {
			r.st.Factory, r.st.BucketRef = "fac_"+testLineage, "bucket:example"
			_, err := r.db.Exec("VACUUM INTO ?", r.st.sourcePath())
			_, rerr := r.db.Exec(rot)
			var serr error
			if r.st.SourceSHA256, serr = fileSHA256(r.st.sourcePath()); err != nil || rerr != nil || serr != nil {
				t.Fatal(err, rerr, serr)
			}
		})
		out, err := fixtureRemote(r.st, nil)
		body, _, gerr := r.o.get(coordinationKey)
		if rot == "" && (err != nil || gerr != nil || out["verification"] != "FULL" || !bytes.Contains(body, []byte(`"kind":"FULL"`))) {
			t.Errorf("a sound file: %v %v, record %s %v", out, err, body, gerr)
		}
		if rot != "" && (err == nil || !strings.Contains(err.Error(), `["table record_content"]`) || gerr == nil) {
			t.Errorf("a rotted file: %v %v, record %s", out, err, body)
		}
	}
}
