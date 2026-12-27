package main

import (
	"errors"
	"fmt"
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
