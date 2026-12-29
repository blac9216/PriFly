package r2transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// world is a storage behind a transport, with what arrived there.
type world struct {
	sync.Mutex
	came    []*http.Request
	bodies  []string
	charged []string
	records []Record
	ended   []Record // what the accounting was told
	full    error    // the accounting refuses
	answer  http.HandlerFunc
	*Transport
}

var storageKey = Key{ID: Hide("R2ID"), Secret: Hide("R2SECRET"), Token: Hide("R2TOKEN")}

func newWorld(t *testing.T) *world {
	w := &world{answer: func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"e-1"`)
		io.WriteString(w, "stored")
	}}
	back := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Lock()
		w.came, w.bodies = append(w.came, r), append(w.bodies, string(b))
		answer := w.answer
		w.Unlock()
		answer(rw, r)
	}))
	t.Cleanup(back.Close)
	at, _ := url.Parse(back.URL + "/base/")
	w.Transport = New(Transport{Storage: at, Bucket: "b", Region: "auto", Key: storageKey,
		Clients: map[string]Client{"litestream": {Hide("LSECRET"), "db/1/"}, "factory": {Prefix: "a/"}, "nothing": {Hide("NSECRET"), ""}},
		Charge: func(client string, r Request) (func(Record), error) {
			w.Lock()
			defer w.Unlock()
			w.charged = append(w.charged, fmt.Sprint(client, " ", r.Method, " ", len(r.Body)))
			return func(r Record) { w.Lock(); w.ended = append(w.ended, r); w.Unlock() }, w.full
		},
		Done: func(r Record) { w.Lock(); w.records = append(w.records, r); w.Unlock() }}, &http.Transport{})
	return w
}

func (w *world) send(t *testing.T, client string, r Request) (int, string, http.Header, error) {
	resp, err := w.Send(t.Context(), client, r)
	w.Lock() // comes after the storage's use of w, also when its connection broke, which shows the race detector no order
	w.Unlock()
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header, err
}

func TestARequestArrivesAsItWasMeant(t *testing.T) {
	for name, c := range map[string]struct {
		Request
		status      int // of the answer, if it isn't the usual one
		path, query string
	}{
		"get":         {Request{Method: "GET", Key: "a/x é+"}, 0, "/base/b/a/x%20%C3%A9%2B", ""},
		"range":       {Request{Method: "GET", Key: "a/x", Query: query("x-id=GetObject"), Header: headers("Range", "bytes=2-3")}, 206, "/base/b/a/x", "x-id=GetObject"},
		"list":        {Request{Method: "GET", Query: query("prefix=a/1&list-type=2&continuation-token=a%2Fb%2B%3D&max-keys=5")}, 0, "/base/b", "continuation-token=a%2Fb%2B%3D&list-type=2&max-keys=5&prefix=a%2F1"},
		"put":         {Request{Method: "PUT", Key: "a/x", Body: []byte("body"), Header: headers("If-None-Match", "*", "Content-Type", "x/y", "X-Amz-Meta-Litestream-Timestamp", "7")}, 0, "/base/b/a/x", ""},
		"put nothing": {Request{Method: "PUT", Key: "a/x", Header: headers("If-Match", `"W/odd-1"`)}, 412, "/base/b/a/x", ""},
		"no redirect": {Request{Method: "GET", Key: "a/x"}, 302, "/base/b/a/x", ""},
	} {
		w := newWorld(t)
		w.answer = func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("ETag", `"e-1"`)
			rw.Header().Set("Content-Encoding", "gzip") // and yet it is passed on as it came
			rw.Header().Set("Location", "/elsewhere")
			if c.status != 0 {
				rw.WriteHeader(c.status)
			}
			io.WriteString(rw, "stored")
		}
		status, got, header, err := w.send(t, "factory", c.Request)
		if err != nil || status != max(c.status, 200) && c.status != status || got != "stored" || header.Get("ETag") != `"e-1"` {
			t.Fatalf("%s: %d %q %v, %v", name, status, got, header, err)
		}
		r, body := w.came[0], string(c.Body)
		if len(w.came) != 1 || r.Method != c.Method || r.URL.EscapedPath() != c.path || r.URL.RawQuery != c.query || w.bodies[0] != body || r.ContentLength != int64(len(body)) {
			t.Errorf("%s arrived %d times: %s %s, %q", name, len(w.came), r.Method, r.URL, w.bodies)
		}
		signed := "host"
		for _, h := range []string{"Content-Type", "If-Match", "If-None-Match", "Range", "X-Amz-Content-Sha256", "X-Amz-Date", "X-Amz-Meta-Litestream-Timestamp", "X-Amz-Security-Token"} {
			if strings.HasPrefix(h, "C") && r.Header.Get(h) != "" {
				signed = strings.ToLower(h) + ";" + signed
			} else if r.Header.Get(h) != "" {
				signed += ";" + strings.ToLower(h)
			}
			if v := c.Header.Get(h); v != "" && r.Header.Get(h) != v {
				t.Errorf("%s: %s arrived as %q", name, h, r.Header.Get(h))
			}
		}
		if at, err := time.Parse(stamp, r.Header.Get("X-Amz-Date")); err != nil || time.Since(at).Abs() > time.Minute {
			t.Errorf("%s is signed for %v, %v", name, at, err)
		}
		want := signature(r.Method, c.path, c.query, strings.Split(signed, ";"), headerOf(r, r.Host), hexSum(c.Body), r.Header.Get("X-Amz-Date"), "auto", Hide("R2SECRET"))
		if got := r.Header.Get("Authorization"); !strings.HasSuffix(got, "SignedHeaders="+signed+", Signature="+want) || r.Header.Get("X-Amz-Content-Sha256") != hexSum(c.Body) || r.Header.Get("X-Amz-Security-Token") != "R2TOKEN" {
			t.Errorf("%s is signed wrongly: %v", name, r.Header)
		}
		if want := fmt.Sprintf("factory %s %d", c.Method, len(body)); len(w.charged) != 1 || w.charged[0] != want {
			t.Errorf("%s: charged %v", name, w.charged)
		}
	}
}

func TestARefusalIsNotSent(t *testing.T) {
	w := newWorld(t)
	if _, _, _, err := w.send(t, "factory", Request{Method: "DELETE", Key: "a/x"}); !errors.Is(err, ErrNotAllowed) || len(w.charged) != 0 {
		t.Errorf("not allowed: %v, charged %v", err, w.charged)
	}
	w.full = errors.New("no room")
	if _, _, _, err := w.send(t, "factory", Request{Method: "PUT", Key: "a/x"}); !errors.Is(err, w.full) || len(w.came) != 0 || len(w.records) != 0 {
		t.Errorf("without room: %v, recorded %v", err, w.records)
	}
	w.full, w.charged = nil, nil
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.Send(gone, "factory", Request{Method: "PUT", Key: "a/x"}); !errors.Is(err, context.Canceled) || errors.Is(err, ErrNoAnswer) || len(w.charged)+len(w.records) != 0 {
		t.Errorf("for a caller who has left: %v, charged %v", err, w.charged)
	}
	// None of these writes keeps a place.
	var open []*http.Response // the answers that aren't read
	for i, method := range []string{"PUT", "PUT", "PUT", "GET", "HEAD", "PUT"} {
		if i == 5 {
			open[0].Body.Close() // so that there is a place again
		}
		resp, err := w.Send(t.Context(), "factory", Request{Method: method, Key: "a/x"})
		if open = append(open, resp); errors.Is(err, ErrNoPlace) != (i == 2) || (err == nil) != (i != 2) || len(w.charged) != []int{1, 2, 2, 3, 4, 5}[i] {
			t.Fatalf("request %d: %v, charged %v", i, err, w.charged)
		}
	}
}

func TestNothingIsSentAgainByItself(t *testing.T) {
	for _, r := range []Request{{Method: "GET", Key: "a/x"}, {Method: "PUT", Key: "a/x"}} {
		w := newWorld(t)
		w.send(t, "factory", r) // so that the connection is used again
		w.answer = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
		if _, _, _, err := w.send(t, "factory", r); err == nil || len(w.came) != 2 {
			t.Errorf("%s: %v, %d arrived", r.Method, err, len(w.came))
		}
	}
}

func TestEachRequestIsRecordedOnce(t *testing.T) {
	w := newWorld(t)
	w.answer = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"e-1"`)
		w.Header().Set("X-Amz-Request-Id", "i-1")
		if r.Method == "PUT" {
			w.WriteHeader(412)
		}
		io.WriteString(w, "<Code>PreconditionFailed</Code><K>R2ID</K>")
	}
	w.send(t, "factory", Request{Method: "PUT", Key: "a/x", Body: []byte("abc")})
	w.send(t, "factory", Request{Method: "GET", Key: "a/y"})
	for i, want := range []Record{{Method: "PUT", Key: "a/x", Sent: 3, Status: 412, Code: "PreconditionFailed"}, {Method: "GET", Key: "a/y", Status: 200}} {
		want.Client, want.Received, want.ETag, want.ID = "factory", 42, `"e-1"`, "i-1"
		if want.Took = w.records[i].Took; w.records[i] != want || len(w.records) != 2 || want.Took <= 0 || !slices.Equal(w.ended, w.records) {
			t.Errorf("recorded %+v", w.records)
		}
	}
	if said := fmt.Sprintf("%+v", w.records); strings.Contains(said, "R2") {
		t.Errorf("a secret in %s", said)
	}
}

func TestAPanicTakesNoPlace(t *testing.T) {
	for name, sent := range map[string]int{"in the accounting": 0, "after it": 0, "in the connection": 1, "in the connection and Done": 1, "in Done": 1, "in reading the answer": 1} {
		w := newWorld(t)
		charge, done, over, at := w.Charge, w.Done, w.http.Transport, w.Storage
		if name == "after it" {
			w.Storage = nil
		} else if sent == 0 {
			w.Charge = func(string, Request) (func(Record), error) { panic("x") }
		}
		if strings.HasSuffix(name, "Done") {
			w.Done = func(r Record) { done(r); panic("y") }
		}
		w.http.Transport = wire(func(*http.Request) (*http.Response, error) {
			if name == "in reading the answer" {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(broken{})}, nil
			}
			if name == "in Done" {
				return nil, io.ErrUnexpectedEOF
			}
			panic("x")
		})
		func() {
			defer func() { // only of who reads: it closes the answer, as it has to
				if p := recover(); (p != nil) != (name == "in reading the answer") {
					t.Errorf("%s: %v", name, p)
				}
			}()
			if _, _, _, err := w.send(t, "factory", Request{Method: "PUT", Key: "a/x"}); err == nil || errors.Is(err, ErrNoAnswer) != (sent == 1) {
				t.Errorf("%s: %v", name, err)
			}
		}()
		if len(w.records) != sent || sent == 1 && w.records[0].Err == nil || len(w.sending) != 0 {
			t.Errorf("%s: recorded %+v, %d places taken", name, w.records, len(w.sending))
		}
		if told := len(w.ended); told != max(sent, strings.Count(name, "after it")) || told == 1 && w.ended[0].Err == nil {
			t.Errorf("%s: the accounting was told %+v", name, w.ended)
		}
		w.Charge, w.Done, w.http.Transport, w.Storage = charge, done, over, at
		if _, _, _, err := w.send(t, "factory", Request{Method: "PUT", Key: "a/x"}); err != nil {
			t.Errorf("%s: the next write: %v", name, err)
		}
	}
}

type broken struct{}

func (broken) Read([]byte) (int, error) { panic("x") }

func TestAnAnswerThatDoesNotCome(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"cut short": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "10")
			io.WriteString(w, "half")
		},
		"of a length over the limit": func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Length", fmt.Sprint(Largest+1)) },
		"none":                       func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		for _, method := range []string{"GET", "PUT"} {
			w := newWorld(t)
			w.answer = answer
			_, _, _, err := w.send(t, "factory", Request{Method: method, Key: "a/x"})
			if err == nil || errors.Is(err, ErrNoAnswer) == (name == "cut short") || strings.Contains(err.Error(), "R2") || len(w.records) != 1 || w.records[0].Err == nil || strings.HasPrefix(name, "of a") != strings.Contains(err.Error(), "limit") || (name == "none") != (w.records[0].Status == 0) {
				t.Errorf("%s %s: %v, recorded %+v", method, name, err, w.records)
			}
			w.answer = func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "not read") }
			if resp, err := w.Send(t.Context(), "factory", Request{Method: method, Key: "a/x"}); err != nil || resp.Body.Close() != nil || len(w.records) != 2 || w.records[1].Err == nil {
				t.Errorf("%s, not read: %v, recorded %+v", method, err, w.records)
			}
		}
	}
}

// slow gives a byte every 40 s, as long as its request goes on.
type slow struct{ ctx context.Context }

func (s slow) Read(p []byte) (int, error) {
	ctx, cancel := context.WithTimeout(s.ctx, 40*time.Second)
	defer cancel()
	<-ctx.Done()
	return copy(p, "x"), s.ctx.Err()
}

func TestASlowAnswerIsAwaitedUnlessTheCallerLeaves(t *testing.T) {
	w := newWorld(t)
	w.http.Transport = wire(func(r *http.Request) (*http.Response, error) {
		_, err := slow{r.Context()}.Read([]byte{0})
		return &http.Response{StatusCode: 200, ContentLength: Largest, Body: io.NopCloser(slow{r.Context()})}, err // as long as it may be
	})
	synctest.Test(t, func(t *testing.T) {
		if resp, err := w.Send(t.Context(), "factory", Request{Method: "GET", Key: "a/x"}); err != nil {
			t.Error(err)
		} else if _, err := resp.Body.Read([]byte{0}); err != nil {
			t.Errorf("40 s after its head: %v", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if _, err := w.Send(ctx, "factory", Request{Method: "PUT", Key: "a/x"}); !errors.Is(err, context.DeadlineExceeded) || len(w.records) != 1 || w.records[0].Took != 10*time.Second {
			t.Errorf("for a caller who leaves after 10 s: %v, recorded %+v", err, w.records)
		}
	})
}

type wire func(*http.Request) (*http.Response, error)

func (f wire) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
