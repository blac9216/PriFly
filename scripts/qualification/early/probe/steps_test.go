package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// serveControl serves g's step protocol on dir's control socket, as the run daemon does.
func serveControl(t *testing.T, g *gateway, dir string, logf func(string, ...any)) {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(dir, "m.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go control(ln, g.meter, func() {}, logf)
}

// serveRun serves st as run 1 to the probe's verbs, through a gateway to the store at u.
func serveRun(t *testing.T, st *runState, u *url.URL) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("Q13_PROBE_STATE", root)
	g := newGateway(&meter{}, upstream{endpoint: u, region: "auto", keyID: "KID", secret: "SECRET"}, st.Bucket, st.Prefix, http.DefaultClient, t.Logf)
	srv := serveGateway(g)
	t.Cleanup(srv.Close)
	serveControl(t, g, st.Dir, t.Logf)
	if err := errors.Join(st.save(), os.WriteFile(filepath.Join(root, "run1"), []byte(st.Dir), 0o600),
		os.WriteFile(filepath.Join(st.Dir, "port"), []byte(srv.URL[strings.LastIndex(srv.URL, ":")+1:]), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func mustOpen(t *testing.T, dir, kind string, b, w, r int64) *stepConn {
	t.Helper()
	s, err := openStep(dir, kind, []int64{b, w, r})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// send sends one request in a step's name through g and returns its status.
func send(g *gateway, name, method, body string) int {
	w := httptest.NewRecorder()
	g.ServeHTTP(w, inStep(name, httptest.NewRequest(method, "/b/p/a", strings.NewReader(body))))
	return w.Code
}

// A lane step, two uploads and an audit open together: each is charged exactly its own requests, also when one has
// used up its allowance and another is killed, and together they are charged what the store received.
func TestStepsOpenTogetherAreChargedApart(t *testing.T) {
	g, s, srv := testGateway(t)
	defer srv.Close()
	dir := t.TempDir()
	var mu sync.Mutex
	var logs string
	serveControl(t, g, dir, func(f string, a ...any) { mu.Lock(); logs += fmt.Sprintf(f, a...) + "\n"; mu.Unlock() })
	l, u1 := mustOpen(t, dir, lane, 100, 9, 9), mustOpen(t, dir, upload, 100, 9, 9)
	u2, a := mustOpen(t, dir, upload, 11, 9, 9), mustOpen(t, dir, audit, 0, 0, 9)
	for _, kind := range []string{lane, audit} {
		if _, err := openStep(dir, kind, []int64{1, 1, 1}); err == nil {
			t.Errorf("a second %s step opened beside the first", kind)
		}
	}
	var wg sync.WaitGroup
	for _, c := range []struct{ name, method, body string }{
		{laneName, "PUT", "12345"}, {l.name, "GET", ""}, {u1.name, "PUT", "1234567"}, {u2.name, "PUT", "12345678901"},
		{a.name, "GET", ""}, {a.name, "GET", ""}, {a.name, "GET", ""},
	} {
		wg.Go(func() {
			if code := send(g, c.name, c.method, c.body); code != 200 {
				t.Errorf("%s of step %s: status %d", c.method, c.name, code)
			}
		})
	}
	wg.Wait()
	if code := send(g, u2.name, "PUT", "1"); code != http.StatusServiceUnavailable {
		t.Errorf("a write past upload 2's allowance: status %d, want 503", code)
	}
	u1.c.Close() // its probe is killed
	if !within(func() bool { return g.meter.find(u1.name) == nil }) {
		t.Fatal("a step stayed open after its probe was killed")
	}
	if a, b := send(g, laneName, "PUT", "123"), send(g, u2.name, "GET", ""); a != 200 || b != 200 {
		t.Errorf("after upload 1 was killed, the lane's write got status %d and upload 2's read %d", a, b)
	}
	for _, c := range []struct {
		s       *stepConn
		b, w, r int64
	}{{l, 8, 2, 3}, {u2, 11, 1, 2}, {a, 0, 0, 3}} {
		if b, w, r, err := c.s.close(); err != nil || b != c.b || w != c.w || r != c.r {
			t.Errorf("step %s used %d %d %d (%v), want %d %d %d", c.s.name, b, w, r, err, c.b, c.w, c.r)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"step upload-2 ended with its connection: used 7 1 1\n", "step lane-1 closed: used 8 2 3\n",
		"step upload-3 closed: used 11 1 2\n", "step audit-4 closed: used 0 0 3\n"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the daemon's log lacks %q:\n%s", want, logs)
		}
	}
	n := 0
	for _, b := range s.body {
		n += len(b)
	}
	if len(s.reqs) != 9 || n != 26 { // 3+1+2+3 requests, 8+7+11 bytes
		t.Errorf("the store received %d requests and %d bytes, want 9 and 26", len(s.reqs), n)
	}
}

// With exactly one step open, a request that names no step, an unknown one or one that has ended is refused, unread,
// unsent and uncharged, and so is Litestream's replication unless that step is the lane's.
func TestOnlyARequestThatNamesAnOpenStepIsSent(t *testing.T) {
	for _, kind := range []string{lane, upload, audit} {
		g, s, srv := testGateway(t)
		ended, _ := g.meter.begin(kind, 100, 9, 9)
		g.meter.end(ended)
		open, _ := g.meter.begin(kind, 100, 9, 9)
		const named = "AWS4-HMAC-SHA256 Credential="
		auths := []string{"", "Bearer " + open.name, named + "/", named + kind + "/", named + "upload-9/", named + ended.name + "/", named + open.name}
		if kind != lane {
			auths = append(auths, named+laneName+"/")
		}
		for _, auth := range auths {
			body := &readFlag{r: strings.NewReader("hello")}
			r, w := httptest.NewRequest("PUT", "/b/p/a", body), httptest.NewRecorder()
			r.ContentLength = 5
			r.Header.Set("Authorization", auth)
			g.ServeHTTP(w, r)
			if w.Code != http.StatusServiceUnavailable || body.read.Load() {
				t.Errorf("with only %s open, Authorization %q: status %d, body read %v; want 503 and unread", open.name, auth, w.Code, body.read.Load())
			}
		}
		if len(s.reqs) != 0 || open.usedB != 0 || open.usedW != 0 || open.usedR != 0 {
			t.Errorf("with only %s open: %d requests sent, charged %+v", open.name, len(s.reqs), open)
		}
		srv.Close()
	}
}

// A write whose step ends while it waits for a slot is refused, unsent, and charged to no step, although another step
// of the same kind is open when a slot frees.
func TestAWriteThatOutlivesItsStepIsRefused(t *testing.T) {
	for i, c := range []struct {
		kind        string
		fixed, kill bool
	}{{lane, true, false}, {lane, true, true}, {lane, false, true}, {upload, false, false}, {upload, false, true}, {audit, false, true}} {
		g, s, srv := testGateway(t)
		dir := t.TempDir()
		serveControl(t, g, dir, t.Logf)
		first := mustOpen(t, dir, c.kind, 100, 9, 9)
		name := first.name
		if c.fixed {
			name = laneName
		}
		g.writes <- struct{}{} // both slots held
		g.writes <- struct{}{}
		done := make(chan int, 1)
		go func() { done <- send(g, name, "PUT", "hello") }()
		time.Sleep(200 * time.Millisecond) // the write is waiting for a slot
		if !c.kill {
			_, _, _, _ = first.close()
		}
		first.c.Close()
		if !within(func() bool { return g.meter.find(first.name) == nil }) {
			t.Fatal("the first step did not end")
		}
		next := mustOpen(t, dir, c.kind, 100, 9, 9)
		<-g.writes
		<-g.writes
		if code := recv(t, done); code != http.StatusServiceUnavailable || len(s.reqs) != 0 {
			t.Errorf("case %d: the late write got status %d, %d sent; want 503 and none", i, code, len(s.reqs))
		}
		if b, w, r, err := next.close(); err != nil || b != 0 || w != 0 || r != 0 {
			t.Errorf("case %d: the next step was charged %d %d %d (%v)", i, b, w, r, err)
		}
		srv.Close()
	}
}

// The planned bound of a group and of a renewal holds a snapshot and a compaction of a database at its ceiling with
// 4 MiB more, and not one byte beyond; 65 MiB, the bound before, did not hold the second file.
func TestAGroupsPlannedBoundHoldsASnapshotAndACompaction(t *testing.T) {
	big := strings.Repeat("x", dbMaxBytes)
	for _, what := range []string{"group", "renewal"} {
		out, err := plan([]string{"1", what, "0", "0", "0", "0"})
		if err != nil {
			t.Fatal(err)
		}
		g, s, srv := testGateway(t)
		l, _ := g.meter.begin(lane, out["planBytes"].(int64), int64(out["planWrites"].(int)), int64(out["planRequests"].(int)))
		for i, body := range []string{big, big, big[:4<<20]} {
			if code := send(g, laneName, "PUT", body); code != 200 {
				t.Errorf("%s: write %d of %d bytes: status %d", what, i, len(body), code)
			}
		}
		if code := send(g, laneName, "PUT", "x"); code != http.StatusServiceUnavailable || len(s.reqs) != 3 {
			t.Errorf("%s: a byte past the bound: status %d, %d writes sent", what, code, len(s.reqs))
		}
		if b, w, r := g.meter.end(l); b != 132<<20 || w != 3 || r != 3 {
			t.Errorf("%s: charged %d %d %d, want 132 MiB 3 3", what, b, w, r)
		}
		before, _ := g.meter.begin(lane, 65<<20, 64, 2048)
		if a, b := send(g, laneName, "PUT", big), send(g, laneName, "PUT", big); a != 200 || b != http.StatusServiceUnavailable || before.usedB != dbMaxBytes {
			t.Errorf("at 65 MiB: status %d, then %d, charged %d bytes", a, b, before.usedB)
		}
		srv.Close()
	}
}

// A connection holds one step. A second open on it is refused, whatever its kind, and the first step still ends with
// the connection.
func TestAConnectionOpensOneStepAtATime(t *testing.T) {
	g, _, srv := testGateway(t)
	defer srv.Close()
	dir := t.TempDir()
	serveControl(t, g, dir, t.Logf)
	for _, second := range []string{lane, upload, audit} {
		first := mustOpen(t, dir, upload, 1, 1, 1)
		if line, err := first.say("open " + second + " 1 1 1"); err != nil || line != "err protocol" {
			t.Errorf("a second open, of kind %s: %q %v, want it refused", second, line, err)
		}
		first.c.Close()
		if !within(func() bool { g.meter.mu.Lock(); defer g.meter.mu.Unlock(); return len(g.meter.steps) == 0 }) {
			t.Errorf("a step stayed open after its connection ended, with a refused open of kind %s", second)
		}
	}
}

// A step that ends while its write holds a slot gives the slot back: at once if its probe was killed, and otherwise,
// as for Litestream, when the store has answered. The next write then goes ahead.
func TestAWriteOfAnEndedStepGivesBackItsSlot(t *testing.T) {
	for _, killed := range []bool{true, false} {
		u, dir := newSlowUpstream(t), t.TempDir()
		g := u.gateway(t, t.Logf)
		serveControl(t, g, dir, t.Logf)
		g.writes <- struct{}{} // the other slot
		put := func(ctx context.Context, name string) chan int {
			done := make(chan int, 1)
			go func() {
				w := httptest.NewRecorder()
				g.ServeHTTP(w, inStep(name, httptest.NewRequest("PUT", "/b/p/a", strings.NewReader("hello"))).WithContext(ctx))
				done <- w.Code
			}()
			return done
		}
		arrived := func(n int) {
			t.Helper()
			if !within(func() bool { puts, _ := u.count(); return puts == n }) {
				t.Fatalf("killed %v: write %d did not reach the store", killed, n)
			}
		}
		ctx, kill := context.WithCancel(context.Background())
		defer kill()
		s := mustOpen(t, dir, upload, 9, 9, 9)
		first := put(ctx, s.name)
		arrived(1)
		next := put(context.Background(), laneName)
		time.Sleep(200 * time.Millisecond) // it is waiting for the slot
		if puts, _ := u.count(); puts != 1 {
			t.Fatalf("killed %v: a write passed two that hold both slots", killed)
		}
		if s.c.Close(); killed {
			kill()
		}
		if !within(func() bool { return g.meter.find(s.name) == nil }) {
			t.Fatal("the step did not end")
		}
		if !killed {
			u.release <- struct{}{}
		}
		recv(t, first)
		arrived(2)
		u.unblock()
		if code := recv(t, next); code != 200 || len(g.writes) != 1 {
			t.Errorf("killed %v: the next write got status %d, %d slots held", killed, code, len(g.writes))
		}
	}
}

// All the steps that may be open at once: each opens, and each one's request is sent.
func TestSixteenUploadsRunBesideTheLaneAndAnAudit(t *testing.T) {
	g, s, srv := testGateway(t)
	defer srv.Close()
	dir := t.TempDir()
	serveControl(t, g, dir, t.Logf)
	steps := []*stepConn{mustOpen(t, dir, lane, 1, 1, 1), mustOpen(t, dir, audit, 0, 0, 1)}
	for range maxGroup {
		steps = append(steps, mustOpen(t, dir, upload, 1, 1, 1))
	}
	var wg sync.WaitGroup
	for i, c := range steps {
		wg.Go(func() {
			method, body := "PUT", "x"
			if i == 1 {
				method, body = "GET", ""
			}
			if code := send(g, c.name, method, body); code != 200 {
				t.Errorf("step %s: status %d", c.name, code)
			}
		})
	}
	wg.Wait()
	for _, c := range steps {
		if _, _, r, err := c.close(); err != nil || r != 1 {
			t.Errorf("step %s: %d requests, %v", c.name, r, err)
		}
	}
	if len(s.reqs) != 18 {
		t.Errorf("the store received %d requests, want 18", len(s.reqs))
	}
}

// Litestream replicates whenever it likes, so a write of its own can arrive during each of the lane's steps. It is
// accepted and charged to that step.
func TestLitestreamMayWriteDuringEachLaneStep(t *testing.T) {
	c := newChain(t)
	defer func() { beforeBegin = func() {} }()
	published, _ := groupSetup(t)
	for _, x := range []struct {
		verb, args string
		st         *runState
		writes     int64
	}{
		{"group", "1 0", miniRun(t), 1},
		{"verify", fmt.Sprint(c.seq[doubtTo-1], " ", waitingTXID), c.waiting(t, c.stored(), nil, doubtAt, doubtTo), 1},
		{"publish", "6 00000000000000aa", published, 2},
	} {
		port, _ := os.ReadFile(filepath.Join(x.st.Dir, "port"))
		inner := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "127.0.0.1:" + string(port)})
		var once sync.Once
		code := 0
		replicate := func() {
			port, _ := os.ReadFile(filepath.Join(x.st.Dir, "port")) // the gateway's
			r, _ := http.NewRequest("PUT", "http://127.0.0.1:"+string(port)+"/b/p/litestream", strings.NewReader("x"))
			if resp, err := http.DefaultClient.Do(inStep(laneName, r)); err == nil {
				code = resp.StatusCode
				resp.Body.Close()
			}
		}
		store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/b/p/litestream" {
				return
			}
			once.Do(replicate) // during the step's first request
			inner.ServeHTTP(w, r)
		}))
		defer store.Close()
		if beforeBegin = func() {}; x.verb == "group" { // which sends no request of its own
			beforeBegin = func() { once.Do(replicate) }
		}
		u, _ := url.Parse(store.URL)
		serveRun(t, x.st, u)
		if out, err := metered(x.verb, strings.Fields("1 "+x.args+" 99999 9 99")); err != nil || code != 200 || out["writes"] != x.writes {
			t.Errorf("%s: %v %v; Litestream's write got status %d, want 200 and %d writes charged", x.verb, out, err, code, x.writes)
		}
	}
}

// The kind of step each verb opens, seen from outside: with a lane step or an audit open, the daemon refuses another.
func TestEachVerbOpensItsKindOfStep(t *testing.T) {
	st := miniRun(t)
	u, _ := url.Parse("http://127.0.0.1:1")
	serveRun(t, st, u)
	for _, open := range []string{lane, upload, audit} {
		held := mustOpen(t, st.Dir, open, 0, 0, 0)
		for verb, c := range map[string][2]string{"artifact": {upload, "9 attempt-result 1"}, "group": {lane, "9 9"}, "sync": {lane, "9"},
			"verify": {lane, "9 0000000000000007"}, "publish": {lane, "9 0000000000000007"}, "audit": {audit, "9 0000000000000007 x"}} {
			_, err := metered(verb, strings.Fields("1 "+c[1]+" 0 0 0"))
			if busy := err != nil && strings.Contains(err.Error(), "a step of kind "+open+" is already open"); err == nil || busy != (c[0] == open && open != upload) {
				t.Errorf("%s with a step of kind %s open: %v", verb, open, err)
			}
		}
		_, _, _, _ = held.close()
	}
}
