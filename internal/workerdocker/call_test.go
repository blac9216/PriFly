//go:build linux

package workerdocker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// An answer is one, whatever it says. No answer is something else, and "there is no such thing" is only what the engine says so.
func TestWhatAnAnswerMeans(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "e")
	l, err := net.Listen("unix", socket)
	must(t, err)
	var status int
	var text, said string
	asked := make(chan string, 1)
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, text := status, text // the next question changes them
		b, _ := io.ReadAll(r.Body)
		said = r.Method + string(b)
		if asked <- r.URL.RequestURI(); status == 0 || !r.Close || r.Header.Get("Content-Type") != "application/json" || r.Header["Accept-Encoding"] != nil {
			panic(http.ErrAbortHandler)
		}
		if text == "cut" {
			w.Header().Set("Content-Length", "9")
		}
		w.WriteHeader(status)
		io.WriteString(w, text)
	})}
	go s.Serve(l)
	defer s.Close()
	for _, c := range []struct {
		status int
		text   string
		id     string
		fails  bool
		gone   bool
	}{{200, `{"ID": "a"}`, "a", false, false}, {200, `{}`, "", true, false}, {200, `x`, "", true, false}, {404, `{"ID": "a"}`, "", true, true}, {300, `{"ID": "a"}`, "", true, false}, {0, "", "", true, false}} {
		status, text = c.status, c.text
		id, err := Engine{socket}.ID(ctx)
		if <-asked != "/v1.52/info?" || id != c.id || (err != nil) != c.fails || gone(err) != c.gone {
			t.Errorf("%+v: %q %v", c, id, err)
		}
	}
	for path, answer := range map[string]string{"/containers/json": `[{"Id": "c", "Names": ["/n"], "Labels": {"prifly.attempt": "a"}}]`, "/volumes": `{"Volumes": [{"Name": "c", "Labels": {"prifly.attempt": "a"}}]}`} {
		status, text = 200, answer
		for attempt, filter := range map[string]string{"a": `%22prifly.attempt%3Da%22`, "": `%22prifly.attempt%22`} {
			got, err := Engine{socket}.list(ctx, path, attempt)
			if want := "/v1.52" + path + "?all=1&filters=%7B%22label%22%3A%5B" + filter + "%5D%7D"; <-asked != want || err != nil || len(got) != 1 || got["c"] != "a" {
				t.Errorf("%v %v, want it asked for %s", got, err, want)
			}
		}
		text = answer[:20]
		if got, err := (Engine{socket}).list(ctx, path, "a"); <-asked == "" || err == nil {
			t.Error("half a list counts: ", got)
		}
	}
	text = `{"Volumes": [], "Warnings": ["a driver is away"]}`
	if got, err := (Engine{socket}).list(ctx, "/volumes", "a"); <-asked == "" || err == nil || !strings.Contains(err.Error(), "a driver is away") {
		t.Error("a list that isn't complete counts: ", got, err)
	}
	for _, c := range [][3]string{{"/containers/json", "null", "[]"}, {"/networks", "null", "[]"}, {"/volumes", `{"Warnings": null}`, `{"Volumes": [], "Warnings": null}`}, {"/volumes", `{"Volumes": null}`, `{"Volumes": []}`}} {
		for i, answer := range c[1:] {
			text = answer
			if got, err := (Engine{socket}).list(ctx, c[0], "a"); <-asked == "" || len(got) != 0 || (i == 0) != errors.Is(err, errNoList) || i == 1 && err != nil {
				t.Errorf("%s of %s: %v %v", answer, c[0], got, err)
			}
		}
	}
	if status, text = 200, "cut"; (Engine{socket}).call(ctx, "DELETE", "/x", nil, nil, nil) == nil || <-asked == "" || said != "DELETE" {
		t.Error("an answer that is cut off counts: ", said)
	}
	if status, text = 304, ""; (Engine{socket}).call(ctx, "POST", "/containers/x/start", nil, []byte("b"), nil) != nil || said != "POSTb" {
		t.Error("one that is started already: ", said)
	}
}

// A call arrives as it was meant, and an answer that is cut off is none, also if nobody reads it.
func TestWhatIsSent(t *testing.T) {
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "e"))
	must(t, err)
	defer l.Close()
	asked := make(chan string, 1)
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked <- fmt.Sprint(r.Method, r.Header["Content-Type"], r.Header["Accept-Encoding"], r.Close, string(b))
		w.Header().Set("Content-Length", "9")
	}))
	err = Engine{l.Addr().String()}.call(ctx, "POST", "/x", nil, []byte("{}"), nil)
	if got := <-asked; got != "POST[application/json] [] true{}" || err == nil {
		t.Error(got, err)
	}
}

// An engine that takes a call and never answers holds nobody for ever.
func TestAnEngineThatIsSilent(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "e")
	l, err := net.Listen("unix", socket)
	must(t, err)
	defer l.Close()
	defer func(was time.Duration) { timeout = was }(timeout)
	timeout = 50 * time.Millisecond
	ctx, end := context.WithTimeout(ctx, 10*time.Second)
	defer end()
	if _, err := (Engine{socket}).ID(ctx); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || gone(err) {
		t.Error(err, ctx.Err())
	}
}
