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
// allowance there, and every remote request of the run, Litestream's included, is charged against the step it
// names before it is sent, or refused. So a step never exceeds its argv allowance, and the use it reports is what the
// gateway forwarded in its name, whichever process sent it. An artifact is an upload, which may overlap other uploads,
// one audit and one step of any other verb, the lane; Litestream's replication is charged to the lane alone. The
// daemon's log, DIR/serve.log, holds the database settings read back, one line for each of those requests with the
// store's answer (gateway.record), and each step's use when it ended. The
// extra verbs "build" (probe.sh), "serve DIR" (the run daemon) and "stop" (end every run daemon under
// Q13_PROBE_STATE) are outside the runner contract. So are the group path's verbs (group.go), which save 1 to 16
// commands together, until the runner calls them: after each command's artifact, "group RUN FIRST N[,N...]", "sync
// RUN SEQ", "verify RUN SEQ TXID" and "publish RUN SEQ TXID", where SEQ is the group's last sequence, and
// "audit RUN SEQ TXID SHA256", which restores a published position beside them.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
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
	// Plan bounds. Bytes: the payload, plus a whole-database LTX file (a snapshot or compaction Litestream may write
	// inside any entry) at the 64 MiB database ceiling, plus 1 MiB for LTX framing and the frontier coordination
	// record. The fixture's bound has a second such file. It holds the record and up to four files of this fixture's
	// measured size, about 33 MB compressed: its first upload, usually a compaction and a snapshot of it, and one
	// more compaction. At the ceiling it holds only two. A file that does not fit is refused unsent, and Litestream
	// sends it in a later lane step. A group or a renewal may meet both a snapshot and a compaction, and a full
	// group's own changes are about 2 MiB, so its bound is two such files and 4 MiB. Writes and requests are caps,
	// not measurements: the gateway enforces them, and an entry that needs more fails at the gateway rather than
	// exceeding them. All are within the P12b ticket maxima.
	planSlackBytes = dbMaxBytes + 1<<20
	planGroupBytes = 2*dbMaxBytes + 4<<20
	planWrites     = 64
	planRequests   = 2048
)

func main() {
	if len(os.Args) < 2 {
		fail(errors.New("usage: probe declare|plan|fixture|artifact|commit|sync|restore|cas|group|verify|publish|audit ARGS... BYTES WRITES REQUESTS"))
	}
	verb, args := os.Args[1], os.Args[2:]
	var out map[string]any
	var err error
	switch verb {
	case "declare":
		out, err = declare(args)
	case "plan":
		out, err = plan(args)
	case "fixture", "artifact", "commit", "sync", "restore", "cas", "group", "verify", "publish", "audit":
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

// plan RUN fixture|renewal|group|audit|KIND PAYLOAD_BYTES B W R: the entry's finite bound, with no remote request.
func plan(args []string) (map[string]any, error) {
	if len(args) != 6 {
		return nil, errors.New("usage: plan RUN fixture|renewal|group|audit|KIND PAYLOAD_BYTES BYTES WRITES REQUESTS")
	}
	v, err := counts([]string{args[0], args[2], args[3], args[4], args[5]})
	if err != nil {
		return nil, err
	}
	what, size, slack := args[1], v[1], int64(planSlackBytes)
	switch {
	case what == "fixture" || what == "renewal" || what == "group" || what == "audit": // a group's artifacts are uploaded before its ticket
		if size != 0 {
			return nil, fmt.Errorf("%s carries no payload", what)
		}
		if what == "audit" { // it only reads
			return use(map[string]any{"planBytes": int64(0), "planWrites": 0, "planRequests": planRequests}, 0, 0, 0), nil
		}
		if slack = planGroupBytes; what == "fixture" {
			slack = planSlackBytes + dbMaxBytes
		}
	case !contains(validKinds, what):
		return nil, fmt.Errorf("unknown entry %q", what)
	case size < 1 || size > maxObject:
		return nil, fmt.Errorf("payload of %d bytes is outside 1..%d", size, maxObject)
	}
	return use(map[string]any{"planBytes": size + slack, "planWrites": planWrites, "planRequests": planRequests}, 0, 0, 0), nil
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
	Run                                                                     int64
	Dir, Bucket, BucketRef, Prefix, Lineage, Generator, Litestream, Factory string
	Seed                                                                    int64
	SourceSHA256                                                            string // the source copy, as built
	// FixtureSeq is the application sequence the fixture ends at; the runner's SEQ n is FixtureSeq + n.
	FixtureSeq int64
	// The group path's state: the published frontier with the image's digest there, the committed members that wait
	// to be published, and the frontier verify has proved for them.
	Published, Proven *position `json:",omitempty"`
	Members           []member  `json:",omitempty"`
	Stopped           string    `json:",omitempty"` // why no later step of the run may start
	step              string    // the name of this process's open step, never saved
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
	if err := json.Unmarshal(b, &st); err != nil || st.Stopped != "" {
		return nil, fmt.Errorf("run state (%v) %s", err, st.Stopped)
	}
	return &st, nil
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
	c    net.Conn
	r    *bufio.Reader
	name string
}

func openStep(dir, kind string, a []int64) (*stepConn, error) {
	c, err := net.Dial("unix", filepath.Join(dir, "m.sock"))
	if err != nil {
		return nil, fmt.Errorf("run daemon: %w", err)
	}
	s := &stepConn{c: c, r: bufio.NewReader(c)}
	line, err := s.say(fmt.Sprintf("open %s %d %d %d", kind, a[0], a[1], a[2]))
	var ok bool
	if s.name, ok = strings.CutPrefix(line, "ok "); err != nil || !ok {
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
	want := map[string]int{"fixture": 5, "artifact": 4, "commit": 3, "sync": 2, "restore": 3, "cas": 3, "group": 3, "verify": 3, "publish": 3, "audit": 4}[verb]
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
	kind := cmp.Or(map[string]string{"artifact": upload, "audit": audit}[verb], lane)
	step, err := openStep(st.Dir, kind, allow)
	if err != nil {
		return nil, err
	}
	st.step = step.name
	out, err := map[string]func(*runState, []string) (map[string]any, error){
		"fixture": fixtureRemote, "artifact": artifact, "commit": commit, "sync": syncStep, "restore": restore, "cas": cas,
		"group": group, "verify": verify, "publish": publish, "audit": auditStep,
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
	st := &runState{Run: run, Dir: dir, Bucket: bucket, BucketRef: bucketRef, Prefix: prefix, Lineage: hex.EncodeToString(id[:]), Litestream: ls,
		Seed: seed[0], Factory: randomID("fac")}
	// The source copy is a build of its own, never a copy of the writer's file, and is finished before Litestream starts.
	at, built := time.Now(), make(chan error)
	go func() {
		_, _, err := generate(st.sourcePath(), st.Seed, st.Lineage, at)
		built <- err
	}()
	st.Generator, _, err = generate(filepath.Join(dir, "q13.db"), st.Seed, st.Lineage, at)
	if err = errors.Join(err, <-built); err != nil {
		return nil, err
	}
	if st.SourceSHA256, err = fileSHA256(st.sourcePath()); err != nil {
		return nil, err
	}
	if _, st.FixtureSeq, _, err = localState(filepath.Join(dir, "q13.db")); err != nil {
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
	got, err := fileSHA256(path)
	if err != nil {
		return "", err
	}
	if got != litestreamSHA256 {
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

// objects is the probe's own client for the run's objects, through the gateway (which signs), in the name of step.
type objects struct{ base, step string }

func (st *runState) objects() (objects, error) {
	p, err := os.ReadFile(filepath.Join(st.Dir, "port"))
	if err != nil {
		return objects{}, errors.New("run daemon is not running")
	}
	return objects{base: "http://127.0.0.1:" + string(p) + "/" + st.Bucket + "/" + st.Prefix, step: st.step}, nil
}

var gatewayClient = &http.Client{Transport: &http.Transport{Proxy: nil, DisableCompression: true}, Timeout: 60 * time.Second}

func (o objects) request(method, key string, body []byte) *http.Request {
	req, _ := http.NewRequest(method, o.base+key, bytes.NewReader(body))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+o.step+"/")
	return req
}

func (o objects) put(key string, body []byte, hdr map[string]string) (int, error) {
	req := o.request(http.MethodPut, key, body)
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
	resp, err := gatewayClient.Do(o.request(http.MethodGet, key, nil))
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
