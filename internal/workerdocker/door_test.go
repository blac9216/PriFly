//go:build linux

package workerdocker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// want makes one call at the door of attempt n, without the version of the API in front if n is even, and says if its answer is another one.
func (s *Doors) want(t *testing.T, n int, call string, body any, status int, says string) string {
	t.Helper()
	method, path, _ := strings.Cut(call, " ")
	b, _ := json.Marshal(body)
	r, err := http.NewRequest(method, "http://door"+[]string{"", "/v1.57"}[n%2]+path, bytes.NewReader(b))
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
	if (&Doors{Given: s.Given}).Open(ctx, a) == nil {
		t.Error("a door without the engine's ID")
	}
	all, errs := sync.WaitGroup{}, [20]error{}
	for i := range errs {
		all.Go(func() { errs[i] = s.Open(ctx, a) })
	}
	all.Wait()
	must(t, errors.Join(errs[:]...))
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
	for _, call := range []string{"POST /build", "POST /containers/x/exec", "POST /containers/prune", "GET /system/df", "POST /images/create?fromImage=alpine", "POST /v1.45/swarm/init", "GET /containers/create", "POST /containers/x/update"} {
		s.want(t, 1, call, nil, 403, strings.Split(call, "?")[0]+": it isn't among the calls")
	}
	s.want(t, 1, "GET /"+strings.Repeat("x", 32<<10), nil, 431, "")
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

// steps are the last steps of what is live, by name.
func (r *rig) steps(t *testing.T) string {
	t.Helper()
	all, err := r.Live(ctx)
	must(t, err)
	out := make([]string, len(all))
	for i, c := range all {
		out[i] = fmt.Sprintf("%s:%s@%d", c.Name, c.Step, c.Revision)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

var image = object{"Image": img}

// Every create and every start is published before the engine is asked, and each removal after it was proved.
func TestEachStepIsPublishedFirst(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	d := s.mine(t, 3)
	var seen []string
	e.before = func(call string) { seen = append(seen, call+" "+r.steps(t)) }
	at := fmt.Sprintf("/containers/%064x", 1)
	s.want(t, 3, "POST /containers/create?platform=&name=web", image, 201, `{"Id":"`+at[12:]+`","Warnings":[]}`)
	all, _ := r.Live(ctx)
	made, _ := d.create("web", []byte(`{"Image": "`+img+`"}`))
	if c := all[0]; c.Container != at[12:] || c.Attempt.ID != att(3) || c.Engine != "engine-1" || c.Settings != fmt.Sprintf("%x", sha256.Sum256(made)) || e.boxes[0].Labels[label] != att(3) {
		t.Errorf("%+v %+v", c, e.boxes[0])
	}
	for _, call := range []string{"POST /containers/web/start?detachKeys=", "POST " + at[:24] + "/restart", "POST /containers/web/restart?t=3", "POST /containers/web/restart?t=10", "DELETE /containers/web?force=1&v=0"} {
		s.want(t, 3, call, nil, 204, "")
	}
	if want := []string{"POST /containers/create?name=" + att(3) + ".web web:CREATE_ARMED@1", "POST " + at + "/start? web:START_ARMED@3", "POST " + at + "/restart? web:START_ARMED@4",
		"POST " + at + "/restart?t=3 web:START_ARMED@5", "POST " + at + "/restart?t=10 web:START_ARMED@6", "DELETE " + at + "?force=true&v=1 web:START_ARMED@6", "GET " + at + "/json? web:START_ARMED@6"}; !slices.Equal(seen, want) || r.steps(t) != "" || len(e.boxes) != 0 {
		t.Errorf("%q %s %v", seen, r.steps(t), e.boxes)
	}
}

// What the engine didn't do, or may have done, is saved as that.
func TestWhatTheEngineDoesNotDo(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.mine(t, 3)
	s.mine(t, 4)
	create, start, remove := "POST /containers/create?name=", "POST /containers/web/start", "DELETE /containers/web"
	s.want(t, 4, create+"web", image, 201, "")
	id := e.boxes[0].ID
	e.change(func() { e.boxes = append(e.boxes, &box{Name: att(4) + ".z"}) })
	for _, what := range []string{"web", id, id[:12], "x%2Fweb"} { // another attempt's
		s.want(t, 3, "POST /containers/"+what+"/start", nil, 404, "No such container")
		s.want(t, 3, "DELETE /containers/"+what, nil, 404, "No such container")
	}
	s.want(t, 4, "POST /containers/"+id[:11]+"/start", nil, 404, "No such container")
	s.want(t, 4, "POST /containers/x%2Fweb/start", nil, 404, "No such container")
	for _, call := range []string{"POST /containers/web/restart?signal=KILL", "POST /containers/web/restart?t=11", "POST /containers/web/restart?t=-1", "POST /containers/web/restart?t=", start + "?t=1", remove + "?link=1", create + "b&platform=linux/arm64", create + "b&name=c"} {
		s.want(t, 4, call, image, 403, "chosen")
	}
	s.want(t, 4, create+"b", object{"Image": img, "Cmd": []string{strings.Repeat("x", 1<<20)}}, 403, "1 MiB")
	s.want(t, 4, create+"b", object{"Image": "alpine"}, 403, "digest")
	s.want(t, 4, create+"web", image, 409, "of this name")
	e.change(func() { e.refuse = map[string]int{"POST": 409, "DELETE": 409} })
	s.want(t, 4, create+"b", image, 409, `{"message":"refused"}`) // there is none, and its name is free
	s.want(t, 4, create+"z", image, 409, "refused")               // there is one, whoever made it
	s.want(t, 4, remove, nil, 409, "refused")                     // it runs
	s.want(t, 4, start, nil, 409, "refused")
	if got := r.steps(t); got != "web:START_ARMED@3 z:CREATE_ARMED@1" {
		t.Error(got)
	}
	e.change(func() { e.refuse = map[string]int{"POST": 500} })
	s.want(t, 4, create+"b", image, 500, "refused") // nobody knows
	e.change(func() { e.refuse = map[string]int{"GET": 500} })
	s.want(t, 4, remove, nil, 500, "refused")
	if got := r.steps(t); got != "b:CREATE_ARMED@1 web:START_ARMED@3 z:CREATE_ARMED@1" {
		t.Error(got)
	}
	e.change(func() { e.refuse = nil })
	s.want(t, 4, remove, nil, 204, "") // it was gone
	e.change(func() { e.lose, e.stays = "POST /containers/create", true })
	s.want(t, 3, create+"c", image, 500, "EOF")
	e.change(func() { e.lose = "" })
	s.want(t, 3, create+"c", image, 409, "of this name") // it isn't asked for again
	s.want(t, 3, "POST /containers/c/start", nil, 404, "No such container")
	s.want(t, 4, create, image, 201, "")
	s.want(t, 4, create, image, 201, "") // each has a name of its own
	s.want(t, 4, "DELETE /containers/"+fmt.Sprintf("%064x", len(e.calls)), nil, 500, "still there")
	if all, err := r.Live(ctx); err != nil || len(all) != 5 || len(e.boxes) != 4 || !strings.Contains(fmt.Sprint(e.calls), "?force=false&v=1") {
		t.Error(all, err, e.boxes, e.calls)
	}
}

// Nothing is made or started once the attempt is closed, although its door is still open, or without a published step.
func TestAClosedAttemptStartsNothing(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.mine(t, 3)
	s.mine(t, 4)
	s.want(t, 3, "POST /containers/create?name=web", image, 201, "")
	s.want(t, 4, "POST /containers/create?name=web", image, 201, "")
	_, err := r.attempts.Cancel(ctx, r.command(), att(3), "enough")
	must(t, err)
	for _, call := range []string{"/web/start", "/web/restart", "/create?name=b"} {
		s.want(t, 3, "POST /containers"+call, image, 403, "is closed")
	}
	r.db.Port.Fail.Store(new(context.CancelFunc(func() {})))
	defer func(was time.Duration) { timeout = was }(timeout)
	timeout = 200 * time.Millisecond
	for _, call := range []string{"/web/start", "/web/restart", "/create?name=b"} {
		s.want(t, 4, "POST /containers"+call, image, 500, "not published")
	}
	if len(e.calls) != 2 {
		t.Error(e.calls)
	}
}

// shut waits for what is being made. What waited behind that is never made, also when its client has left.
func TestShutEndsWhatIsUnderWay(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	d := s.mine(t, 3)
	begun, finish, done, over := make(chan bool, 9), make(chan bool), make(chan int, 2), make(chan bool)
	e.before = func(string) { begun <- true; <-finish }
	left, leave := context.WithCancel(ctx)
	ask := func(name string) {
		w := httptest.NewRecorder()
		d.handler().ServeHTTP(w, httptest.NewRequestWithContext(left, "POST", "/containers/create?name="+name, strings.NewReader(`{"Image": "`+img+`"}`)))
		done <- w.Code
	}
	go ask("a")
	<-begun
	leave()
	go ask("b")
	go func() { d.shut(); close(over) }()
	for !d.closed.Load() {
		time.Sleep(time.Millisecond)
	}
	select {
	case <-over:
		t.Error("it didn't wait")
	case <-time.After(50 * time.Millisecond):
	}
	close(finish)
	if a, b := <-done, <-done; a+b != 201+403 || r.steps(t) != "a:CREATE_OBSERVED@2" {
		t.Error(a, b, r.steps(t))
	}
	<-over
}
