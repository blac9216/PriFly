//go:build linux

package workerdocker

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// doors is a stand-in for the engine, and Doors that saves with keep.
func doors(t *testing.T, keep *Keeper) (*Doors, *engine) {
	t.Helper()
	e := &engine{images: map[string]string{img: img}}
	given, err := os.MkdirTemp("", "g") // short, because the path of a socket has at most 107 bytes
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(given) })
	return &Doors{Engine: listen(t, e), Keep: keep, Given: given}, e
}

// mine opens the door of attempt n for the user of this test.
func (s *Doors) mine(t *testing.T, n int) *Door {
	t.Helper()
	d := limited()
	d.Attempt, d.User, d.engine, d.keep, d.id = att(n), uint32(os.Getuid()), s.Engine, s.Keep, "engine-1"
	must(t, os.MkdirAll(filepath.Join(s.Given, d.Attempt), 0o755))
	must(t, s.begin(d))
	return d
}

// want makes one call at the door of attempt n, and says if its answer is another one.
func (s *Doors) want(t *testing.T, n int, call string, body any, status int, says string) string {
	t.Helper()
	method, path, _ := strings.Cut(call, " ")
	b, _ := json.Marshal(body)
	r, err := http.NewRequest(method, "http://door/v1.57"+path, bytes.NewReader(b))
	must(t, err)
	got, err := Engine{filepath.Join(s.Given, att(n), Socket)}.transport().RoundTrip(r)
	must(t, err)
	defer got.Body.Close()
	text, err := io.ReadAll(got.Body)
	if err != nil || got.StatusCode != status || !strings.Contains(string(text), says) {
		t.Errorf("%s: %d %s %v, want %d and %q", call, got.StatusCode, text, err, status, says)
	}
	return string(text)
}

func TestOnlyTheAttemptsUserIsAnswered(t *testing.T) {
	s, _ := doors(t, nil)
	must(t, os.Mkdir(filepath.Join(s.Given, att(1)), 0o755))
	for name, a := range map[string]Access{"root": {Attempt: att(1)}, "an image by its name": {Attempt: att(1), User: 1, Images: []string{img, "alpine"}}} {
		if err := s.Open(ctx, a); err == nil {
			t.Error("a door for ", name)
		}
	}
	a := Access{Attempt: att(1), User: uint32(os.Getuid()) + 1, Images: []string{img}}
	must(t, s.Open(ctx, a))
	first := s.open[att(1)]
	must(t, s.Open(ctx, a))
	socket := filepath.Join(s.Given, att(1), Socket)
	if at, err := os.Stat(socket); err != nil || at.Mode().Perm() != 0o666 || s.open[att(1)] != first || first.id != "engine-1" {
		t.Error(at, err)
	}
	if err := (Engine{socket}).call(ctx, "GET", "/x", nil, nil, nil); err == nil || strings.Contains(err.Error(), "answered") {
		t.Error("another user has an answer: ", err)
	}
	s.mine(t, 2)
	s.want(t, 2, "GET /x", nil, 403, "among the calls")
	s.open[att(2)].shut()
	delete(s.open, att(2)) // as after a restart of this process, which leaves the socket there
	must(t, os.WriteFile(filepath.Join(s.Given, att(2), Socket), nil, 0o600))
	s.mine(t, 2)
	s.want(t, 2, "GET /x", nil, 403, "among the calls")
}

func TestCallsThatAreNotThere(t *testing.T) {
	s, e := doors(t, nil)
	s.mine(t, 1)
	for _, call := range []string{"POST /build", "POST /containers/x/exec", "POST /containers/prune", "GET /system/df", "POST /images/create?fromImage=alpine", "POST /v1.45/swarm/init", "GET /containers/create"} {
		s.want(t, 1, call, nil, 403, strings.Split(call, "?")[0]+": it isn't among the calls")
	}
	if len(e.calls) != 0 {
		t.Error(e.calls)
	}
}

// An attempt that holds too many connections gets no more until one ends, and shut ends them all.
func TestHowManyConnections(t *testing.T) {
	s, _ := doors(t, nil)
	d := s.mine(t, 1)
	var open []net.Conn
	ask := func() bool { // whether one more has an answer
		c, err := net.Dial("unix", filepath.Join(s.Given, att(1), Socket))
		must(t, err)
		open = append(open, c)
		io.WriteString(c, "GET /x HTTP/1.1\r\nHost: door\r\n\r\n")
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		n, _ := c.Read(make([]byte, 1))
		return n == 1
	}
	for i := range atOnce + 1 {
		if ask() != (i < atOnce) {
			t.Fatal("connection ", i)
		}
	}
	open[0].Close()
	for late := time.Now().Add(10 * time.Second); !ask(); time.Sleep(time.Millisecond) {
		if time.Now().After(late) {
			t.Fatal("a connection that ended still counts")
		}
	}
	d.shut()
	for _, c := range open[1:] {
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.Copy(io.Discard, c); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("it is open: ", err)
		}
		c.Close()
	}
}
