// Command probe is the Q13 probe that scripts/qualification/early/publication.sh drives, through the
// contract in that script's header: argv, then (except declare) the remaining reservation BYTES WRITES
// REQUESTS, and a last stdout line that is one JSON object with the step's results and the bytes, writes and
// requests it used. probe.sh beside this directory builds and runs it.
//
// A run against anything but the operator's R2 bucket, the local S3 stand-in included, is never a Q13 PASS.
//
// Operator environment (the bucket and key are never on argv):
//
//	Q13_BUCKET_REF      must equal the manifest's r2.bucket_ref the runner passes to fixture
//	Q13_S3_ENDPOINT     the S3 endpoint URL, for R2 https://<account>.r2.cloudflarestorage.com
//	Q13_S3_BUCKET       the bucket that reference names
//	Q13_S3_REGION       the signing region; "auto" if unset (R2)
//	Q13_S3_KEY_ID, Q13_S3_SECRET  the key the gateway signs with; of the processes the probe starts, its run
//	                    daemon (serve) and the "litestream version" check inherit it, while Litestream's
//	                    replicate and restore run with PATH and HOME alone; the probe's callers
//	                    (publication.sh, and on the host q13-probe-env.sh) hold it in their environment too
//	Q13_S3_SESSION_TOKEN  that key's session token, if it has one (R2 temporary credentials); the gateway
//	                    sends it as x-amz-security-token and signs it; it reaches the same processes as the key
//	Q13_LITESTREAM      the Litestream 0.5.20 executable, checked against litestreamSHA256
//	Q13_PROBE_STATE     a directory where fixture records each run's directory for the later verbs
//
// Verbs other than declare and plan account their use at the run daemon's gateway: the step opens its
// allowance there, and every remote request of the run, Litestream's included, is charged against it before
// it is sent, or refused. So a step never exceeds its argv allowance, and the use it reports is what the
// gateway forwarded during it, whichever process sent it. The extra verbs "build" (probe.sh), "serve DIR"
// (the run daemon) and "stop" (end every run daemon under Q13_PROBE_STATE) are outside the runner contract.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	litestreamVersion = "0.5.20"
	// SHA-256 of the litestream executable in the official v0.5.20 linux-x86_64 release archive (built from
	// f0d0c5de5cb274932a64e719302478e2710988ba with CGO_ENABLED=0, per its embedded build information).
	litestreamSHA256 = "0ca229bea9eded73f715375a2785041e4a5d588860a12c44dd5a0901bcfe5e8c"
	// Plan bounds. Bytes: the payload, plus a whole-database LTX file (a snapshot or compaction Litestream may
	// write inside any entry) at the 64 MiB database ceiling, plus 1 MiB for LTX framing and the frontier
	// object. Writes and requests are caps, not measurements: the gateway enforces them, and an entry that
	// needs more fails at the gateway rather than exceeding them. All are within the P12b ticket maxima.
	planSlackBytes = dbMaxBytes + 1<<20
	planWrites     = 64
	planRequests   = 2048
	frontierKey    = "frontier.json"
)

func main() {
	if len(os.Args) < 2 {
		fail(errors.New("usage: probe declare|plan|fixture|artifact|commit|sync|restore|cas ARGS... BYTES WRITES REQUESTS"))
	}
	verb, args := os.Args[1], os.Args[2:]
	var out map[string]any
	var err error
	switch verb {
	case "declare":
		out, err = declare(args)
	case "plan":
		out, err = plan(args)
	case "fixture", "artifact", "commit", "sync", "restore", "cas":
		out, err = metered(verb, args)
	case "build":
		return
	case "serve":
		if len(args) != 1 {
			err = errors.New("usage: probe serve DIR")
		} else {
			err = serve(args[0])
		}
	case "stop":
		err = stopAll()
	default:
		err = fmt.Errorf("unknown verb %q", verb)
	}
	if err != nil {
		fail(fmt.Errorf("%s: %w", verb, err))
	}
	if out != nil {
		b, _ := json.Marshal(out)
		os.Stdout.Write(append(b, '\n'))
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "probe:", err)
	os.Exit(1)
}

func use(out map[string]any, b, w, r int64) map[string]any {
	out["bytes"], out["writes"], out["requests"] = b, w, r
	return out
}

func counts(s []string) ([]int64, error) {
	v := make([]int64, len(s))
	for i, x := range s {
		n, err := strconv.ParseInt(x, 10, 64)
		if err != nil || n < 0 || strconv.FormatInt(n, 10) != x {
			return nil, fmt.Errorf("%q is not a count", x)
		}
		v[i] = n
	}
	return v, nil
}

// declare makes no remote request: plan is computed from argv alone, so one plan call uses nothing.
func declare(args []string) (map[string]any, error) {
	if len(args) != 0 {
		return nil, errors.New("usage: declare")
	}
	return use(map[string]any{}, 0, 0, 0), nil
}

// plan RUN fixture|renewal|KIND PAYLOAD_BYTES B W R: the entry's finite bound, with no remote request.
func plan(args []string) (map[string]any, error) {
	if len(args) != 6 {
		return nil, errors.New("usage: plan RUN fixture|renewal|KIND PAYLOAD_BYTES BYTES WRITES REQUESTS")
	}
	v, err := counts([]string{args[0], args[2], args[3], args[4], args[5]})
	if err != nil {
		return nil, err
	}
	what, size := args[1], v[1]
	switch {
	case what == "fixture" || what == "renewal":
		if size != 0 {
			return nil, fmt.Errorf("%s carries no payload", what)
		}
	case !contains(validKinds, what):
		return nil, fmt.Errorf("unknown entry %q", what)
	case size < 1 || size > maxObject:
		return nil, fmt.Errorf("payload of %d bytes is outside 1..%d", size, maxObject)
	}
	return use(map[string]any{"planBytes": size + planSlackBytes, "planWrites": planWrites, "planRequests": planRequests}, 0, 0, 0), nil
}

func contains(s []string, x string) bool {
	for _, y := range s {
		if x == y {
			return true
		}
	}
	return false
}

// runState is what fixture records in DIR/state.json for the run's later verbs and its daemon.
type runState struct {
	Run                                                 int64
	Dir, Bucket, Prefix, Lineage, Generator, Litestream string
	Seed                                                int64
	Pending                                             *pending `json:",omitempty"`
}

// pending is the artifact a command's commit records.
type pending struct {
	N                   int64
	Kind, PayloadSha256 string
	PayloadBytes        int64
}

func loadState(dir string) (*runState, error) {
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return nil, err
	}
	var st runState
	return &st, json.Unmarshal(b, &st)
}

func (st *runState) save() error {
	b, _ := json.Marshal(st)
	tmp := filepath.Join(st.Dir, "state.json.new")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(st.Dir, "state.json"))
}

func stateRoot() (string, error) {
	root := os.Getenv("Q13_PROBE_STATE")
	if root == "" || !filepath.IsAbs(root) {
		return "", errors.New("Q13_PROBE_STATE must name an absolute directory")
	}
	return root, os.MkdirAll(root, 0o700)
}

func runDir(run int64) (string, error) {
	root, err := stateRoot()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(root, fmt.Sprintf("run%d", run)))
	if err != nil {
		return "", fmt.Errorf("run %d has no fixture: %w", run, err)
	}
	return string(b), nil
}

func upstreamFromEnv() (upstream, error) {
	u, err := url.Parse(os.Getenv("Q13_S3_ENDPOINT"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.User != nil {
		return upstream{}, errors.New("Q13_S3_ENDPOINT must be an http(s) URL with no query or user")
	}
	region := os.Getenv("Q13_S3_REGION")
	if region == "" {
		region = "auto"
	}
	up := upstream{endpoint: u, region: region, keyID: os.Getenv("Q13_S3_KEY_ID"), secret: os.Getenv("Q13_S3_SECRET"),
		token: os.Getenv("Q13_S3_SESSION_TOKEN")}
	if up.keyID == "" || up.secret == "" {
		return upstream{}, errors.New("Q13_S3_KEY_ID and Q13_S3_SECRET are required")
	}
	return up, nil
}

// stepConn is a step's open allowance on the run daemon's control socket.
type stepConn struct {
	c net.Conn
	r *bufio.Reader
}

func openStep(dir string, a []int64) (*stepConn, error) {
	c, err := net.Dial("unix", filepath.Join(dir, "m.sock"))
	if err != nil {
		return nil, fmt.Errorf("run daemon: %w", err)
	}
	s := &stepConn{c: c, r: bufio.NewReader(c)}
	if line, err := s.say(fmt.Sprintf("open %d %d %d", a[0], a[1], a[2])); err != nil || line != "ok" {
		c.Close()
		return nil, fmt.Errorf("run daemon refused the step: %q %v", line, err)
	}
	return s, nil
}

func (s *stepConn) say(msg string) (string, error) {
	if _, err := fmt.Fprintln(s.c, msg); err != nil {
		return "", err
	}
	line, err := s.r.ReadString('\n')
	return strings.TrimSpace(line), err
}

func (s *stepConn) close() (b, w, r int64, err error) {
	defer s.c.Close()
	line, err := s.say("close")
	if err == nil {
		_, err = fmt.Sscanf(line, "used %d %d %d", &b, &w, &r)
	}
	return b, w, r, err
}

// metered runs one remote step within the allowance on its last three arguments.
func metered(verb string, args []string) (map[string]any, error) {
	want := map[string]int{"fixture": 5, "artifact": 4, "commit": 3, "sync": 2, "restore": 3, "cas": 3}[verb]
	if len(args) != want+3 {
		return nil, fmt.Errorf("want %d arguments and the allowance BYTES WRITES REQUESTS", want)
	}
	allow, err := counts(args[want:])
	if err != nil {
		return nil, err
	}
	args = args[:want]
	run, err := counts(args[:1])
	if err != nil {
		return nil, err
	}
	var st *runState
	if verb == "fixture" {
		if st, err = prepareFixture(run[0], args[1:]); err != nil {
			return nil, err
		}
	} else {
		dir, err := runDir(run[0])
		if err != nil {
			return nil, err
		}
		if st, err = loadState(dir); err != nil {
			return nil, err
		}
	}
	step, err := openStep(st.Dir, allow)
	if err != nil {
		return nil, err
	}
	out, err := map[string]func(*runState, []string) (map[string]any, error){
		"fixture": fixtureRemote, "artifact": artifact, "commit": commit, "sync": syncStep, "restore": restore, "cas": cas,
	}[verb](st, args[1:])
	b, w, r, cerr := step.close()
	if err == nil {
		err = cerr
	}
	if err == nil && (b > allow[0] || w > allow[1] || r > allow[2]) {
		err = fmt.Errorf("gateway reports %d bytes %d writes %d requests past the allowance", b, w, r)
	}
	if err != nil {
		return nil, fmt.Errorf("%w (used %d bytes %d writes %d requests)", err, b, w, r)
	}
	return use(out, b, w, r), nil
}

var prefixShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*/$`)

// prepareFixture is the fixture step's local half, before any remote use: refuse what cannot be this run,
// generate the database, record the run and start its daemon.
func prepareFixture(run int64, a []string) (*runState, error) {
	bucketRef, prefix, dir := a[0], a[1], a[3]
	seed, err := counts(a[2:3])
	if err != nil {
		return nil, err
	}
	if os.Getenv("Q13_BUCKET_REF") == "" || os.Getenv("Q13_BUCKET_REF") != bucketRef {
		return nil, fmt.Errorf("bucket reference %q is not Q13_BUCKET_REF", bucketRef)
	}
	bucket := os.Getenv("Q13_S3_BUCKET")
	if bucket == "" || strings.ContainsAny(bucket, "/?#") || !prefixShape.MatchString(prefix) {
		return nil, fmt.Errorf("bucket %q or prefix %q is not a plain name", bucket, prefix)
	}
	if _, err := upstreamFromEnv(); err != nil {
		return nil, err
	}
	ls, err := checkLitestream(os.Getenv("Q13_LITESTREAM"))
	if err != nil {
		return nil, err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return nil, err
	}
	if len(filepath.Join(dir, "m.sock")) > 100 {
		return nil, fmt.Errorf("directory %q is too long for a Unix socket path", dir)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, fmt.Errorf("fixture directory must be new: %w", err)
	}
	root, err := stateRoot()
	if err != nil {
		return nil, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	st := &runState{Run: run, Dir: dir, Bucket: bucket, Prefix: prefix, Lineage: hex.EncodeToString(id[:]), Litestream: ls, Seed: seed[0]}
	if st.Generator, _, err = generate(filepath.Join(dir, "q13.db"), st.Seed, st.Lineage); err != nil {
		return nil, err
	}
	if err := st.save(); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("run%d", run)), []byte(dir), 0o600); err != nil {
		return nil, err
	}
	return st, startDaemon(dir)
}

func checkLitestream(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("Q13_LITESTREAM must be an absolute path")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != litestreamSHA256 {
		return "", fmt.Errorf("Litestream executable SHA-256 %s is not the pinned %s release", got, litestreamVersion)
	}
	v, err := exec.Command(path, "version").Output()
	if err != nil || strings.TrimSpace(string(v)) != litestreamVersion {
		return "", fmt.Errorf("Litestream reports version %q, want %s", strings.TrimSpace(string(v)), litestreamVersion)
	}
	return path, nil
}

// startDaemon starts "probe serve DIR" in its own session and waits for its port file.
func startDaemon(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	logf, err := os.Create(filepath.Join(dir, "serve.log"))
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(self, "serve", dir)
	cmd.Stdout, cmd.Stderr, cmd.Dir = logf, logf, dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "port")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "l.sock")); err == nil {
				return nil
			}
		}
	}
	return errors.New("run daemon did not start within 30 s; see serve.log")
}

func stopAll() error {
	root, err := stateRoot()
	if err != nil {
		return err
	}
	runs, _ := filepath.Glob(filepath.Join(root, "run*"))
	for _, p := range runs {
		dir, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if c, err := net.Dial("unix", filepath.Join(string(dir), "m.sock")); err == nil {
			fmt.Fprintln(c, "quit")
			_, _ = bufio.NewReader(c).ReadString('\n')
			c.Close()
			for i := 0; i < 200; i++ {
				if _, err := os.Stat(filepath.Join(string(dir), "port")); err != nil {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	}
	return nil
}

// objects is the probe's own client for the run's objects, through the gateway (which signs).
type objects struct{ base string }

func (st *runState) objects() (objects, error) {
	p, err := os.ReadFile(filepath.Join(st.Dir, "port"))
	if err != nil {
		return objects{}, errors.New("run daemon is not running")
	}
	return objects{base: "http://127.0.0.1:" + string(p) + "/" + st.Bucket + "/" + st.Prefix}, nil
}

var gatewayClient = &http.Client{Transport: &http.Transport{Proxy: nil, DisableCompression: true}, Timeout: 60 * time.Second}

func (o objects) put(key string, body []byte, hdr map[string]string) (int, error) {
	req, _ := http.NewRequest(http.MethodPut, o.base+key, bytes.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := gatewayClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

func (o objects) get(key string) (body []byte, etag string, err error) {
	resp, err := gatewayClient.Get(o.base + key)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxObject+1))
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("GET %s: status %d", key, resp.StatusCode)
	}
	return body, resp.Header.Get("ETag"), err
}

// litestreamSync asks the daemon to sync the database and wait for the remote: (local TXID, replicated TXID).
func litestreamSync(st *runState) (uint64, uint64, error) {
	c := &http.Client{Timeout: 110 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(st.Dir, "l.sock"))
		}}}
	body, _ := json.Marshal(map[string]any{"path": filepath.Join(st.Dir, "q13.db"), "wait": true, "timeout": 100})
	resp, err := c.Post("http://localhost/sync", "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	var r struct {
		TXID           uint64 `json:"txid"`
		ReplicatedTXID uint64 `json:"replicated_txid"`
		Error          string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil || resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("litestream sync: status %d %s %v", resp.StatusCode, r.Error, err)
	}
	return r.TXID, r.ReplicatedTXID, nil
}

type frontier struct {
	Seq     int64  `json:"seq"`
	Txid    string `json:"txid"`
	Lineage string `json:"lineage"`
}

// fixtureRemote replicates the new database (Litestream's first sync) and creates the frontier object at
// sequence 0, only if none exists.
func fixtureRemote(st *runState, _ []string) (map[string]any, error) {
	txid, replicated, err := litestreamSync(st)
	if err != nil {
		return nil, err
	}
	if txid == 0 || replicated < txid {
		return nil, fmt.Errorf("initial sync replicated TXID %d of %d", replicated, txid)
	}
	o, err := st.objects()
	if err != nil {
		return nil, err
	}
	f, _ := json.Marshal(frontier{Seq: 0, Txid: fmt.Sprintf("%016x", txid), Lineage: st.Lineage})
	if code, err := o.put(frontierKey, f, map[string]string{"If-None-Match": "*", "Content-Type": "application/json"}); err != nil || code != http.StatusOK {
		return nil, fmt.Errorf("frontier create: status %d %v", code, err)
	}
	size, err := fileSize(st)
	if err != nil {
		return nil, err
	}
	return map[string]any{"generator": st.Generator, "seed": st.Seed, "litestream": litestreamVersion, "dbBytes": size, "lineage": st.Lineage}, nil
}

func fileSize(st *runState) (int64, error) {
	db, err := openDB(filepath.Join(st.Dir, "q13.db"))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return dbSize(db)
}

// artifact RUN N KIND PAYLOAD_BYTES: upload command n's content-addressed payload, never over an existing
// object, and read it back.
func artifact(st *runState, a []string) (map[string]any, error) {
	v, err := counts([]string{a[0], a[2]})
	if err != nil {
		return nil, err
	}
	n, kind, size := v[0], a[1], v[1]
	if n < 1 || !contains(validKinds, kind) || size < 1 || size > maxObject {
		return nil, fmt.Errorf("artifact n %d kind %q of %d bytes is outside the contract", n, kind, size)
	}
	body := payload(st.Seed, int(n), kind, int(size))
	s := sha256.Sum256(body)
	sum := hex.EncodeToString(s[:])
	o, err := st.objects()
	if err != nil {
		return nil, err
	}
	if code, err := o.put("artifacts/"+sum, body, map[string]string{"If-None-Match": "*"}); err != nil || code != http.StatusOK {
		return nil, fmt.Errorf("artifact upload: status %d %v", code, err)
	}
	back, _, err := o.get("artifacts/" + sum)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(back, body) {
		return nil, errors.New("artifact read-back differs from the upload")
	}
	st.Pending = &pending{N: n, Kind: kind, PayloadSha256: sum, PayloadBytes: size}
	if err := st.save(); err != nil {
		return nil, err
	}
	return map[string]any{"payloadSha256": sum, "payloadBytes": size}, nil
}

// commit RUN SEQ N: apply command n (0: a renewal) as sequence SEQ, one transaction after SEQ-1: its domain
// change, its commands row, a Ledger event and the application sequence together.
func commit(st *runState, a []string) (map[string]any, error) {
	v, err := counts(a)
	if err != nil {
		return nil, err
	}
	seq, n := v[0], v[1]
	kind, sum, size := "renewal", "none", int64(0)
	if n > 0 {
		if st.Pending == nil || st.Pending.N != n {
			return nil, fmt.Errorf("command %d has no uploaded artifact", n)
		}
		kind, sum, size = st.Pending.Kind, st.Pending.PayloadSha256, st.Pending.PayloadBytes
	}
	db, err := openDB(filepath.Join(st.Dir, "q13.db"))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var cur int64
	var before string
	if err := tx.QueryRow("SELECT seq, state FROM application_sequence WHERE id = 1").Scan(&cur, &before); err != nil {
		return nil, err
	}
	if cur != seq-1 {
		return nil, fmt.Errorf("database is at sequence %d, not %d", cur, seq-1)
	}
	// The state token chains commands: each command's before is the previous command's after, which is
	// the chain the evaluator reads. A renewal advances the sequence and commits its own row, and leaves
	// the token where the last command left it.
	after := before
	if n > 0 {
		h := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%s|%s", before, seq, n, kind, sum)))
		after = hex.EncodeToString(h[:])
	}
	q, qa := kindChange(kind, int(n))
	stmts := [][]any{{q}, {"INSERT INTO commands VALUES (?, ?, ?, ?, ?, ?, ?)", seq, n, kind, sum, size, before, after},
		{"INSERT INTO ledger(item, kind, body) VALUES (?, ?, ?)", (max(n, 1)-1)%500 + 1, "command-" + kind, after},
		{"UPDATE application_sequence SET seq = ?, state = ? WHERE id = 1", seq, after}}
	stmts[0] = append(stmts[0], qa...)
	for _, s := range stmts {
		if _, err := tx.Exec(s[0].(string), s[1:]...); err != nil {
			return nil, err
		}
	}
	size, err = dbSize(tx)
	if err != nil {
		return nil, err
	}
	if size > dbCeilingBytes {
		return nil, fmt.Errorf("database would grow to %d bytes, over %d", size, dbCeilingBytes)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{"before": before, "after": after, "dbBytes": size}, nil
}

// syncStep RUN SEQ: sync and wait for the remote, after checking the database is at SEQ. The replica may be
// ahead of the local TXID the sync reports, because Litestream writes to the database too (_litestream_seq) and
// can replicate its own transaction before the sync answers; it may not be behind. The TXID reported is the
// local one, which holds SEQ, and the restore step reads it back.
func syncStep(st *runState, a []string) (map[string]any, error) {
	v, err := counts(a)
	if err != nil {
		return nil, err
	}
	seq, _, err := localSeq(filepath.Join(st.Dir, "q13.db"))
	if err != nil {
		return nil, err
	}
	if seq != v[0] {
		return nil, fmt.Errorf("database is at sequence %d, not %d", seq, v[0])
	}
	txid, replicated, err := litestreamSync(st)
	if err != nil {
		return nil, err
	}
	if txid == 0 || replicated < txid {
		return nil, fmt.Errorf("replicated TXID %d is behind the local TXID %d", replicated, txid)
	}
	return map[string]any{"txid": fmt.Sprintf("%016x", txid), "lineage": st.Lineage}, nil
}

func localSeq(path string) (seq int64, lineage string, err error) {
	db, err := openDB(path)
	if err != nil {
		return 0, "", err
	}
	defer db.Close()
	if err := db.QueryRow("SELECT seq FROM application_sequence WHERE id = 1").Scan(&seq); err != nil {
		return 0, "", err
	}
	err = db.QueryRow("SELECT value FROM meta WHERE key = 'lineage'").Scan(&lineage)
	return seq, lineage, err
}

var txidShape = regexp.MustCompile(`^[0-9a-f]{16}$`)

// restore RUN SEQ TXID: restore exactly TXID from the remote into a new file and read it: integrity, the
// application sequence, and the payload hash the command at that sequence recorded.
func restore(st *runState, a []string) (map[string]any, error) {
	v, err := counts(a[:1])
	if err != nil {
		return nil, err
	}
	if !txidShape.MatchString(a[1]) {
		return nil, fmt.Errorf("TXID %q is not 16 lowercase hex digits", a[1])
	}
	out := filepath.Join(st.Dir, fmt.Sprintf("restore-%d.db", v[0]))
	defer func() {
		for _, s := range []string{"", "-wal", "-shm"} {
			_ = os.Remove(out + s)
		}
	}()
	cmd := exec.Command(st.Litestream, "restore", "-config", filepath.Join(st.Dir, "litestream.yml"), "-txid", a[1], "-o", out, "-json", filepath.Join(st.Dir, "q13.db"))
	cmd.Env, cmd.Dir = []string{"PATH=/usr/bin:/bin", "HOME=" + st.Dir}, st.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("litestream restore: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var res struct {
		TXID string `json:"txid"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return nil, fmt.Errorf("litestream restore output: %v", err)
	}
	db, err := openDB(out)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	integrity := ""
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		return nil, err
	}
	var seq int64
	var lineage, sum string
	if err := db.QueryRow("SELECT seq FROM application_sequence WHERE id = 1").Scan(&seq); err != nil {
		return nil, err
	}
	if err := db.QueryRow("SELECT value FROM meta WHERE key = 'lineage'").Scan(&lineage); err != nil {
		return nil, err
	}
	if integrity == "ok" && lineage != st.Lineage {
		integrity = "lineage " + lineage
	}
	if err := db.QueryRow("SELECT payload_sha256 FROM commands WHERE seq = ?", seq).Scan(&sum); err != nil {
		return nil, fmt.Errorf("restored database has no command at sequence %d: %w", seq, err)
	}
	return map[string]any{"restoreTxid": res.TXID, "restoredSeq": seq, "restoredPayloadSha256": sum, "integrity": integrity}, nil
}

// cas RUN SEQ TXID: move the frontier object from SEQ-1 to (SEQ, TXID) with If-Match on the ETag it read,
// then read it back. A lost race or any other answer fails the step; nothing retries.
func cas(st *runState, a []string) (map[string]any, error) {
	v, err := counts(a[:1])
	if err != nil {
		return nil, err
	}
	if !txidShape.MatchString(a[1]) {
		return nil, fmt.Errorf("TXID %q is not 16 lowercase hex digits", a[1])
	}
	o, err := st.objects()
	if err != nil {
		return nil, err
	}
	body, etag, err := o.get(frontierKey)
	if err != nil {
		return nil, err
	}
	var cur frontier
	if err := json.Unmarshal(body, &cur); err != nil || cur.Seq != v[0]-1 || cur.Lineage != st.Lineage || etag == "" {
		return nil, fmt.Errorf("frontier is %s (ETag %q), not sequence %d of this lineage", body, etag, v[0]-1)
	}
	next, _ := json.Marshal(frontier{Seq: v[0], Txid: a[1], Lineage: st.Lineage})
	if code, err := o.put(frontierKey, next, map[string]string{"If-Match": etag, "Content-Type": "application/json"}); err != nil || code != http.StatusOK {
		return nil, fmt.Errorf("frontier CAS: status %d %v", code, err)
	}
	body, _, err = o.get(frontierKey)
	if err != nil {
		return nil, err
	}
	var got frontier
	if err := json.Unmarshal(body, &got); err != nil || got.Lineage != st.Lineage {
		return nil, fmt.Errorf("frontier read-back %s", body)
	}
	return map[string]any{"casSeq": got.Seq, "casTxid": got.Txid}, nil
}
