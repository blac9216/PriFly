//go:build linux

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/buildinfo"
)

var me = uint32(os.Getuid())

func init() { buildinfo.Commit = "c1" }

// folders stands in for the host's folders.
type folders struct{}

func (folders) Back(item, view, attempt string, user int) error {
	if view == "slow" {
		time.Sleep(200 * time.Millisecond)
		return nil
	}
	return fmt.Errorf("%s, %s, %s and %d are kept", item, view, attempt, user)
}

func (folders) For(item, view, attempt string, user int) ([]Mount, error) {
	if item != "" {
		return nil, fmt.Errorf("%s, %s, %s and %d are refused", item, view, attempt, user)
	}
	return []Mount{{"/srv/work", "/work/tree", false}}, nil
}

// serve runs a launcher on a fake engine.
func serve(t *testing.T, controller, herdr uint32, answer http.HandlerFunc) (*engine, *Service, Launcher, net.Listener) {
	e := fake(t, answer)
	s := &Service{e.Client, Permits(t.TempDir()), Users{Controller: controller, HerdR: herdr, First: 5000, Last: 5009}, folders{}}
	l := Launcher{strings.TrimSuffix(e.engine, "/e") + "/service", me}
	listener := must(net.Listen("unix", l.Socket))
	t.Cleanup(func() { listener.Close() })
	go s.Serve(listener)
	return e, s, l, listener
}

func TestOnlyTheRightUserGetsAnAnswer(t *testing.T) {
	asks := func(l Launcher) map[string]error {
		_, create := l.Create(context.Background(), good, "", "")
		_, list := l.List(context.Background())
		_, attach := l.call(context.Background(), request{Do: "attach", Attempt: "a1", ID: "x"})
		return map[string]error{"create": create, "list": list, "permit": l.Permit(context.Background(), "a1", id), "attach": attach}
	}
	for name, c := range map[string]struct {
		controller, herdr uint32
		why               string
	}{
		"a third user":   {me + 1, me + 2, "may ask nothing"},
		"HerdR's user":   {me + 1, me, "may not ask to"},
		"the controller": {me, me + 1, "may not ask to"},
	} {
		e, s, l, _ := serve(t, c.controller, c.herdr, status(500, ""))
		for ask, err := range asks(l) {
			allowed := c.controller == me && ask != "attach" || c.herdr == me && ask == "attach"
			if (refused(err, ask) && strings.Contains(err.Error(), c.why) && (err.(*Error).ID == id) == (ask == "permit")) == allowed {
				t.Errorf("%s, %s: got %v", name, ask, err)
			}
		}
		if build, err := l.About(context.Background()); (build == "version=dev commit=c1 schema=v1") != (c.controller == me) || (err == nil) != (c.controller == me) {
			t.Errorf("%s: it was built from %q, %v", name, build, err)
		}
		if permit, _ := os.ReadFile(string(s.Permits) + "/" + id); (string(permit) == "a1") != (c.controller == me) || (e.sent() == "") == (c.controller == me) {
			t.Errorf("%s: permit %q, sent %q", name, permit, e.sent())
		}
	}
	// A third user is refused before it asks anything.
	_, _, l, _ := serve(t, me+1, me+2, status(500, ""))
	conn := must(net.Dial("unix", l.Socket))
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if got, _ := io.ReadAll(conn); !strings.Contains(string(got), "may ask nothing") {
		t.Errorf("a silent third user got %q", got)
	}
	// The other side refuses a launcher that another user runs, and sends it nothing.
	listener := must(net.Listen("unix", l.Socket+"2"))
	defer listener.Close()
	for ask, err := range asks(Launcher{l.Socket + "2", me + 1}) {
		if sent, _ := io.ReadAll(must(listener.Accept())); !refused(err, ask) || !errors.Is(err, errStranger) || len(sent) > 0 {
			t.Errorf("another user's launcher, %s: got %v, sent %q", ask, err, sent)
		}
	}
}

func TestChannel(t *testing.T) {
	read := describe(made())
	e, _, l, listener := serve(t, me, me+1, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/containers/json") {
			io.WriteString(w, `[{"Id":"`+id+`"}]`)
		} else {
			creating(created, read)(w, r)
		}
	})
	for why, change := range map[string]func(*Spec){
		"not in the range":  func(s *Spec) { s.User, s.Mounts = "1000:1000", nil },
		"can't name a path": func(s *Spec) { s.User, s.Mounts = "5000:5000", []Mount{{"/srv/work", "/work/tree", false}} },
		"not valid UTF-8":   func(s *Spec) { s.User, s.Mounts, s.Dir = "5000:5000", nil, "/\xff" },
	} {
		spec := good
		change(&spec)
		if _, err := l.Create(context.Background(), spec, "", ""); !refused(err, "create") || !strings.Contains(err.Error(), why) || e.sent() != "" {
			t.Errorf("%s: got %v after %q", why, err, e.sent())
		}
	}
	spec, asked := good, made()
	spec.User, spec.Mounts = "5000:5009", nil
	if _, err := l.Create(context.Background(), spec, "i1", "a2"); !refused(err, "create") || !strings.Contains(err.Error(), "i1, a2, a1 and 5000 are refused") || e.sent() != "" {
		t.Errorf("refused folders: got %v after %q", err, e.sent())
	}
	for _, user := range []string{"4999:5000", "0:0", "5000:5010"} { // before any file is given
		spec := spec
		spec.User = user
		if _, err := l.Create(context.Background(), spec, "i1", ""); !refused(err, "create") || err.(*Error).Setting != "User" {
			t.Errorf("%s: got %v", user, err)
		}
	}
	for user, why := range map[uint32]string{4999: "4999 is not an attempt's", 5010: "5010 is not an attempt's", 0: "0 is not an attempt's", 5009: "i1, , a1 and 5009 are kept", 5000: "i1, , a1 and 5000 are kept"} {
		if err := l.GiveBack(context.Background(), "a1", "i1", "", user); err == nil || !strings.Contains(err.Error(), why) || refused(err, "give back") != (why[:2] != "i1") {
			t.Errorf("give back from %d: got %v", user, err)
		}
	}
	was := remoteLimit
	remoteLimit = 50 * time.Millisecond // many files take longer than any other call
	if err := l.GiveBack(context.Background(), "a1", "", "slow", 5000); err != nil || e.sent() != "" {
		t.Error("give back:", err)
	}
	remoteLimit = was
	mount := object{"Type": "bind", "Source": "/srv/work", "Target": "/work/tree"}
	asked["Config"].(object)["User"], asked["HostConfig"].(object)["Mounts"] = spec.User, []any{mount}
	asked["Mounts"] = []any{object{"Type": "bind", "Source": "/srv/work", "Destination": "/work/tree", "Mode": "", "RW": true, "Propagation": "rprivate"}}
	read = describe(asked)
	got, err := l.Create(context.Background(), spec, "", "")
	if spec.Mounts, _ = (folders{}).For("", "", "", 0); err != nil || got.ID != id || got.Differs(spec) != "" {
		t.Errorf("got %+v, %v", got, err)
	}
	if all, err := l.List(context.Background()); err != nil || len(all) != 1 || all[0].ID != id || all[0].State != NeverStarted || all[0].Label(AttemptLabel) != "a1" {
		t.Errorf("got %+v, %v", all, err)
	}
	odd := l.Permit(context.Background(), "\xff", id) // not UTF-8
	first, second := l.Permit(context.Background(), "a1", id), l.Permit(context.Background(), "a1", id)
	if !refused(odd, "permit") || first != nil || !refused(second, "permit") {
		t.Errorf("three permits: %v, %v, %v", odd, first, second)
	}
	for text, why := range map[string]string{"x": "not a request", `{"Do":"start"}`: "no request", `{"Do":"create"}`: "no request", `{"Do":"permit","Id":"x","For":"a1"}`: "not a request", `{"Do":"permit","Attempt":"a1","ID":"` + id: "not a request", `{"Do":"` + strings.Repeat("x", requestLimit) + `"}`: "not a request"} {
		conn := must(net.Dial("unix", l.Socket))
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		go func() { io.WriteString(conn, text); conn.(*net.UnixConn).CloseWrite() }()
		if got, _ := io.ReadAll(conn); !strings.Contains(string(got), `"refused"`) || !strings.Contains(string(got), why) {
			t.Errorf("%.30s: got %q", text, got)
		}
	}
	read = say("[]")
	if _, err := l.List(context.Background()); err == nil || err.(*Error).Outcome != Unknown || err.(*Error).ID != id || !strings.Contains(err.Error(), "unusable") {
		t.Errorf("an unknown outcome came as %v", err)
	}
	listener.Close()
	if err := l.Permit(context.Background(), "a1", id); !refused(err, "permit") || err.(*Error).ID != id {
		t.Errorf("no launcher: %v", err)
	}
	// A reply that is cut, or that says nothing, leaves the outcome unknown.
	listener = must(net.Listen("unix", l.Socket))
	defer listener.Close()
	for _, text := range []string{"", `{"Done":true`, `{"Failed":{"Outcome":"refused"}`, "{}", `{"Failed":{}}`, `{"Failed":{"Outcome":"x"},"Done":false}`} {
		go func() {
			conn := must(listener.Accept())
			json.NewDecoder(conn).Decode(new(request))
			io.WriteString(conn, text)
			conn.Close()
		}()
		if err := l.Permit(context.Background(), "a1", id); err == nil || err.(*Error).Outcome != Unknown || err.(*Error).Call != "permit" || err.(*Error).ID != id {
			t.Errorf("%q: got %v", text, err)
		}
	}
	go func() { io.WriteString(must(listener.Accept()), `{"Done":true}`) }()
	if _, err := l.Create(context.Background(), spec, "", ""); err == nil || err.(*Error).Outcome != Unknown {
		t.Errorf("a container that is not named: %v", err)
	}
	if failure(errors.New("x")).Failed.Outcome != Unknown {
		t.Error("an error that says nothing is not unknown")
	}
}

func TestNoCallHangsOnAFrozenLauncher(t *testing.T) {
	l := Launcher{t.TempDir() + "/s", me}
	defer must(net.Listen("unix", l.Socket)).Close() // it never accepts
	defer func(limit time.Duration) { remoteLimit = limit }(remoteLimit)
	spec := good
	for _, spec.Env = range [][]string{nil, {"X=" + strings.Repeat("x", 900_000)}} { // more than the socket holds
		remoteLimit = time.Minute
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		_, byCaller := l.Create(ctx, spec, "", "")
		cancel()
		remoteLimit = 100 * time.Millisecond
		_, byLimit := l.Create(context.Background(), spec, "", "")
		if byCaller == nil || byCaller.(*Error).Outcome != Unknown || byLimit == nil || byLimit.(*Error).Outcome != Unknown {
			t.Errorf("got %v and %v", byCaller, byLimit)
		}
	}
}

func TestUnknownPermitStaysUnknown(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can open every folder")
	}
	_, s, l, _ := serve(t, me, me+1, status(500, ""))
	must(0, os.Chmod(string(s.Permits), 0o300)) // the permit is made, but can't be flushed
	defer os.Chmod(string(s.Permits), 0o700)
	if err := l.Permit(context.Background(), "a1", id); err == nil || err.(*Error).Outcome != Unknown || !strings.Contains(err.Error(), "permission") {
		t.Errorf("got %v", err)
	}
}

// talks answers as an engine with one running container, of this user. attached gets its side of each talk.
func talks(user string, attached func(net.Conn)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/attach") {
			conn, _, _ := http.NewResponseController(w).Hijack()
			io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			attached(conn)
			return
		}
		io.WriteString(w, strings.Replace(running1, `"Config":{`, `"Config":{"User":"`+user+`",`, 1))
	}
}

// What the owner types, and all that a talk shows, is in tests/launcher, with a real engine. Here is who is refused.
func TestNobodyTypesInAnotherContainer(t *testing.T) {
	for _, c := range []struct {
		user, attempt, why string
		pilot, herdr       uint32
	}{
		{"6000:6000", "a1", "may still be there", 6000, 1}, // none: the fake engine ends every talk
		{"5000:5000", "a1", "only Pilot", 6000, 1},
		{"60000:6000", "a1", "only Pilot", 6000, 1},
		{"0", "a1", "only Pilot", 0, 1},
		{"6000:6000", "a2", "not this attempt's", 6000, 1},
		{"6000:6000", "a1", "may not ask to", 6000, 0},
	} {
		e, s, l, _ := serve(t, me+1-c.herdr, me+c.herdr, talks(c.user, func(conn net.Conn) { conn.Close() }))
		s.Users.Pilot = c.pilot
		conn := must(l.Talk(t.Context(), c.attempt, id))
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		json.NewEncoder(conn).Encode(Typed{Keys: []byte("k"), Rows: 7, Columns: 9}) // without waiting for an answer
		if err := Shown(conn, io.Discard, func() {}); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%+v: %v", c, err)
		}
		if asked := strings.Contains(e.sent(), "/attach") || strings.Contains(e.sent(), "/resize"); asked != (c.why == "may still be there") {
			t.Errorf("%+v: the engine was asked: %v", c, e.sent())
		}
	}
}

func TestTalkEndsWhenPilotStopsReading(t *testing.T) {
	attached := make(chan net.Conn, 1)
	_, s, l, _ := serve(t, me, me+1, talks("6000:6000", func(conn net.Conn) { attached <- conn }))
	s.Users.Pilot = 6000
	conn := must(l.Talk(t.Context(), "a1", id))
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	go json.NewEncoder(conn).Encode(Typed{Keys: make([]byte, 8<<20)})
	engine := <-attached
	defer engine.Close()
	err := Shown(conn, io.Discard, func() {})
	engine.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, open := io.Copy(io.Discard, engine); err == nil || open != nil {
		t.Errorf("the talk ended with %v, and its way to the container with %v", err, open)
	}
}
