//go:build linux

package launcher

import (
	"context"
	"io"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNoMountReachesAControlSocket(t *testing.T) {
	e := fake(t, creating(created, describe(made())))
	dir := strings.TrimSuffix(e.engine, "/e")
	for _, path := range []string{"/h", "/w", "/seen", "/y"} {
		must(0, os.Mkdir(dir+path, 0o700))
	}
	must(0, os.WriteFile(dir+"/h/s", nil, 0o600)) // the other two do not exist here
	for link, target := range map[string]string{"/w/up": dir, "/w/s": dir + "/h/s", "/w/seen": dir + "/seen", "/w/y": dir + "/y", "/y/h": dir + "/h", "/w/hidden": "/hidden/s", "/w/loop": "loop"} {
		must(0, os.Symlink(target, dir+link))
	}
	why := "would give the attempt the socket"
	refused := func(source string) {
		t.Helper()
		spec := good
		spec.Mounts = []Mount{good.Mounts[0], {source, "/x", true}}
		_, err := e.Create(context.Background(), spec)
		if failed, ok := err.(*Error); !ok || failed.Outcome != Refused || !strings.Contains(err.Error(), why) || e.sent() != "" {
			t.Errorf("%s: got %v after %q", source, err, e.sent())
		}
	}
	for _, source := range []string{"/seen/e", "/h/s", "/l/s", "/seen", "/h", "/l", "", "/w/../h/s", "/x/../l", "/x/../w/up/h", "/w/up/h/s", "/w/up", "/w/s", "/w/up/../s", "/w/seen", "/w/seen/e"} {
		refused(dir + source)
	}
	refused("/")
	e.seen = Sockets{"/none/e", dir + "/w/up/h/s", "/none/l"} // a socket that is itself given through a link
	refused(dir + "/h")
	refused(dir + "/w")
	e.seen = Sockets{"/none/e", dir + "/w/y/h/s", "/none/l"} // only the written forms show this one
	refused(dir + "/w/y")
	why = "is not known"
	e.seen = Sockets{"/none/e", dir + "/w/hidden", "/none/l"}
	refused(dir + "/y")
	e.seen = Sockets{dir + "/seen/e", dir + "/h/s", dir + "/l/s"}
	for _, source := range []string{"/w/hidden", "/w/hidden/x", "/w/up/w/hidden", "/w/loop", "/w/loop/x", "/h/s/x"} {
		refused(dir + source)
	}
	if err := e.guard([]Mount{{e.engine, "/x", true}, {dir + "/w", "/y", false}, {dir + "/h/s2", "/z", false}, {dir + "/see", "/v", false}}); err != nil {
		t.Errorf("a path beside the sockets: %v", err)
	}
}

func TestList(t *testing.T) {
	ids := map[string]string{} // what the engine says of each container, by its path
	listed := []string{}
	for i, c := range []string{described(false, never, never), "", described(true, "2026-12-27T10:00:00Z", never), described(false, "2026-12-27T10:00:00Z", "2026-12-27T11:00:00Z")} {
		one := strings.Repeat(string(rune('a'+i)), 64)
		ids["/v1.52/containers/"+one+"/json"] = strings.Replace(c, id, one, 1)
		listed = append(listed, `{"Id":"`+one+`"}`)
	}
	// the second one was removed, or can't be read
	missing := status(404, "")
	answer := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1.52/containers/json" {
			io.WriteString(w, "["+strings.Join(listed, ",")+"]")
		} else if c := ids[r.URL.Path]; c != "" {
			io.WriteString(w, c)
		} else {
			missing(w, r)
		}
	}
	e := fake(t, answer)
	all, err := e.List(context.Background())
	if err != nil || len(all) != 3 || all[0].State != NeverStarted || all[1].State != Running || all[2].State != Ended || all[2].Label(AttemptLabel) != "a1" || all[2].Finished.Hour() != 11 ||
		!strings.HasPrefix(e.sent(), "GET /v1.52/containers/json?all=1&filters=%7B%22label%22%3A%5B%22prifly.attempt%22%5D%7D\n") {
		t.Errorf("got %+v, %v after %s", all, err, e.sent())
	}
	for i, bad := range []http.HandlerFunc{status(500, ""), status(409, ""), say("{}"), func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }} {
		missing = bad
		if all, err := fake(t, answer).List(context.Background()); err == nil || all != nil {
			t.Errorf("a container that can't be read, %d: got %+v, %v", i, all, err)
		}
	}
	for _, body := range []string{"{}", "null", "["} {
		if _, err := fake(t, say(body)).List(context.Background()); err == nil || err.(*Error).Outcome != Unknown {
			t.Errorf("%s: got %v", body, err)
		}
	}
}

func TestAttachOutlivesItsCall(t *testing.T) {
	long := strings.Repeat("x", replyLimit)
	e := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "tcp" || r.Header.Get("Connection") != "Upgrade" {
			return
		}
		conn, _, _ := http.NewResponseController(w).Hijack()
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\nfirst ")
		time.Sleep(1200 * time.Millisecond) // past the limit of a call
		io.WriteString(conn, long+" last")
	})
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := e.Attach(ctx, id)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(stream); string(got) != "first "+long+" last" || err != nil {
		t.Errorf("got %d bytes, %v", len(got), err)
	}
	if first, second := stream.Close(), stream.Close(); first != nil || second == nil {
		t.Errorf("closed with %v, then %v", first, second)
	}
	if e.sent() != "POST /v1.52/containers/"+id+"/attach?stream=1&stdout=1&stderr=1\n" { // no stdin
		t.Errorf("sent %s", e.sent())
	}
	if _, ok := stream.(io.Writer); ok || slices.ContainsFunc(reflect.VisibleFields(reflect.TypeOf(stream)), reflect.StructField.IsExported) {
		t.Error("a caller can write, or reach what is behind the output")
	}
}

// The caller gives up just as the reply comes. Either is right, but never a success without output.
func TestAttachAsItsCallEnds(t *testing.T) {
	for range 200 {
		ctx, cancel := context.WithCancel(context.Background())
		e := fake(t, func(w http.ResponseWriter, _ *http.Request) {
			conn, _, _ := http.NewResponseController(w).Hijack()
			io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			cancel()
			conn.Close()
		})
		if stream, err := e.Attach(ctx, id); (stream == nil) == (err == nil) || err != nil && err.(*Error).Outcome != Unknown {
			t.Fatalf("got %v, %v", stream, err)
		}
	}
}

func TestStartAndAttach(t *testing.T) {
	calls := map[string]func(*engine, string) error{
		"attach": func(e *engine, id string) error { _, err := e.Attach(context.Background(), id); return err },
		"start":  func(e *engine, id string) error { return e.Start(context.Background(), id) },
		"list":   func(e *engine, _ string) error { _, err := e.List(context.Background()); return err },
	}
	e := fake(t, status(204, ""))
	if err := e.Start(context.Background(), id); err != nil || e.sent() != "POST /v1.52/containers/"+id+"/start\n" {
		t.Errorf("got %v after %s", err, e.sent())
	}
	cut := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) } // closes the connection
	late := func(http.ResponseWriter, *http.Request) { time.Sleep(1500 * time.Millisecond) }
	for name, call := range calls {
		for _, inexact := range []string{"one", id[:12]} {
			e := fake(t, status(204, ""))
			if err := call(e, inexact); name != "list" && (err == nil || err.(*Error).Outcome != Refused || err.(*Error).Call != name || e.sent() != "") {
				t.Errorf("%s %s: got %v after %q", name, inexact, err, e.sent())
			}
		}
		for _, c := range []struct {
			answer http.HandlerFunc
			want   Outcome
		}{{cut, Unknown}, {late, Unknown}, {status(202, ""), Unknown}, {status(500, ""), Unknown}, {status(304, ""), Refused}, {status(404, ""), Refused}} {
			e := fake(t, c.answer)
			failed, ok := call(e, id).(*Error)
			if !ok || failed.Outcome != c.want || failed.Call != name || (failed.ID == id) == (name == "list") || strings.Count(e.sent(), "\n") != 1 {
				t.Errorf("%s: want %s, got %v after %q", name, c.want, failed, e.sent())
			}
		}
	}
}
