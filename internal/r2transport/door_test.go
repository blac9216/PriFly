package r2transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T) (*world, *httptest.Server) {
	w := newWorld(t)
	front := httptest.NewServer(w.Transport)
	t.Cleanup(front.Close)
	return w, front
}

// ask sends a request as Litestream does. change, if any, works on the signed request.
func ask(front *httptest.Server, method, target, body string, header http.Header, change func(*http.Request)) (int, string, http.Header, error) {
	r, _ := http.NewRequest(method, front.URL+target, strings.NewReader(body))
	for h := range header {
		r.Header.Set(h, header.Get(h))
	}
	raw := r.URL.RawQuery
	r.URL.RawQuery = canonicalQuery(r.URL.Query())
	sign(r, hexSum([]byte(body)), Key{ID: Hide("litestream"), Secret: Hide("LSECRET")}, "auto", time.Now())
	r.URL.RawQuery = raw
	if change != nil {
		change(r)
	}
	resp, err := (&http.Transport{DisableCompression: true, DisableKeepAlives: true}).RoundTrip(r)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header, err
}

// direct asks without a connection in between, and gives the answer's status.
func direct(ctx context.Context, door http.Handler, method string, change func(*http.Request)) int {
	r := httptest.NewRequestWithContext(ctx, method, "http://door/b/db/1/a", nil)
	sign(r, hexSum(nil), Key{ID: Hide("litestream"), Secret: Hide("LSECRET")}, "auto", time.Now())
	change(r)
	got := httptest.NewRecorder()
	door.ServeHTTP(got, r)
	return got.Code
}

func TestTheDoorPassesARequestAndItsAnswerOn(t *testing.T) {
	given := []string{"Accept-Ranges", "Cache-Control", "Content-Encoding", "Content-Range", "Date", "ETag", "Last-Modified", "Retry-After", "X-Amz-Meta-Litestream-Timestamp", "X-Amz-Request-Id"}
	kinds := map[int]string{412: "x/y"} // the storage names it with this status only
	list := "/b?list-type=2&prefix=db%2F1%2F0000&continuation-token=a%2Fb%2B%3D"
	for name, c := range map[string]struct {
		method, target, body string
		header               http.Header
		status               int
		path, query, got     string
	}{
		"get":         {"GET", "/b/db/1/a%20b", "", nil, 200, "/base/b/db/1/a%20b", "", "stored"},
		"range":       {"GET", "/b/db/1/a?x-id=GetObject", "", headers("Range", "bytes=2-3"), 206, "/base/b/db/1/a", "x-id=GetObject", "stored"},
		"head":        {"HEAD", "/b/db/1/a", "", nil, 200, "/base/b/db/1/a", "", ""},
		"list":        {"GET", list, "", nil, 200, "/base/b", "continuation-token=a%2Fb%2B%3D&list-type=2&prefix=db%2F1%2F0000", "stored"},
		"put":         {"PUT", "/b/db/1/a", "body", headers("If-None-Match", "*", "X-Amz-Meta-Litestream-Timestamp", "7"), 200, "/base/b/db/1/a", "", "stored"},
		"put refused": {"PUT", "/b/db/1/a", "", headers("If-Match", `"W/odd-1"`), 412, "/base/b/db/1/a", "", "stored"},
	} {
		w, front := open(t)
		w.answer = func(rw http.ResponseWriter, _ *http.Request) {
			for _, h := range append([]string{"Location", "Set-Cookie"}, given...) {
				rw.Header().Set(h, "h-1")
			}
			rw.Header().Set("Content-Type", kinds[c.status])
			rw.Header().Set("Content-Length", "6")
			rw.WriteHeader(c.status)
			io.WriteString(rw, "stored")
		}
		status, got, header, err := ask(front, c.method, c.target, c.body, c.header, nil)
		front.Close() // waits until the answer is recorded
		if err != nil || status != c.status || got != c.got || header.Get("Content-Length") != "6" || header.Get("Location")+header.Get("Set-Cookie") != "" || header.Get("Content-Type") != kinds[c.status] {
			t.Fatalf("%s: %d %q %v, %v", name, status, got, header, err)
		}
		for _, h := range given {
			if header.Get(h) != "h-1" {
				t.Errorf("%s: %s came as %q", name, h, header.Get(h))
			}
		}
		r := w.came[0]
		if len(w.came) != 1 || r.Method != c.method || r.URL.EscapedPath() != c.path || r.URL.RawQuery != c.query || w.bodies[0] != c.body || !strings.Contains(r.Header.Get("Authorization"), "Credential=R2ID/") {
			t.Errorf("%s arrived %d times: %s %s, %q, %v", name, len(w.came), r.Method, r.URL, w.bodies, r.Header)
		}
		for h := range c.header {
			if r.Header.Get(h) != c.header.Get(h) {
				t.Errorf("%s: %s arrived as %q", name, h, r.Header.Get(h))
			}
		}
		if len(w.records) != 1 || w.records[0].Client != "litestream" || w.records[0].Err != nil {
			t.Errorf("%s: recorded %+v", name, w.records)
		}
	}
}

func TestTheDoorRefusesUnsent(t *testing.T) {
	w, front := open(t)
	set := func(h, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Set(h, v) } }
	as := func(k Key) func(*http.Request) {
		return func(r *http.Request) { r.Header.Del("Authorization"); sign(r, hexSum(nil), k, "auto", time.Now()) }
	}
	for name, c := range map[string]struct {
		method, target, body string
		change               func(*http.Request)
	}{
		"another prefix":      {"GET", "/b/db/2/a", "", nil},
		"up and out, encoded": {"GET", "/b/db/1/%2e%2e/2/a", "", nil},
		"another bucket":      {"GET", "/c?list-type=2&prefix=db/1/", "", nil},
		"list another prefix": {"GET", "/b?list-type=2&prefix=db/", "", nil},
		"a query that hides":  {"GET", "/b/db/1/a?x;versionId=1", "", nil},
		"a query with a tag":  {"GET", "/b/db/1/a?%3Cx%3E", "", nil},
		"a read with a body":  {"GET", "/b/db/1/a", "x", nil},
		"an unknown length":   {"PUT", "/b/db/1/a", "x", func(r *http.Request) { r.ContentLength = -1 }},
		"other bytes":         {"PUT", "/b/db/1/a", "x", func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("y")) }},
		"an unsigned body":    {"PUT", "/b/db/1/a", "x", set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")},
		"a condition added":   {"PUT", "/b/db/1/a", "x", set("If-Match", "z")},
		"no signature":        {"GET", "/b/db/1/a", "", func(r *http.Request) { r.Header.Del("Authorization") }},
		"a wrong secret":      {"GET", "/b/db/1/a", "", as(Key{ID: Hide("litestream"), Secret: Hide("x")})},
		"the storage's key":   {"GET", "/b/db/1/a", "", as(Key{ID: Hide("R2ID"), Secret: Hide("R2SECRET")})},
	} {
		status, got, _, err := ask(front, c.method, c.target, c.body, nil, c.change)
		if err != nil || status != 403 && status != 400 || strings.Contains(got, "SECRET") || strings.Contains(got, "<x>") {
			t.Errorf("%s: %d %q, %v", name, status, got, err)
		}
	}
	if status := direct(t.Context(), w, "PUT", func(r *http.Request) { r.ContentLength = Largest + 1 }); status != 403 {
		t.Errorf("a length over the limit: %d", status)
	}
	if len(w.came) != 0 || len(w.charged) != 0 {
		t.Errorf("%d arrived, charged %v", len(w.came), w.charged)
	}
	w.full = errors.New("no room")
	if status := direct(t.Context(), w, "PUT", func(r *http.Request) { r.ContentLength = Largest }); status != 503 || len(w.came) != 0 {
		t.Errorf("of the largest length, without room: %d, %d arrived", status, len(w.came))
	}
}

func TestLitestreamAndFactoryShareTheTwoPlaces(t *testing.T) {
	w, front := open(t)
	one, _ := w.Place(t.Context())
	two, _ := w.Place(t.Context())
	var done sync.WaitGroup
	for i := range 3 {
		done.Go(func() {
			if status, _, _, err := ask(front, "PUT", fmt.Sprint("/b/db/1/", i), "x", nil, nil); err != nil || status != 200 {
				t.Error(status, err)
			}
		})
	}
	for _, method := range []string{"GET", "HEAD"} {
		if status, _, _, err := ask(front, method, "/b/db/1/a", "", nil, nil); status != 200 || err != nil {
			t.Errorf("a %s waited: %d, %v", method, status, err)
		}
	}
	time.Sleep(50 * time.Millisecond)
	w.Lock()
	if len(w.came) != 2 {
		t.Errorf("%d arrived while both places were taken", len(w.came))
	}
	w.Unlock()
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for _, method := range []string{"GET", "PUT"} { // of a client who has left
		if status := direct(gone, w, method, func(*http.Request) {}); status != 503 {
			t.Errorf("%s without a client: %d", method, status)
		}
	}
	one()
	two()
	done.Wait()
	front.Close()
	if len(w.came) != 5 || len(w.free) != 0 {
		t.Errorf("%d arrived, %d places taken", len(w.came), len(w.free))
	}
}

// deaf is a client that takes no answer.
type deaf struct{ http.ResponseWriter }

func (deaf) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestABrokenAnswerDoesNotLookWhole(t *testing.T) {
	w, front := open(t)
	w.answer = func(w http.ResponseWriter, _ *http.Request) { // of unknown length
		io.WriteString(w, "half")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	if status, got, _, err := ask(front, "GET", "/b/db/1/a", "", nil, nil); err == nil {
		t.Errorf("%d %q", status, got)
	}
	w.Lock()
	w.answer = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	w.Unlock()
	if status, _, _, err := ask(front, "GET", "/b/db/1/a", "", nil, nil); status != 503 || err != nil {
		t.Errorf("no answer: %d, %v", status, err)
	}
	w = newWorld(t)
	w.answer = func(w http.ResponseWriter, _ *http.Request) { w.Write(make([]byte, 1<<20)) }
	func() {
		defer func() { recover() }() // the door's own panic
		deafly := func(to http.ResponseWriter, r *http.Request) { w.ServeHTTP(deaf{to}, r) }
		direct(t.Context(), http.HandlerFunc(deafly), "PUT", func(*http.Request) {})
	}()
	if len(w.records) != 1 || w.records[0].Err == nil || len(w.free)+len(w.sending) != 0 {
		t.Errorf("a client that left during its answer: recorded %+v, %d places taken", w.records, len(w.free)+len(w.sending))
	}
}
