package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// flaky holds one object and answers each request as script says, then honestly. A word is a status answered without
// applying the request, "lost" (applied, then 503), "drop" (applied, then the connection closes), "hang" (applied, no
// answer in time), "other" (another writer's object lands, then 503), "late" (503, and the PUT lands after the next
// GET), "cut" (applied, and the answer's body ends early), "slow" (applied, answered after the window), "succeeded"
// (applied, a successor's object lands, then 503) or "ok".
type flaky struct {
	mu     sync.Mutex
	body   string
	there  bool
	n      int
	script []string
	late   string
	seen   []string // each request's method and answer
	at     []time.Time
}

func (f *flaky) put(b string) { f.body, f.there, f.n = b, true, f.n+1 }

func (f *flaky) apply(r *http.Request, body string) int {
	tag := fmt.Sprintf(`"%d"`, f.n)
	switch im := r.Header.Get("If-Match"); {
	case r.Method == http.MethodGet && !f.there:
		return http.StatusNotFound
	case r.Method == http.MethodPut && (im != "" && im != tag || im == "" && f.there):
		return http.StatusPreconditionFailed
	case r.Method == http.MethodPut:
		f.put(body)
	}
	return http.StatusOK
}

func (f *flaky) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	unlock := sync.OnceFunc(f.mu.Unlock)
	defer unlock()
	word, status := "ok", 0
	if len(f.script) > 0 {
		word, f.script = f.script[0], f.script[1:]
	}
	f.at = append(f.at, time.Now())
	switch word {
	case "ok", "cut", "slow":
		status = f.apply(r, string(b))
		if word == "slow" {
			time.Sleep(repeatWindow * 3 / 2)
		}
	case "lost", "drop", "hang", "succeeded":
		f.apply(r, string(b))
		if word == "succeeded" {
			f.put("successor")
		}
		status = http.StatusServiceUnavailable
	case "other", "late":
		if word == "other" {
			f.put("other")
		} else {
			f.late = string(b)
		}
		status = http.StatusServiceUnavailable
	default:
		_, _ = fmt.Sscan(word, &status)
	}
	f.seen = append(f.seen, fmt.Sprintf("%s:%d", r.Method, status))
	switch word {
	case "drop":
		panic(http.ErrAbortHandler)
	case "hang":
		unlock()
		time.Sleep(2 * gatewayClient.Timeout)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%d"`, f.n))
	if word == "cut" {
		w.Header().Set("Content-Length", fmt.Sprint(len(f.body)+1))
	}
	w.WriteHeader(status)
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, f.body)
		if f.late != "" {
			f.put(f.late)
			f.late = ""
		}
	}
}

// quick makes the waits short, and a request's own limit longer than the window, as the real ones are.
func quick(t *testing.T) {
	after, jitter, window, limit := repeatAfter, repeatJitter, repeatWindow, gatewayClient.Timeout
	t.Cleanup(func() { repeatAfter, repeatJitter, repeatWindow, gatewayClient.Timeout = after, jitter, window, limit })
	ms := time.Millisecond
	repeatAfter, repeatJitter, repeatWindow, gatewayClient.Timeout = []time.Duration{10 * ms, 20 * ms, 40 * ms}, 5*ms, 400*ms, 800*ms
}

func TestARequestIsSentAgainOnlyWhileItMaySucceed(t *testing.T) {
	quick(t)
	for _, c := range []struct{ name, do, there, script, want, seen string }{
		{"read, three brief failures", "get", "x", "503 429 drop", "", "GET:503 GET:429 GET:503 GET:200"},
		{"read, no answer in time", "get", "x", "hang", "GET k", "GET:503"},
		{"read, four failures", "get", "x", "500 502 408 504 ok", "GET k", "GET:500 GET:502 GET:408 GET:504"},
		{"read, cut short", "get", "x", "cut", "", "GET:200 GET:200"},
		{"read, always cut short", "get", "x", "cut cut cut cut ok", "GET k", "GET:200 GET:200 GET:200 GET:200"},
		{"create, its read-back cut short", "create", "", "ok cut", "", "PUT:200 GET:200 GET:200"},
		{"read, forbidden", "get", "x", "403", "status 403", "GET:403"},
		{"create, not applied", "create", "", "503", "", "PUT:503 PUT:200 GET:200"},
		{"create, applied", "create", "", "lost", "", "PUT:503 PUT:412 GET:200"},
		{"create, applied, no answer in time", "create", "", "hang", "", "PUT:503 GET:200"},
		{"create, three brief failures", "create", "", "429 drop cut", "", "PUT:429 PUT:503 PUT:412 PUT:412 GET:200"},
		{"create, its answer cut short", "create", "", "cut", "", "PUT:200 PUT:412 GET:200"},
		{"create, last send applied", "create", "", "503 503 503 lost", "", "PUT:503 PUT:503 PUT:503 PUT:503 GET:200"},
		{"create, never applied", "create", "", "503 503 503 503", "create k", "PUT:503 PUT:503 PUT:503 PUT:503 GET:404"},
		{"create, the last read fails too", "create", "", "503 503 503 lost 503 ok", "create k", "PUT:503 PUT:503 PUT:503 PUT:503 GET:503"},
		{"create, the bytes are there already", "create", "new", "", "", "PUT:412 GET:200"},
		{"create, other bytes are there", "create", "bad", "", "differs", "PUT:412 GET:200"},
		{"create, forbidden", "create", "", "401", "status 401", "PUT:401"},
		{"update, not applied", "replace", "old", "503", "", "PUT:503 GET:200 PUT:200"},
		{"update, applied", "replace", "old", "drop", "", "PUT:503 GET:200"},
		{"update, three brief failures", "replace", "old", "429 ok 503 ok cut", "", "PUT:429 GET:200 PUT:503 GET:200 PUT:200 GET:200"},
		{"update, applied, no answer in time", "replace", "old", "hang", "", "PUT:503 GET:200"},
		{"update, lands after the read", "replace", "old", "late", "", "PUT:503 GET:200 PUT:412 GET:200"},
		{"update, last send applied", "replace", "old", "503 ok 503 ok 503 ok lost", "", "PUT:503 GET:200 PUT:503 GET:200 PUT:503 GET:200 PUT:503 GET:200"},
		{"update, the reads fail too", "replace", "old", "503 503 503 503 503 ok", "unknown", "PUT:503 GET:503 GET:503 GET:503 GET:503"},
		{"update, unchanged, but the read did not say so in time", "replace", "old", "503 slow", "unknown", "PUT:503 GET:200 GET:200"},
		{"update, a successor built on it", "replace", "old", "succeeded", "unknown", "PUT:503 GET:200 GET:200"},
		{"update, another writer first", "replace", "old", "other", "unknown", "PUT:503 GET:200 GET:200"},
		{"update, refused at once", "replace", "old", "412", "status 412", "PUT:412"},
	} {
		f := &flaky{script: strings.Fields(c.script)}
		if c.there != "" {
			f.put(c.there)
		}
		srv := httptest.NewServer(f)
		o, err := objects{base: srv.URL + "/"}, error(nil)
		switch c.do {
		case "get":
			_, _, err = o.get("k")
		case "create":
			err = o.create("k", []byte("new"), "text/plain")
		case "replace":
			err = o.replace("k", []byte("new"), `"1"`)
		}
		srv.Close()
		if seen := strings.Join(f.seen, " "); seen != c.seen || (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v after %s, want %q after %s", c.name, err, seen, c.want, c.seen)
		}
		if errors.Is(err, errUnsettled) != (c.want == "unknown") {
			t.Errorf("%s: %v", c.name, err)
		}
		if err == nil && c.do != "get" && f.body != "new" {
			t.Errorf("%s: succeeded with %q stored", c.name, f.body)
		}
		for i := 1; i < len(f.at); i++ {
			if f.at[i].Sub(f.at[0]) > repeatWindow && !strings.HasSuffix(c.name, "in time") {
				t.Errorf("%s: request %d started %s after the first", c.name, i+1, f.at[i].Sub(f.at[0]))
			}
		}
	}
}

// The gateway's own refusal is not sent again, and every send is charged, also when the store drops a reused connection
// (net/http would send a read again by itself): one that finds no room is not sent.
func TestARepeatIsChargedAndARefusalIsNotRepeated(t *testing.T) {
	quick(t)
	f := &flaky{script: []string{"503", "503", "503", "ok", "drop"}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	st := casState(t.TempDir())
	serveRun(t, st, u)
	for _, c := range []struct{ allowed, sent int64 }{{1, 1}, {4, 3}} { // the second run meets the two failures left
		f.seen = nil
		s := mustOpen(t, st.Dir, upload, 3*c.allowed, c.allowed, 8)
		o, err := (&runState{Dir: st.Dir, Bucket: st.Bucket, Prefix: st.Prefix, step: s.name}).objects()
		if err != nil {
			t.Fatal(err)
		}
		err = o.create("k", []byte("new"), "text/plain")
		b, w, r, cerr := s.close()
		if (err == nil) != (c.sent < c.allowed) || cerr != nil || w != c.sent || b != 3*c.sent || r != int64(len(f.seen)) {
			t.Errorf("%d allowed: %v, used %d %d %d, %v (%v)", c.allowed, err, b, w, r, f.seen, cerr)
		}
	}
}

// The waits are the ones stated, counted from a send's start, with a random part. The server sees arrivals, so 20 ms
// under and 200 ms over are allowed for the machine.
func TestRepeatsWait(t *testing.T) {
	quick(t)
	ms, answer := time.Millisecond, 390*time.Millisecond
	repeatAfter, repeatJitter, repeatWindow, gatewayClient.Timeout = []time.Duration{200 * ms, 400 * ms, 800 * ms}, 150*ms, 10*time.Second, 10*time.Second
	var wg sync.WaitGroup
	seconds := make([]time.Duration, 8) // each request's second wait
	for i := range seconds {
		wg.Go(func() {
			f := &flaky{script: []string{"503", "503", "503", "503"}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.ServeHTTP(w, r); time.Sleep(answer) }))
			defer srv.Close()
			_, _, _ = objects{base: srv.URL + "/"}.get("k")
			for n, after := range repeatAfter {
				if gap := f.at[n+1].Sub(f.at[n]); gap < after-20*ms || gap > max(after, answer)+repeatJitter+200*ms {
					t.Errorf("send %d started %s after the last, want %s plus up to %s", n+2, gap, after, repeatJitter)
				}
			}
			seconds[i] = f.at[2].Sub(f.at[1])
		})
	}
	wg.Wait()
	if spread := slices.Max(seconds) - slices.Min(seconds); spread < 30*ms {
		t.Errorf("8 requests waited alike, within %s", spread)
	}
}

func TestRepeatBoundsAreP4s(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "reference", "deployment-parameters.md"))
	if err != nil {
		t.Skip("the documentation is not beside this copy")
	}
	want := fmt.Sprintf("at most %d times: the next send starts %.1f, %.1f, then %.1f seconds after the last one started, plus up to %.1f seconds at random, and none starts more than %.0f seconds after the first; a request ends after %.0f seconds",
		len(repeatAfter)+1, repeatAfter[0].Seconds(), repeatAfter[1].Seconds(), repeatAfter[2].Seconds(), repeatJitter.Seconds(), repeatWindow.Seconds(), gatewayClient.Timeout.Seconds())
	if !strings.Contains(string(doc), want) {
		t.Errorf("P4 does not say %q", want)
	}
}
