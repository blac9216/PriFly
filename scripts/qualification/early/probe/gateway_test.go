package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMeterAdmitsOnlyWhatFitsAnOpenStep(t *testing.T) {
	m := &meter{}
	s, err := m.begin(lane, 10, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		write bool
		body  int64
		ok    bool
	}{
		{true, 11, false}, // bytes past the allowance
		{true, 10, true},  // bytes exactly at it
		{true, 0, false},  // a second write past one
		{false, 1, false}, // any byte past the allowance, write or not
		{false, 0, true},  // the second request, exactly at the allowance
		{false, 0, false}, // a third
	} {
		if err := m.admit(s, c.write, c.body); (err == nil) != c.ok {
			t.Fatalf("case %d: admit(%v, %d) = %v, want admitted %v", i, c.write, c.body, err, c.ok)
		}
	}
	if b, w, r := m.end(s); b != 10 || w != 1 || r != 2 {
		t.Fatalf("use %d %d %d, want 10 1 2: a refused request is charged nothing", b, w, r)
	}
	if m.admit(s, false, 0) == nil {
		t.Fatal("a request after the step closed was admitted")
	}
}

func TestMeterIdle(t *testing.T) {
	m := &meter{last: time.Now().Add(-idleLimit - time.Second)}
	if !m.idle() {
		t.Fatal("no step for longer than the limit is not idle")
	}
	s, _ := m.begin(upload, 1, 1, 1)
	m.last = time.Now().Add(-idleLimit - time.Second)
	if m.idle() {
		t.Fatal("an open step is idle")
	}
	m.end(s)
	if m.idle() {
		t.Fatal("a step that just closed is idle")
	}
}

func TestGatewayScope(t *testing.T) {
	g := &gateway{bucket: "b", prefix: "p/run1-x/"}
	for _, c := range []struct {
		method, target, key string
		ok                  bool
	}{
		{"GET", "/b/p/run1-x/0000/a.ltx", "p/run1-x/0000/a.ltx", true},
		{"PUT", "/b/p/run1-x/coordination.json?x-id=PutObject", "p/run1-x/coordination.json", true},
		{"HEAD", "/b/p/run1-x/a?x-id=HeadObject", "p/run1-x/a", true},
		{"GET", "/b?list-type=2&prefix=p/run1-x/0000/&start-after=p/run1-x/0000/1", "", true},
		{"GET", "/b/?list-type=2&prefix=p/run1-x/&continuation-token=t&max-keys=5", "", true},
		{"GET", "/b/p/run2-x/a", "", false},           // another run's prefix
		{"GET", "/b/p/run1-xy/a", "", false},          // a prefix that only starts like it
		{"GET", "/b/p/run1-x/../run2-x/a", "", false}, // dot segments
		{"GET", "/b/p/run1-x/./a", "", false},         // dot segments
		{"GET", "/c/p/run1-x/a", "", false},           // another bucket
		{"GET", "/bb/p/run1-x/a", "", false},          // a bucket that only starts like it
		{"DELETE", "/b/p/run1-x/a", "", false},        // retain-all
		{"POST", "/b/p/run1-x/a?uploads", "", false},  // multipart
		{"POST", "/b?delete", "", false},              // batch delete
		{"PATCH", "/b/p/run1-x/a", "", false},         // any other method
		{"PUT", "/b/p/run1-x/a?partNumber=1&uploadId=u", "", false},
		{"PUT", "/b/p/run1-x/a?x-id=CopyObject", "", false}, // an x-id it does not name
		{"PUT", "/b/p/run1-x/a?x-id=PutObject&x-id=PutObject", "", false},
		{"GET", "/b/p/run1-x/a?acl", "", false},
		{"GET", "/b?list-type=2&prefix=p/", "", false},        // a listing above the run prefix
		{"GET", "/b?list-type=1&prefix=p/run1-x/", "", false}, // ListObjects v1
		{"GET", "/b?list-type=2", "", false},
		{"GET", "/b?list-type=2&prefix=p/run1-x/&versions", "", false},
		{"PUT", "/b?list-type=2&prefix=p/run1-x/", "", false},
		{"GET", "/b", "", false},
		{"GET", "/b?list-type=2&prefix=p/run1-x/&prefix=", "", false}, // a list key given twice
		{"GET", "/b?list-type=2&prefix=p/run1-x/&max-keys=1&max-keys=1", "", false},
	} {
		r := httptest.NewRequest(c.method, c.target, nil)
		key, refusal := g.scope(r)
		if (refusal == "") != c.ok || c.ok && key != c.key {
			t.Errorf("%s %s: key %q refusal %q, want admitted %v key %q", c.method, c.target, key, refusal, c.ok, c.key)
		}
	}
	for _, c := range []struct {
		method, target, header string
		ok                     bool
	}{
		{"PUT", "/b/p/run1-x/a", "X-Amz-Meta-Litestream-Timestamp", true},
		{"PUT", "/b/p/run1-x/a", "X-Amz-Date", true},
		{"PUT", "/b/p/run1-x/a", "X-Amz-Content-Sha256", true},
		{"PUT", "/b/p/run1-x/a", "Content-Type", true},
		{"PUT", "/b/p/run1-x/a", "X-Amz-Copy-Source", false}, // a copy: reads outside the prefix, charges no bytes
		{"PUT", "/b/p/run1-x/a", "x-amz-copy-source-range", false},
		{"PUT", "/b/p/run1-x/a", "X-Amz-Meta-Other", false},
		{"PUT", "/b/p/run1-x/a", "X-Amz-Security-Token", false},
		{"GET", "/b?list-type=2&prefix=p/run1-x/", "X-Amz-Request-Payer", false},
	} {
		r := httptest.NewRequest(c.method, c.target, nil)
		r.Header[c.header] = []string{"/b/elsewhere/secret"}
		if _, refusal := g.scope(r); (refusal == "") != c.ok {
			t.Errorf("%s %s with %s: refusal %q, want admitted %v", c.method, c.target, c.header, refusal, c.ok)
		}
	}
}

type seen struct {
	mu   sync.Mutex
	reqs []*http.Request
	body [][]byte
}

func testGateway(t *testing.T) (*gateway, *seen, *httptest.Server) {
	s := &seen{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs, s.body = append(s.reqs, r), append(s.body, b)
		s.mu.Unlock()
		w.Header().Set("ETag", `"e"`)
		fmt.Fprint(w, "upstream")
	}))
	t.Cleanup(up.Close)
	u, _ := url.Parse(up.URL + "/base")
	g := newGateway(&meter{}, upstream{endpoint: u, region: "auto", keyID: "KID", secret: "SECRET"}, "b", "p/", up.Client(), t.Logf)
	return g, s, serveGateway(g)
}

// inStep names a step in a request.
func inStep(name string, r *http.Request) *http.Request {
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+name+"/")
	return r
}

// inLane names the open lane step in a request, as Litestream's replication does.
func inLane(r *http.Request) *http.Request { return inStep(laneName, r) }

// serveGateway serves g as serve does, with each request's connection in its context.
func serveGateway(g *gateway) *httptest.Server {
	srv := httptest.NewUnstartedServer(g)
	srv.Config.ConnContext = g.server().ConnContext
	srv.Start()
	return srv
}

func TestGatewayForwardsSignedAndCharges(t *testing.T) {
	g, s, srv := testGateway(t)
	defer srv.Close()
	_, _ = g.meter.begin(lane, 100, 5, 5)
	req, _ := http.NewRequest("PUT", srv.URL+"/b/p/a b?x-id=PutObject", strings.NewReader("hello"))
	req.Header.Set("If-Match", `"etag"`)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+laneName+"/placeholder")
	req.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
	req.Header.Set("X-Amz-Meta-Litestream-Timestamp", "1")
	req.Header.Set("User-Agent", "not-forwarded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(got) != "upstream" || resp.Header.Get("ETag") != `"e"` {
		t.Fatalf("response %d %q %q, want upstream's", resp.StatusCode, got, resp.Header.Get("ETag"))
	}
	if len(s.reqs) != 1 {
		t.Fatalf("%d upstream requests, want 1", len(s.reqs))
	}
	r := s.reqs[0]
	sum := sha256.Sum256([]byte("hello"))
	auth := r.Header.Get("Authorization")
	switch {
	case r.Method != "PUT" || r.URL.EscapedPath() != "/base/b/p/a%20b" || r.URL.RawQuery != "x-id=PutObject":
		t.Errorf("upstream target %s %s?%s", r.Method, r.URL.EscapedPath(), r.URL.RawQuery)
	case string(s.body[0]) != "hello" || r.ContentLength != 5:
		t.Errorf("upstream body %q length %d", s.body[0], r.ContentLength)
	case r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]):
		t.Errorf("payload hash %q is not the body's SHA-256", r.Header.Get("X-Amz-Content-Sha256"))
	case !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=KID/") || strings.Contains(auth, "placeholder"):
		t.Errorf("upstream Authorization %q is not the gateway's own signature", auth)
	case !strings.Contains(auth, "SignedHeaders=host;if-match;x-amz-content-sha256;x-amz-date;x-amz-meta-litestream-timestamp,"):
		t.Errorf("signed headers in %q", auth)
	case r.Header.Get("If-Match") != `"etag"` || r.Header.Get("User-Agent") == "not-forwarded":
		t.Errorf("forwarded headers If-Match %q User-Agent %q", r.Header.Get("If-Match"), r.Header.Get("User-Agent"))
	}
	if b, w, rr := g.meter.end(g.meter.find(laneName)); b != 5 || w != 1 || rr != 1 {
		t.Errorf("charged %d %d %d, want 5 1 1", b, w, rr)
	}
}

func TestGatewayRefusesUnsentAndUncharged(t *testing.T) {
	g, s, srv := testGateway(t)
	defer srv.Close()
	do := func(method, target string, length int64, body string) int {
		req, _ := http.NewRequest(method, srv.URL+target, strings.NewReader(body))
		inLane(req)
		if length >= 0 {
			req.ContentLength = length
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := do("GET", "/b/p/a", -1, ""); code != http.StatusServiceUnavailable {
		t.Errorf("no step open: status %d, want 503", code)
	}
	_, _ = g.meter.begin(lane, maxObject+10, 5, 5)
	for _, c := range []struct {
		method, target string
		length         int64
		body           string
		want           int
	}{
		{"GET", "/b/q/a", -1, "", 403},
		{"DELETE", "/b/p/a", -1, "", 403},
		{"POST", "/b/p/a?uploads", -1, "", 403},
	} {
		if code := do(c.method, c.target, c.length, c.body); code != c.want && !(c.want == 0 && code == 403) {
			t.Errorf("%s %s: status %d, want %d", c.method, c.target, code, c.want)
		}
	}
	for _, c := range []struct{ target, header string }{ // a copy, and a listing whose second prefix leaves the run
		{"/b/p/copy", "X-Amz-Copy-Source"},
		{"/b?list-type=2&prefix=p/&prefix=", ""},
	} {
		r := httptest.NewRequest("GET", c.target, nil)
		if c.header != "" {
			r = httptest.NewRequest("PUT", c.target, strings.NewReader(""))
			r.Header.Set(c.header, "/b/elsewhere/secret")
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s: status %d, want 403", r.Method, c.target, w.Code)
		}
	}
	for _, n := range []int64{maxObject + 1, -1} { // over the single-object cap, or of unknown length: refused before any is read
		r := httptest.NewRequest("PUT", "/b/p/a", strings.NewReader("x"))
		r.ContentLength = n
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("PUT of Content-Length %d: status %d, want 403", n, w.Code)
		}
	}
	if len(s.reqs) != 0 {
		t.Fatalf("%d refused requests reached the upstream", len(s.reqs))
	}
	if b, w, r := g.meter.end(g.meter.find(laneName)); b != 0 || w != 0 || r != 0 {
		t.Fatalf("refusals charged %d %d %d", b, w, r)
	}
}

func TestControlProtocol(t *testing.T) {
	dir := t.TempDir()
	ln, err := net.Listen("unix", filepath.Join(dir, "m.sock"))
	if err != nil {
		t.Fatal(err)
	}
	m := &meter{}
	quit := make(chan struct{})
	go control(ln, m, func() { close(quit) }, t.Logf)
	dial := func() (net.Conn, *bufio.Reader) {
		c, err := net.Dial("unix", filepath.Join(dir, "m.sock"))
		if err != nil {
			t.Fatal(err)
		}
		return c, bufio.NewReader(c)
	}
	say := func(c net.Conn, r *bufio.Reader, s string) string {
		fmt.Fprintln(c, s)
		l, _ := r.ReadString('\n')
		return strings.TrimSpace(l)
	}
	c, r := dial()
	for _, bad := range []string{"open lane 1 1", "open lane -1 1 1", "open lane 1 1 x", "open lane 01 1 1x", "open 1 1 1", "open other 1 1 1", "close"} {
		if got := say(c, r, bad); !strings.HasPrefix(got, "err") {
			t.Errorf("%q answered %q, want an error", bad, got)
		}
	}
	if got := say(c, r, "open lane 7 1 2"); got != "ok lane-1" {
		t.Fatalf("open answered %q", got)
	}
	c2, r2 := dial()
	if got := say(c2, r2, "open lane 1 1 1"); !strings.HasPrefix(got, "err") {
		t.Errorf("a second step opened beside the first: %q", got)
	}
	_ = m.admit(m.find("lane-1"), true, 7)
	if got := say(c, r, "close"); got != "used 7 1 1" {
		t.Errorf("close answered %q", got)
	}
	if got := say(c, r, "open lane 1 1 1"); got != "ok lane-2" {
		t.Fatalf("reopen answered %q", got)
	}
	c.Close() // a step whose probe is gone closes
	if !within(func() bool { return m.find("lane-2") == nil }) {
		t.Error("a step stayed open after its connection ended")
	}
	if got := say(c2, r2, "quit"); got != "bye" {
		t.Errorf("quit answered %q", got)
	}
	select {
	case <-quit:
	case <-time.After(time.Second):
		t.Error("quit did not stop the daemon")
	}
}

func TestGatewaySignsTheSessionTokenAndRefusesTheClients(t *testing.T) {
	for _, token := range []string{"FQoGZXIvYXdzEXAMPLETOKEN/+=", ""} {
		g, s, srv := testGateway(t)
		g.up.token = token
		_, _ = g.meter.begin(lane, 100, 5, 5)
		put := func(clientToken string) int {
			req, _ := http.NewRequest("PUT", srv.URL+"/b/p/a", strings.NewReader("hello"))
			inLane(req)
			if clientToken != "" {
				req.Header.Set("X-Amz-Security-Token", clientToken)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		// A client's own token is refused whether or not the gateway has one: it is unsent and uncharged.
		if code := put("CLIENT-TOKEN"); code != http.StatusForbidden || len(s.reqs) != 0 {
			t.Errorf("token %q: a client's token gave status %d and %d upstream requests, want 403 and none", token, code, len(s.reqs))
		}
		if code := put(""); code != 200 || len(s.reqs) != 1 {
			t.Fatalf("token %q: status %d, %d upstream requests", token, code, len(s.reqs))
		}
		r, auth := s.reqs[0], s.reqs[0].Header.Get("Authorization")
		signed := strings.Contains(auth, "SignedHeaders=host;x-amz-content-sha256;x-amz-date;x-amz-security-token,")
		switch {
		case token != "" && (r.Header.Get("X-Amz-Security-Token") != token || !signed):
			t.Errorf("token set: upstream X-Amz-Security-Token %q, Authorization %q; want the gateway's token, signed", r.Header.Get("X-Amz-Security-Token"), auth)
		case token == "" && (r.Header.Values("X-Amz-Security-Token") != nil || !strings.Contains(auth, "SignedHeaders=host;x-amz-content-sha256;x-amz-date,")):
			t.Errorf("no token: upstream X-Amz-Security-Token %q, Authorization %q; want none", r.Header.Values("X-Amz-Security-Token"), auth)
		}
		if b, w, rr := g.meter.end(g.meter.find(laneName)); b != 5 || w != 1 || rr != 1 {
			t.Errorf("token %q: charged %d %d %d, want 5 1 1 (the refused PUT charged nothing)", token, b, w, rr)
		}
		srv.Close()
	}
}

// Every answered request leaves one log line with what the store answered: its status, S3 error code, identifiers
// and byte counts. No line holds the key, the signature, the session token or the rest of an error's body. A
// redirect is such an answer: neither the gateway nor, without its Location, the client follows it.
func TestGatewayRecordsEveryAnswer(t *testing.T) {
	const errorBody = `<?xml version="1.0"?><Error><Code>SlowDown</Code><StringToSign>SIGNED-STRING</StringToSign></Error>`
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", "D1")
		w.Header().Set("Server", "S1")
		w.Header().Set("Location", other.URL)
		w.Header().Set("ETag", `"e1"`)
		w.Header().Set("Cf-Ray", "ray-SJC")
		w.Header().Set("X-Amz-Request-Id", "rid\tx")
		w.Header().Set("X-Other", "UNLISTED")
		switch r.URL.Path {
		case "/b/p/slow":
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, errorBody)
		case "/b/p/big": // an error body longer than the part searched for a code
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, strings.Repeat("x", 5000)+errorBody)
		case "/b/p/moved":
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/b/p/cut": // a body shorter than its Content-Length
			w.Header().Set("Content-Length", "10")
			fmt.Fprint(w, "four")
		case "/b/p/later": // the body ends 300 ms after the headers
			w.(http.Flusher).Flush()
			time.Sleep(300 * time.Millisecond)
			fmt.Fprint(w, "late")
		default: // a success whose content looks like an error
			fmt.Fprint(w, "<Code>Content</Code>")
		}
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	var mu sync.Mutex
	var logs []string
	g := newGateway(&meter{}, upstream{endpoint: u, region: "auto", keyID: "KEY-ID", secret: "SECRET", token: "TOKEN"}, "b", "p/", up.Client(),
		func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() })
	_, _ = g.meter.begin(lane, 100, 10, 10)
	ms := regexp.MustCompile(` ms=([0-9]+) `)
	const ids = ` etag="\"e1\"" date="D1" server="S1" x-amz-request-id="rid\tx" cf-ray="ray-SJC"`
	noSecret := func(line string) {
		t.Helper()
		for _, secret := range []string{"KEY-ID", "SECRET", "TOKEN", "Signature", "SIGNED-STRING", "UNLISTED"} {
			if strings.Contains(line, secret) {
				t.Errorf("the log line holds %s: %s", secret, line)
			}
		}
	}
	for _, c := range []struct{ method, target, body, want, answer string }{
		{"PUT", "/b/p/a?x-id=PutObject", "hello", "sent=5 status=200 received=20 MS proto=HTTP/1.1" + ids, "<Code>Content</Code>"},
		{"GET", "/b/p/slow", "", fmt.Sprintf("sent=0 status=503 received=%d MS proto=HTTP/1.1 code=SlowDown", len(errorBody)) + ids, errorBody},
		{"GET", "/b/p/big", "", fmt.Sprintf("sent=0 status=500 received=%d MS proto=HTTP/1.1", 5000+len(errorBody)) + ids, strings.Repeat("x", 5000) + errorBody},
		{"GET", "/b/p/moved", "", "sent=0 status=307 received=0 MS proto=HTTP/1.1" + ids, ""},
		{"PUT", "/b/p/moved", "hello", "sent=5 status=307 received=0 MS proto=HTTP/1.1" + ids, ""},
		{"GET", "/b/p/cut", "", "sent=0 status=200 received=4 MS proto=HTTP/1.1" + ids + ` body-error="unexpected EOF"`, "four"},
		{"GET", "/b/p/later", "", "sent=0 status=200 received=4 MS proto=HTTP/1.1" + ids, "late"},
	} {
		logs = nil
		w := httptest.NewRecorder()
		g.ServeHTTP(w, inLane(httptest.NewRequest(c.method, c.target, strings.NewReader(c.body))))
		if w.Body.String() != c.answer {
			t.Errorf("%s: the client read %d bytes, want the store's %d unchanged", c.target, w.Body.Len(), len(c.answer))
		}
		want := other.URL
		if c.target == "/b/p/moved" {
			want = ""
		}
		if got := w.Header().Get("Location"); got != want || elsewhere.Load() != 0 {
			t.Errorf("%s %s: the client got Location %q, want %q; %d requests followed it, want none", c.method, c.target, got, want, elsewhere.Load())
		}
		if len(logs) != 1 {
			t.Fatalf("%s: %d log lines %q, want one", c.target, len(logs), logs)
		}
		if got, want := ms.ReplaceAllString(logs[0], " MS "), "forwarded "+c.method+" "+c.target+" "+c.want; got != want {
			t.Errorf("logged\n %s\nwant\n %s", got, want)
		}
		if m := ms.FindStringSubmatch(logs[0]); c.target == "/b/p/later" && (m == nil || len(m[1]) < 3 || m[1] < "290" && len(m[1]) == 3) {
			t.Errorf("%s: want at least the 300 ms its body took", logs[0])
		}
		noSecret(logs[0])
	}
	up.Close()
	logs = nil
	g.ServeHTTP(httptest.NewRecorder(), inLane(httptest.NewRequest("PUT", "/b/p/a", strings.NewReader("hello"))))
	if len(logs) != 1 || !regexp.MustCompile(`^upstream PUT /b/p/a sent=5 ms=[0-9]+: .+`).MatchString(logs[0]) {
		t.Errorf("a store that did not answer logged %q, want one upstream line", logs)
	}
	noSecret(strings.Join(logs, "\n"))
	logs = nil
	g.client.Transport = http2Answer{}
	g.ServeHTTP(httptest.NewRecorder(), inLane(httptest.NewRequest("GET", "/b/p/a", nil)))
	if len(logs) != 1 || !strings.HasSuffix(logs[0], " proto=HTTP/2.0") {
		t.Errorf("an HTTP/2 answer logged %q, want one line ending proto=HTTP/2.0", logs)
	}
}

// http2Answer answers every request with an empty HTTP/2 200.
type http2Answer struct{}

func (http2Answer) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Proto: "HTTP/2.0", Header: http.Header{}, Body: http.NoBody}, nil
}

// slowUpstream answers a GET at once and holds each PUT until the test releases one.
type slowUpstream struct {
	srv     *httptest.Server
	mu      sync.Mutex
	puts    int
	gets    int
	release chan struct{}
	once    sync.Once
}

// unblock answers every held PUT and any later one, so a failing test's servers can close.
func (u *slowUpstream) unblock() { u.once.Do(func() { close(u.release) }) }

func newSlowUpstream(t *testing.T) *slowUpstream {
	u := &slowUpstream{release: make(chan struct{}, 16)}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		u.mu.Lock()
		if r.Method == http.MethodPut {
			u.puts++
		} else {
			u.gets++
		}
		u.mu.Unlock()
		if r.Method == http.MethodPut {
			<-u.release
		}
		fmt.Fprint(w, "ok")
	}))
	t.Cleanup(func() { u.unblock(); u.srv.Close() })
	return u
}

func (u *slowUpstream) count() (puts, gets int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.puts, u.gets
}

func (u *slowUpstream) gateway(t *testing.T, logf func(string, ...any)) *gateway {
	ep, _ := url.Parse(u.srv.URL)
	g := newGateway(&meter{}, upstream{endpoint: ep, region: "auto", keyID: "KID", secret: "SECRET"}, "b", "p/", u.srv.Client(), logf)
	_, _ = g.meter.begin(lane, 1<<20, 10, 10)
	return g
}

// within polls cond for up to five seconds.
func within(cond func() bool) bool {
	for i := 0; i < 500; i++ {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

// recv waits up to ten seconds for a status, so a mutant that holds a request fails the test instead of hanging it.
func recv(t *testing.T, ch chan int) int {
	t.Helper()
	select {
	case code := <-ch:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("a request did not return")
		return 0
	}
}

// readFlag is a request body that records whether anything read it.
type readFlag struct {
	r    io.Reader
	read atomic.Bool
}

func (f *readFlag) Read(p []byte) (int, error) { f.read.Store(true); return f.r.Read(p) }

// P12b: at most 2 forwarded writes in flight across all steps. The third of three concurrent PUTs, one of the lane and
// two of uploads, is neither read nor forwarded
// until one of the first two has its upstream answer, and a GET sent meanwhile is forwarded at once.
func TestGatewayHoldsAtMostTwoWritesInFlight(t *testing.T) {
	u := newSlowUpstream(t)
	g := u.gateway(t, t.Logf)
	u1, _ := g.meter.begin(upload, 1<<20, 10, 10)
	u2, _ := g.meter.begin(upload, 1<<20, 10, 10)
	names := []string{laneName, u1.name, u2.name}
	var bodies [3]*readFlag
	var done [3]chan int
	for i := range bodies {
		bodies[i], done[i] = &readFlag{r: strings.NewReader("hello")}, make(chan int, 1)
		if i == 2 && !within(func() bool { p, _ := u.count(); return p == 2 }) {
			t.Fatal("the first two PUTs did not reach the upstream")
		}
		go func() {
			r := inStep(names[i], httptest.NewRequest("PUT", "/b/p/a", bodies[i]))
			r.ContentLength = 5
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			done[i] <- w.Code
		}()
	}
	time.Sleep(300 * time.Millisecond)
	if p, _ := u.count(); p != 2 || bodies[2].read.Load() {
		t.Fatalf("with two PUTs in flight: %d upstream PUTs, third body read %v; want 2 and unread", p, bodies[2].read.Load())
	}
	get := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		g.ServeHTTP(w, inLane(httptest.NewRequest("GET", "/b/p/a", nil)))
		get <- w.Code
	}()
	select {
	case code := <-get:
		if _, n := u.count(); code != 200 || n != 1 {
			t.Errorf("GET beside two writes: status %d, %d upstream GETs", code, n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a GET waited behind two writes in flight")
	}
	if bodies[2].read.Load() {
		t.Fatal("the third PUT's body was read while two writes were in flight")
	}
	u.release <- struct{}{} // the upstream answers one of the first two
	if !within(func() bool { p, _ := u.count(); return p == 3 }) || !bodies[2].read.Load() {
		t.Fatal("the third PUT was not forwarded once a write slot was free")
	}
	u.release <- struct{}{}
	u.release <- struct{}{}
	for i := range done {
		if code := recv(t, done[i]); code != 200 {
			t.Errorf("PUT %d: status %d", i, code)
		}
	}
	if b, w, r := g.meter.end(g.meter.find(laneName)); b != 5 || w != 1 || r != 2 || u1.usedB != 5 || u2.usedB != 5 {
		t.Errorf("the lane was charged %d %d %d and the uploads %d and %d bytes, want 5 1 2, 5 and 5", b, w, r, u1.usedB, u2.usedB)
	}
}

// A PUT waiting for a write slot whose client goes away is neither read, forwarded nor charged, though
// net/http does not end its context (its body is unread); one whose client stays is forwarded when a slot frees.
func TestGatewayDropsAWaitingWriteWhoseClientLeft(t *testing.T) {
	u := newSlowUpstream(t)
	var mu sync.Mutex
	var logs []string
	g := u.gateway(t, func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() })
	abandoned := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, l := range logs {
			if strings.HasPrefix(l, "abandoned PUT ") {
				n++
			}
		}
		return n
	}
	srv := serveGateway(g)
	defer func() { u.unblock(); srv.Close() }()
	held := make(chan int, 2)
	for range 2 { // two writes in flight, held at the upstream
		go func() {
			r := inLane(httptest.NewRequest("PUT", "/b/p/held", strings.NewReader("hello")))
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			held <- w.Code
		}()
	}
	if !within(func() bool { p, _ := u.count(); return p == 2 }) {
		t.Fatal("the first two PUTs did not reach the upstream")
	}
	stays := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("PUT", srv.URL+"/b/p/stays", strings.NewReader("stays"))
		inLane(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			stays <- 0
			return
		}
		resp.Body.Close()
		stays <- resp.StatusCode
	}()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(c, "PUT /b/p/leaves HTTP/1.1\r\nHost: x\r\nAuthorization: AWS4-HMAC-SHA256 Credential=probe-gateway/\r\nContent-Length: 6\r\n\r\nleaves")
	time.Sleep(300 * time.Millisecond) // both are waiting for a slot
	c.Close()
	if !within(func() bool { return abandoned() == 1 }) {
		t.Fatal("the waiting PUT whose client closed its connection was not abandoned")
	}
	for range 2 {
		u.release <- struct{}{}
	}
	for range 2 {
		if code := recv(t, held); code != 200 {
			t.Errorf("held PUT: status %d", code)
		}
	}
	u.release <- struct{}{}
	select {
	case code := <-stays:
		if code != 200 {
			t.Errorf("the waiting PUT whose client stayed: status %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting PUT whose client stayed was not forwarded")
	}
	time.Sleep(200 * time.Millisecond)
	if p, _ := u.count(); p != 3 || abandoned() != 1 {
		t.Errorf("%d upstream PUTs and %d abandoned, want 3 and 1", p, abandoned())
	}
	if b, w, r := g.meter.end(g.meter.find(laneName)); b != 15 || w != 3 || r != 3 {
		t.Errorf("charged %d %d %d, want 15 3 3: the abandoned PUT is charged nothing", b, w, r)
	}
}

// A PUT waiting for a write slot whose request context ends is neither read, forwarded nor charged, and is
// answered 503. On this gateway net/http ends the context when the client of a request with no body, such as a
// PUT of length 0, goes away; this case cancels the context directly.
func TestGatewayWaitEndsWithTheRequestContext(t *testing.T) {
	u := newSlowUpstream(t)
	g := u.gateway(t, t.Logf)
	g.writes <- struct{}{} // both slots taken
	g.writes <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	body := &readFlag{r: strings.NewReader("hello")}
	r := inLane(httptest.NewRequest("PUT", "/b/p/a", body)).WithContext(ctx)
	r.ContentLength = 5
	done := make(chan struct{})
	w := httptest.NewRecorder()
	go func() { g.ServeHTTP(w, r); close(done) }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a waiting PUT outlived its request's context")
	}
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("abandoned PUT answered %d, want 503", w.Code)
	}
	if p, _ := u.count(); p != 0 || body.read.Load() {
		t.Errorf("%d upstream PUTs, body read %v; want none and unread", p, body.read.Load())
	}
	if b, w, rr := g.meter.end(g.meter.find(laneName)); b != 0 || w != 0 || rr != 0 {
		t.Errorf("charged %d %d %d, want nothing", b, w, rr)
	}
}

func TestUpstreamFromEnvReadsTheSessionToken(t *testing.T) {
	t.Setenv("Q13_S3_ENDPOINT", "https://acct.r2.cloudflarestorage.com")
	t.Setenv("Q13_S3_KEY_ID", "KID")
	t.Setenv("Q13_S3_SECRET", "SECRET")
	for _, token := range []string{"TOKEN", ""} {
		t.Setenv("Q13_S3_SESSION_TOKEN", token)
		up, err := upstreamFromEnv()
		if err != nil || up.token != token || up.keyID != "KID" || up.secret != "SECRET" || up.region != "auto" {
			t.Errorf("Q13_S3_SESSION_TOKEN=%q: upstream %+v, %v", token, up, err)
		}
	}
}

// A PUT that holds a slot gives it back on every way out: a short body, no room in the step, an upstream that
// fails. After each, no slot is still held.
func TestGatewayGivesBackTheSlotOnEveryPath(t *testing.T) {
	u := newSlowUpstream(t)
	u.unblock() // the upstream answers at once
	g := u.gateway(t, t.Logf)
	put := func(g *gateway, body string, length int64) int { // a PUT left waiting for a slot gives up after 2 s
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		r := inLane(httptest.NewRequest("PUT", "/b/p/a", strings.NewReader(body))).WithContext(ctx)
		r.ContentLength = length
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w.Code
	}
	for i := 0; i < 3; i++ { // a body shorter than its Content-Length: 400
		if code := put(g, "hi", 5); code != http.StatusBadRequest {
			t.Fatalf("short body: status %d", code)
		}
	}
	g.meter.find(laneName).allowW = 0
	for i := 0; i < 3; i++ { // no room in the step: 503
		if code := put(g, "hello", 5); code != http.StatusServiceUnavailable {
			t.Fatalf("no room: status %d", code)
		}
	}
	dead, _ := url.Parse("http://127.0.0.1:1")
	bad := newGateway(&meter{}, upstream{endpoint: dead, region: "auto", keyID: "K", secret: "S"}, "b", "p/", http.DefaultClient, t.Logf)
	_, _ = bad.meter.begin(lane, 100, 10, 10)
	for i := 0; i < 3; i++ { // the upstream refuses the connection: 502
		if code := put(bad, "hello", 5); code != http.StatusBadGateway {
			t.Fatalf("failed upstream: status %d", code)
		}
	}
	for _, gw := range []*gateway{g, bad} {
		if n := len(gw.writes); n != 0 {
			t.Errorf("%d write slots still held after every PUT returned", n)
		}
	}
}

// abandonedClient holds both write slots, sends one whole PUT over a raw connection, lets end act on the
// connection while the PUT waits, and returns the gateway, its upstream, the connection, the abandoned-log
// count, and free, which gives back the two held slots once (cleanup calls it too).
func abandonedClient(t *testing.T, end func(c *net.TCPConn)) (*gateway, *slowUpstream, *net.TCPConn, func() int, func()) {
	u := newSlowUpstream(t)
	var mu sync.Mutex
	var logs []string
	g := u.gateway(t, func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() })
	srv := serveGateway(g)
	var once sync.Once
	free := func() { once.Do(func() { <-g.writes; <-g.writes }) }
	// Cleanup frees the slots, so a failing case's waiting PUT can end.
	t.Cleanup(func() { u.unblock(); free(); srv.Close() })
	g.writes <- struct{}{} // both slots held
	g.writes <- struct{}{}
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(c, "PUT /b/p/w HTTP/1.1\r\nHost: x\r\nAuthorization: AWS4-HMAC-SHA256 Credential=probe-gateway/\r\nContent-Length: 4\r\n\r\nbody")
	time.Sleep(200 * time.Millisecond) // the PUT is waiting for a slot
	end(c.(*net.TCPConn))
	return g, u, c.(*net.TCPConn), func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, l := range logs {
			if strings.HasPrefix(l, "abandoned PUT ") {
				n++
			}
		}
		return n
	}, free
}

// A client that half-closes (shutdown of its write side) after its whole PUT, while both slots are held, reads
// 503 SlowDown, never a success: the write was neither forwarded nor charged.
func TestGatewayAnswersAHalfClosedWaitingWrite503(t *testing.T) {
	g, u, c, abandoned, _ := abandonedClient(t, func(c *net.TCPConn) { _ = c.CloseWrite() })
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if strings.TrimSpace(line) != "HTTP/1.1 503 Service Unavailable" {
		t.Errorf("half-closed waiting PUT read %q (%v), want 503", strings.TrimSpace(line), err)
	}
	if p, _ := u.count(); p != 0 || abandoned() != 1 {
		t.Errorf("%d upstream PUTs, %d abandoned; want 0 and 1", p, abandoned())
	}
	if b, w, r := g.meter.end(g.meter.find(laneName)); b != 0 || w != 0 || r != 0 {
		t.Errorf("charged %d %d %d, want nothing", b, w, r)
	}
}

// A client that resets its connection (SO_LINGER 0) while its PUT waits is seen gone: CLOSE, not CLOSE_WAIT.
func TestGatewayDropsAWaitingWriteWhoseClientReset(t *testing.T) {
	g, u, _, abandoned, free := abandonedClient(t, func(c *net.TCPConn) { _ = c.SetLinger(0); _ = c.Close() })
	if !within(func() bool { return abandoned() == 1 }) {
		t.Fatal("the waiting PUT whose client reset its connection was not abandoned")
	}
	free() // both slots free: an abandoned PUT must not take one and go on
	time.Sleep(300 * time.Millisecond)
	if p, _ := u.count(); p != 0 {
		t.Errorf("%d upstream PUTs, want 0", p)
	}
	if b, w, r := g.meter.end(g.meter.find(laneName)); b != 0 || w != 0 || r != 0 {
		t.Errorf("charged %d %d %d, want nothing", b, w, r)
	}
}
