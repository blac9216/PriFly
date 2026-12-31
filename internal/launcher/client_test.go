//go:build linux

package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const never = "0001-01-01T00:00:00Z"

var id = strings.Repeat("1a", 32)

// described is a part of what Docker Engine 29.10.2 says about a container.
func described(running bool, started, finished string) string {
	return fmt.Sprintf(`{"Id":%q,"Name":"/one","Image":"sha256:2b","State":{"Status":"x","Running":%t,"StartedAt":%q,"FinishedAt":%q,"ExitCode":3},`+
		`"Config":{"Labels":{"prifly.attempt":"a1"}},"HostConfig":{"PidsLimit":256},"Mounts":[{"Source":"/srv"}]}`, id, running, started, finished)
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// engine is a fake one: answer replies to every request.
type engine struct {
	*Client
	lock     sync.Mutex
	requests string
}

func (e *engine) sent() string {
	e.lock.Lock()
	defer e.lock.Unlock()
	return e.requests
}

func fake(t *testing.T, answer http.HandlerFunc) *engine {
	dir := must(os.MkdirTemp("", "l")) // t.TempDir can pass the 107 bytes a socket's path may have
	e := &engine{Client: must(New(filepath.Join(dir, "e"), Sockets{dir + "/seen/e", dir + "/h/s", dir + "/l/s"}))}
	e.limit = time.Second
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.lock.Lock()
		e.requests += fmt.Sprintf("%s %s\n", r.Method, r.URL)
		e.lock.Unlock()
		answer(w, r)
	}))
	server.Listener = must(net.Listen("unix", e.engine))
	server.Start()
	t.Cleanup(func() { server.Close(); os.RemoveAll(dir) })
	return e
}

func say(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) }
}

func TestInspect(t *testing.T) {
	const ten, eleven = "2026-12-27T10:00:00.5Z", "2026-12-27T11:00:00Z"
	for _, c := range []struct {
		running           bool
		started, finished string
		want              State
	}{
		{false, never, never, NeverStarted},
		{true, ten, never, Running},
		{false, ten, eleven, Ended},
		{false, ten, never, Ended},
		{true, eleven, ten, Running}, // started again after it ended
	} {
		e := fake(t, say(described(c.running, c.started, c.finished)))
		got, err := e.Inspect(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		times := got.Started.Format(time.RFC3339Nano) + got.Finished.Format(time.RFC3339Nano)
		if got.State != c.want || got.Code != 3 || times != c.started+c.finished || e.sent() != "GET /v1.52/containers/"+id+"/json\n" {
			t.Errorf("want %s, got %+v after %q", c.want, got, e.sent())
		}
		if got.ID != id || got.Name != "one" || got.Image != "sha256:2b" || got.Label("prifly.attempt") != "a1" || got.Label("x") != "" ||
			got.HostConfig["PidsLimit"] != 256.0 || len(got.Mounts) != 1 || got.Mounts[0]["Source"] != "/srv" {
			t.Errorf("got %+v", got)
		}
	}
}

func TestBadReplies(t *testing.T) {
	raw := func(start, more string) http.HandlerFunc { // more has no end. After 64 MiB, far over the limit, it only stays open
		return func(w http.ResponseWriter, _ *http.Request) {
			conn, _, _ := http.NewResponseController(w).Hijack()
			defer conn.Close()
			_, err := io.WriteString(conn, start)
			for n := 0; err == nil && more != "" && n < 64<<20; n += len(more) {
				_, err = io.WriteString(conn, more)
			}
			if err == nil && more != "" {
				io.Copy(io.Discard, conn)
			}
		}
	}
	good, many := described(false, never, never), strings.Repeat("a", 10000)
	without := func(part string) http.HandlerFunc { return say(strings.Replace(good, `"`+part+`"`, `"Other"`, 1)) }
	type reply struct {
		name   string
		answer http.HandlerFunc
		want   Outcome
		status int
	}
	replies := []reply{
		{"cut before the reply", raw("", ""), Unknown, 0},
		{"cut in the reply", raw("HTTP/1.1 20", ""), Unknown, 0},
		{"cut in the body", raw("HTTP/1.1 200 OK\r\nContent-Length: 9000\r\n\r\n"+good, ""), Unknown, 200},
		{"late", func(http.ResponseWriter, *http.Request) { time.Sleep(1500 * time.Millisecond) }, Unknown, 0},
		{"another success", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(202); io.WriteString(w, good) }, Unknown, 202},
		{"not JSON", say("x"), Unknown, 200},
		{"another container", say(strings.Replace(good, id, strings.Repeat("2b", 32), 1)), Unknown, 200},
		{"the start of the ID", say(strings.Replace(good, id, id[:12], 1)), Unknown, 200},
		{"endless first line", raw("HTTP/1.1 200 ", many), Unknown, 0},
		{"endless headers", raw("HTTP/1.1 200 OK\r\n", "a: "+many+"\r\n"), Unknown, 0},
		{"endless body", raw("HTTP/1.1 200 OK\r\n\r\n"+good, strings.ReplaceAll(many, "a", " ")), Unknown, 200},
	}
	for _, part := range []string{"Id", "Running", "StartedAt", "FinishedAt", "ExitCode", "Config", "HostConfig", "Mounts"} {
		replies = append(replies, reply{"no " + part, without(part), Unknown, 200})
	}
	for code, want := range map[int]Outcome{300: Refused, 303: Refused, 304: Refused, 404: Refused, 409: Refused, 499: Refused, 500: Unknown, 501: Unknown, 599: Unknown} {
		replies = append(replies, reply{fmt.Sprint(code), func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }, want, code})
	}
	for _, f := range replies {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			e := fake(t, f.answer)
			if f.name != "late" {
				e.limit = 20 * time.Second // these end by themselves
			}
			got, err := e.Inspect(context.Background(), id)
			failed, ok := err.(*Error)
			if !ok || failed.Outcome != f.want || failed.Status != f.status || failed.Call != "inspect" || failed.ID != id || got.ID != "" {
				t.Errorf("got %+v, %v", got, err)
			}
			if strings.Count(e.sent(), "\n") != 1 || errors.Is(err, os.ErrDeadlineExceeded) != (f.name == "late") {
				t.Errorf("%v after %q", err, e.sent())
			}
		})
	}
}

func TestRefusedBeforeAnyRequest(t *testing.T) {
	e := fake(t, say(described(false, never, never)))
	refused := func(why string, ctx context.Context, id string) {
		t.Helper()
		_, err := e.Inspect(ctx, id)
		if failed, ok := err.(*Error); !ok || failed.Outcome != Refused || failed.Status != 0 || !strings.Contains(err.Error(), why) || e.sent() != "" {
			t.Errorf("want %q, got %v after %q", why, err, e.sent())
		}
	}
	for _, inexact := range []string{"", "one", id[:12], id + "0", strings.ToUpper(id), id[:62] + "/x"} {
		refused("not an exact container ID", context.Background(), inexact)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	refused("canceled", cancelled, id)
	e.engine += "-none"
	refused("no such file", context.Background(), id)
	for _, s := range [][4]string{{"a", "/b", "/c", "/d"}, {"/a", "", "/c", "/d"}, {"/a", "/b", "", "/d"}, {"/a", "/b", "/c", ""}} {
		if _, err := New(s[0], Sockets{s[1], s[2], s[3]}); err == nil {
			t.Errorf("New took %q", s)
		}
	}
	if c := must(New("/a", Sockets{"/b", "/c", "/d"})); c.limit != 30*time.Second {
		t.Errorf("a call may take %v", c.limit)
	}
}

func TestCutWhileSending(t *testing.T) {
	e := fake(t, nil) // it stops reading at 1 MiB, and closes
	e.limit = 10 * time.Second
	if _, _, err := e.send(context.Background(), "inspect", "GET", "/"+strings.Repeat("a", 3<<20), nil, 200); err == nil || err.Outcome != Unknown || !strings.Contains(err.Error(), "write") {
		t.Errorf("got %v", err)
	}
}
