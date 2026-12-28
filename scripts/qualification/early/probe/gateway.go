package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The run daemon: one per fixture copy, started by the fixture step in its own session, so a step's bound
// does not end it. It runs the Litestream daemon and the only path to the object store, a gateway on
// 127.0.0.1 that every remote request of this run goes through (Litestream's replication and restores, and
// the probe's own artifact and CAS requests). Probe steps hold allowances open on the control socket: one lane
// step, one audit and any number of uploads at once. A request names its step in the access key ID of its
// Authorization header, the one field that a stock Litestream lets the probe set. The gateway forwards it only
// while that step is open, and only when it fits what is left of that step's allowance: it charges
// the whole body, one write and one request before it sends (P12b: the full body before send, including
// compaction, snapshots and retries). Litestream's replication always gives the name laneName, which means the lane
// step that is open when the request arrives. The gateway refuses, unsent and uncharged: any request outside this run's
// bucket and prefix (P12a's isolated named prefix), any DELETE or POST (retain-all, so no deletion; no
// multipart), any object over 128 MiB (P12b's single-object cap), any request with a query it does not
// name or a list query key given twice, and any request with an x-amz- header it does not name (a PUT with
// x-amz-copy-source is a copy, and a client's own x-amz-security-token is refused too). It holds no credential of
// its own that reaches Litestream: it signs each forwarded request with the operator's key, and with the key's
// session token when one is set (R2's temporary credentials, sent as x-amz-security-token), which only it reads.
// At most two PUTs are in flight (P12b's 2 forwarded writes): a PUT takes one of two write slots before its body
// is read and gives it back when its handling ends (its body was short, it did not fit the step, the upstream
// call failed, or the upstream's answer has been relayed), and a third PUT waits for a slot rather than being
// refused. Every step shares the two slots. GET, HEAD, and a PUT refused before its body is read (scope, size, step),
// take no slot. A PUT belongs to the step that it named when it arrived: if that step ends while the PUT waits, the
// PUT is refused, whatever step is open by then. A waiting PUT waits
// only while its client's connection is open both ways: the wait ends, with nothing read, forwarded or charged,
// when the request's context ends (net/http ends it for a request with no body, such as a PUT of length 0) or,
// checked every goneEvery, the TCP connection is no longer established (the client closed it, half-closed it
// or reset it), and the PUT is answered 503 SlowDown, which an S3 client retries. (net/http does not end the
// context of an HTTP/1.1 request whose body is unread when its client goes away, so the gateway reads the
// connection's TCP state.) A client that closes while part of its body is still unsent is not seen
// while it waits (its connection stays established); once it has a slot, its body is read, and it is charged
// and forwarded only if the whole body arrives.

const (
	maxObject = 128 << 20             // P12b control/recovery grant: single object ≤128 MiB
	maxWrites = 2                     // P12b: at most 2 forwarded writes in flight
	idleLimit = 10 * time.Minute      // no step for this long ends the daemon
	goneEvery = 50 * time.Millisecond // how often a PUT waiting for a write slot checks that its client is there
)

// The kinds of step. At most one lane step and one audit are open at a time.
const lane, upload, audit = "lane", "upload", "audit"

// laneName is the access key ID in Litestream's configuration, so the name its replication gives.
const laneName = "probe-gateway"

// allowance is one step's allowance and its use, under a name that no other step of the daemon has.
type allowance struct {
	kind, name             string
	allowB, allowW, allowR int64
	usedB, usedW, usedR    int64
}

// meter holds the open steps. A request of no open step is not admitted.
type meter struct {
	mu     sync.Mutex
	steps  []*allowance
	opened int
	last   time.Time // when a step last opened or ended
}

var errNoRoom = errors.New("its step is not open, or the request does not fit that step's remaining allowance")

// find returns the open step that a request names, or nil.
func (m *meter) find(name string) *allowance {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.steps {
		if s.name == name || s.kind == lane && name == laneName {
			return s
		}
	}
	return nil
}

// admit charges one request, and a write with its body bytes, to s before it is sent.
func (m *meter) admit(s *allowance, write bool, body int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := int64(0)
	if write {
		w = 1
	}
	if !slices.Contains(m.steps, s) || s.usedR+1 > s.allowR || s.usedW+w > s.allowW || s.usedB+body > s.allowB {
		return errNoRoom
	}
	s.usedR, s.usedW, s.usedB = s.usedR+1, s.usedW+w, s.usedB+body
	return nil
}

func (m *meter) begin(kind string, b, w, r int64) (*allowance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if kind != lane && kind != upload && kind != audit {
		return nil, fmt.Errorf("unknown kind of step %q", kind)
	}
	if kind != upload && slices.ContainsFunc(m.steps, func(s *allowance) bool { return s.kind == kind }) {
		return nil, fmt.Errorf("a step of kind %s is already open", kind)
	}
	m.opened++
	s := &allowance{kind: kind, name: fmt.Sprintf("%s-%d", kind, m.opened), allowB: b, allowW: w, allowR: r}
	m.steps, m.last = append(m.steps, s), time.Now()
	return s, nil
}

func (m *meter) end(s *allowance) (b, w, r int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.steps, m.last = slices.DeleteFunc(m.steps, func(o *allowance) bool { return o == s }), time.Now()
	return s.usedB, s.usedW, s.usedR
}

func (m *meter) idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.steps) == 0 && time.Since(m.last) > idleLimit
}

// upstream is the object store the gateway forwards to and the key it signs with.
type upstream struct {
	endpoint              *url.URL
	region, keyID, secret string
	token                 string // the key's session token, or empty
}

type gateway struct {
	meter          *meter
	up             upstream
	bucket, prefix string
	client         *http.Client
	logf           func(string, ...any)
	writes         chan struct{} // one entry per PUT in flight, capacity maxWrites
}

// newGateway sends through a copy of client that follows no redirect: a 3xx is the store's answer to one charged
// request, and following it would send another, uncharged, with the session token to whatever host it names.
func newGateway(m *meter, up upstream, bucket, prefix string, client *http.Client, logf func(string, ...any)) *gateway {
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &gateway{meter: m, up: up, bucket: bucket, prefix: prefix, client: &c, logf: logf, writes: make(chan struct{}, maxWrites)}
}

type connKey struct{}

// server serves the gateway with each request's connection in its context, for clientGone.
func (g *gateway) server() *http.Server {
	return &http.Server{Handler: g, ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, connKey{}, c)
	}}
}

// clientGone reports whether the request's TCP connection is known to be no longer established: its client
// closed it, half-closed it (CLOSE_WAIT) or reset it (CLOSE). A request with no connection in its context, or one that is not TCP, is not gone.
func clientGone(r *http.Request) bool {
	c, _ := r.Context().Value(connKey{}).(syscall.Conn)
	if c == nil {
		return false
	}
	rc, err := c.SyscallConn()
	if err != nil {
		return false
	}
	gone := false
	_ = rc.Control(func(fd uintptr) {
		if ti, err := unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO); err == nil {
			gone = ti.State != unix.BPF_TCP_ESTABLISHED
		}
	})
	return gone
}

// writeSlot waits for one of the maxWrites slots, and returns false, holding none, if the client goes first.
func (g *gateway) writeSlot(r *http.Request) bool {
	tick := time.NewTicker(goneEvery)
	defer tick.Stop()
	for {
		select {
		case g.writes <- struct{}{}:
			return true
		case <-r.Context().Done():
			return false
		case <-tick.C:
			if clientGone(r) {
				return false
			}
		}
	}
}

// listQuery and objectQuery are the query keys a forwarded request may carry; anything else is refused.
var listQuery = map[string]bool{"list-type": true, "prefix": true, "continuation-token": true, "delimiter": true,
	"max-keys": true, "start-after": true, "encoding-type": true, "fetch-owner": true, "x-id": true}

// scope returns the object key of a request inside this run's bucket and prefix, or why it is refused.
func (g *gateway) scope(r *http.Request) (key string, refusal string) {
	p := r.URL.Path
	q := r.URL.Query()
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPut {
		return "", "method " + r.Method
	}
	if p == "/"+g.bucket || p == "/"+g.bucket+"/" {
		if r.Method != http.MethodGet || q.Get("list-type") != "2" || !strings.HasPrefix(q.Get("prefix"), g.prefix) {
			return "", "bucket request other than a ListObjectsV2 under the run prefix"
		}
		for k, v := range q {
			if !listQuery[k] || len(v) != 1 {
				return "", "list query " + k
			}
		}
		return "", amzRefusal(r)
	}
	key, ok := strings.CutPrefix(p, "/"+g.bucket+"/")
	if !ok || !strings.HasPrefix(key, g.prefix) || strings.Contains("/"+key+"/", "/../") || strings.Contains("/"+key+"/", "/./") {
		return "", "object outside the run prefix"
	}
	for k, v := range q {
		if k != "x-id" || len(v) != 1 || (v[0] != "GetObject" && v[0] != "PutObject" && v[0] != "HeadObject") {
			return "", "object query " + k
		}
	}
	return key, amzRefusal(r)
}

// amzForwarded are the x-amz- headers the pinned Litestream sends besides the two the gateway signs itself
// (x-amz-date, x-amz-content-sha256); a request carrying any other, such as x-amz-copy-source, is refused.
var amzForwarded = map[string]bool{"X-Amz-Meta-Litestream-Timestamp": true}

func amzRefusal(r *http.Request) string {
	for h := range r.Header {
		if c := http.CanonicalHeaderKey(h); strings.HasPrefix(c, "X-Amz-") && c != "X-Amz-Date" && c != "X-Amz-Content-Sha256" && !amzForwarded[c] {
			return "header " + c
		}
	}
	return ""
}

// credential finds the access key ID in a SigV4 Authorization header.
var credential = regexp.MustCompile(`^AWS4-HMAC-SHA256 Credential=([^/, ]+)/`)

// stepName is the name of the step that a request says it belongs to, or empty.
func stepName(r *http.Request) string {
	if m := credential.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
		return m[1]
	}
	return ""
}

// forwarded are the request headers passed upstream and signed; everything else is dropped.
var forwarded = []string{"Content-Type", "Content-Md5", "If-Match", "If-None-Match", "Range", "Cache-Control", "Content-Encoding", "Content-Disposition"}

// recorded are the response headers a "forwarded" log line repeats, those the store sent: its own identifiers
// for the answer, never a request header, so no key, signature or session token.
var recorded = []string{"Etag", "Date", "Server", "X-Amz-Request-Id", "Cf-Ray"}

// errorCode finds an S3 error body's code. The rest of the body is not logged: a signature error's repeats the
// key ID and the string that was signed.
var errorCode = regexp.MustCompile(`<Code>([A-Za-z0-9]{1,64})</Code>`)

// record logs one answered request, on one line: what was asked and its body bytes, the status, the answer's body
// bytes passed on, the milliseconds from send to the end of that body, and the store's error code and recorded
// headers. A body that ended early (the store's connection or the client's) adds the error.
func (g *gateway) record(r *http.Request, sent int, resp *http.Response, received int64, took time.Duration, first []byte, err error) {
	var b strings.Builder
	fmt.Fprintf(&b, "forwarded %s %s sent=%d status=%d received=%d ms=%d proto=%s", r.Method, r.URL, sent, resp.StatusCode, received, took.Milliseconds(), resp.Proto)
	if m := errorCode.FindSubmatch(first); m != nil {
		fmt.Fprintf(&b, " code=%s", m[1])
	}
	for _, h := range recorded {
		if v := resp.Header.Get(h); v != "" {
			fmt.Fprintf(&b, " %s=%.200q", strings.ToLower(h), v)
		}
	}
	if err != nil {
		fmt.Fprintf(&b, " body-error=%q", err.Error())
	}
	g.logf("%s", b.String())
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key, refusal := g.scope(r)
	if refusal == "" && r.Method == http.MethodPut && (r.ContentLength < 0 || r.ContentLength > maxObject) {
		refusal = fmt.Sprintf("object body of %d bytes (unknown or over %d)", r.ContentLength, maxObject)
	}
	if refusal != "" {
		g.logf("refused %s %s: %s", r.Method, r.URL, refusal)
		s3Error(w, http.StatusForbidden, "AccessDenied", "probe gateway refused: "+refusal)
		return
	}
	step := g.meter.find(stepName(r))
	if step == nil {
		g.unadmitted(w, r, errNoRoom)
		return
	}
	if r.Method == http.MethodPut {
		if !g.writeSlot(r) {
			g.logf("abandoned %s %s: its connection closed while it waited for a write slot; nothing read, forwarded or charged", r.Method, r.URL)
			s3Error(w, http.StatusServiceUnavailable, "SlowDown", "probe gateway: the connection closed while the request waited for a write slot")
			return
		}
		defer func() { <-g.writes }() // on every way out: a short body, no room in the step, a failed upstream call, or an answer
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxObject+1))
	if err != nil || int64(len(body)) != max(r.ContentLength, 0) {
		s3Error(w, http.StatusBadRequest, "IncompleteBody", "body does not match its Content-Length")
		return
	}
	if err := g.meter.admit(step, r.Method == http.MethodPut, int64(len(body))); err != nil {
		g.unadmitted(w, r, err)
		return
	}
	u := *g.up.endpoint
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + g.bucket + "/" + key
	u.RawPath = uriEncode(u.Path, true)
	if key == "" {
		u.Path, u.RawPath = strings.TrimSuffix(u.Path, "/"), ""
	}
	u.RawQuery = canonicalQuery(r.URL.Query())
	out, _ := http.NewRequestWithContext(r.Context(), r.Method, u.String(), bytes.NewReader(body))
	out.URL = &u
	out.ContentLength = int64(len(body))
	if r.Method != http.MethodPut { // else net/http sends a read again by itself, uncharged, if a reused connection closes unanswered
		out.Body, out.GetBody = io.NopCloser(bytes.NewReader(body)), nil
	}
	for _, h := range forwarded {
		if v := r.Header.Values(h); len(v) > 0 {
			out.Header[h] = v
		}
	}
	for h, v := range r.Header {
		if amzForwarded[http.CanonicalHeaderKey(h)] {
			out.Header[h] = v
		}
	}
	if g.up.token != "" {
		out.Header.Set("X-Amz-Security-Token", g.up.token)
	}
	sum := sha256.Sum256(body)
	signV4(out, hex.EncodeToString(sum[:]), g.up.region, g.up.keyID, g.up.secret, time.Now())
	start := time.Now()
	resp, err := g.client.Do(out)
	if err != nil {
		g.logf("upstream %s %s sent=%d ms=%d: %v", r.Method, r.URL, len(body), time.Since(start).Milliseconds(), err)
		s3Error(w, http.StatusBadGateway, "InternalError", "probe gateway: upstream request failed")
		return
	}
	defer resp.Body.Close()
	for h, v := range resp.Header {
		if h != "Connection" && h != "Transfer-Encoding" && h != "Keep-Alive" {
			w.Header()[h] = v
		}
	}
	if resp.StatusCode/100 == 3 {
		w.Header().Del("Location") // a client that followed it would go past the gateway, unmetered
	}
	w.WriteHeader(resp.StatusCode)
	var first []byte // the start of an error's body, for its code
	if resp.StatusCode >= 300 {
		first, _ = io.ReadAll(io.LimitReader(resp.Body, 4096))
	}
	n, err := io.Copy(w, io.MultiReader(bytes.NewReader(first), resp.Body))
	g.record(r, len(body), resp, n, time.Since(start), first, err)
}

func (g *gateway) unadmitted(w http.ResponseWriter, r *http.Request, err error) {
	g.logf("unadmitted %s %s of step %q: %v", r.Method, r.URL, stepName(r), err)
	w.Header().Set(refusedHeader, "1")
	s3Error(w, http.StatusServiceUnavailable, "SlowDown", "probe gateway: "+err.Error())
}

// refusedHeader marks the gateway's own refusal, which it never sent on, so that the probe does not send it again.
const refusedHeader = "X-Probe-Refused"

func s3Error(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<?xml version=\"1.0\" encoding=\"UTF-8\"?><Error><Code>%s</Code><Message>%s</Message></Error>", code, msg)
}

// control serves the step protocol on a Unix socket: "open KIND B W R" → "ok NAME", "close" → "used B W R", "quit"
// → "bye". A connection that ends with its step open ends that step. Every step's end is logged with its use, so the
// use of a step whose probe was killed is not lost.
func control(ln net.Listener, m *meter, quit func(), logf func(string, ...any)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			r := bufio.NewScanner(c)
			var s *allowance
			end := func(how string) (b, w, rr int64) {
				b, w, rr = m.end(s)
				logf("step %s %s: used %d %d %d", s.name, how, b, w, rr)
				s = nil
				return b, w, rr
			}
			defer func() {
				if s != nil {
					end("ended with its connection")
				}
			}()
			for r.Scan() {
				f := strings.Fields(r.Text())
				switch {
				case len(f) == 5 && f[0] == "open" && s == nil:
					var v [3]int64
					var bad error
					for i := range v {
						if v[i], err = strconv.ParseInt(f[i+2], 10, 64); err != nil || v[i] < 0 {
							bad = fmt.Errorf("allowance %q is not a count", f[i+2])
						}
					}
					if bad == nil {
						s, bad = m.begin(f[1], v[0], v[1], v[2])
					}
					if bad != nil {
						fmt.Fprintf(c, "err %v\n", bad)
						continue
					}
					fmt.Fprintln(c, "ok", s.name)
				case len(f) == 1 && f[0] == "close" && s != nil:
					b, w, rr := end("closed")
					fmt.Fprintf(c, "used %d %d %d\n", b, w, rr)
				case len(f) == 1 && f[0] == "quit":
					fmt.Fprintln(c, "bye")
					quit()
					return
				default:
					fmt.Fprintln(c, "err protocol")
				}
			}
		}()
	}
}

// litestreamConfig replicates DIR/q13.db through the gateway: retention off (retain-all remote, P4), a part
// size above the 128 MiB cap so every object it may send is one PUT (C3), R2's concurrency, signed payloads,
// a placeholder secret. The access key ID is the step's name: PROBE_STEP for a restore (stockRestore), and laneName
// for the replication, which starts without that variable.
func litestreamConfig(dir string, port int, bucket, prefix string) string {
	return fmt.Sprintf(`socket:
  enabled: true
  path: %s
retention:
  enabled: false
logging:
  level: info
dbs:
  - path: %s
    replica:
      type: s3
      bucket: %s
      path: %s
      endpoint: http://127.0.0.1:%d
      region: auto
      force-path-style: true
      sign-payload: true
      access-key-id: ${PROBE_STEP:-%s}
      secret-access-key: probe-gateway
      part-size: 256MiB
      concurrency: 2
`, filepath.Join(dir, "l.sock"), filepath.Join(dir, "q13.db"), bucket, strings.TrimSuffix(prefix, "/"), port, laneName)
}

// serve logs the settings read back from the run's database, then one line per request (gateway.record), and
// runs the run daemon for DIR until "quit", SIGTERM, Litestream exiting, or idleLimit with no step.
func serve(dir string) error {
	st, err := loadState(dir)
	if err != nil {
		return err
	}
	up, err := upstreamFromEnv()
	if err != nil {
		return err
	}
	logger := log.New(os.Stderr, "", log.LstdFlags|log.Lmicroseconds)
	db, err := openDB(filepath.Join(dir, "q13.db"))
	if err != nil {
		return err
	}
	set, err := settings(db)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	logger.Printf("database %s", set)
	m := &meter{last: time.Now()}
	g := newGateway(m, up, st.Bucket, st.Prefix,
		&http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DisableCompression: true, MaxIdleConnsPerHost: 4}}, logger.Printf)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	ctl, err := net.Listen("unix", filepath.Join(dir, "m.sock"))
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := os.WriteFile(filepath.Join(dir, "litestream.yml"), []byte(litestreamConfig(dir, port, st.Bucket, st.Prefix)), 0o600); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	go func() { _ = g.server().Serve(ln) }()
	go control(ctl, m, stop, logger.Printf)
	ls := exec.Command(st.Litestream, "replicate", "-config", filepath.Join(dir, "litestream.yml"))
	ls.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir}
	ls.Dir = dir
	if ls.Stdout, err = os.Create(filepath.Join(dir, "litestream.log")); err != nil {
		return err
	}
	ls.Stderr = ls.Stdout
	if err := ls.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- ls.Wait() }()
	if err := os.WriteFile(filepath.Join(dir, "port"), []byte(strconv.Itoa(port)), 0o600); err != nil {
		return err
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case err := <-exited:
			logger.Printf("litestream exited: %v", err)
			return fmt.Errorf("litestream exited: %w", err)
		case <-tick.C:
			if !m.idle() {
				continue
			}
			logger.Printf("idle for %s; stopping", idleLimit)
		case <-ctx.Done():
		}
		_ = ls.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = ls.Process.Kill()
			<-exited
		}
		_ = os.Remove(filepath.Join(dir, "port"))
		return nil
	}
}
