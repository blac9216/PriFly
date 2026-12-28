//go:build linux

package launcher

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stage is a launcher on a fake engine that has one container, of the attempt a1.
type stage struct {
	*engine
	Launcher
	service  *Service
	listener net.Listener
	lock     sync.Mutex
	state    atomic.Value // what the engine says of the container. "" if it is gone. With a space at the end, it writes on and on, and no start gets a usable reply
	cut      chan int     // told when nobody reads the container's output any more
	end      chan int     // told to end that output
	screen   bytes.Buffer
}

// tick is more than one read holds.
var tick, never1, running1, ended1 = strings.Repeat("-", 16<<10) + "tick", described(false, never, never), described(true, "2026-12-27T10:00:00Z", never), described(false, "2026-12-27T10:00:00Z", "2026-12-27T11:00:00Z")

func (s *stage) Write(p []byte) (int, error) { // the pane
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.screen.Write(p)
}

func (s *stage) shown() string {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.screen.String()
}

func (s *stage) shows(t *testing.T, want string) {
	t.Helper()
	for range 500 {
		if strings.Contains(s.shown(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the pane never showed %q, but %q", want, s.shown())
}

func (s *stage) listen() {
	os.Remove(s.Socket)
	s.listener = must(net.Listen("unix", s.Socket))
	go s.service.Serve(s.listener)
}

func set(t *testing.T, controller, herdr uint32) *stage {
	s := &stage{cut: make(chan int, 99), end: make(chan int)}
	s.state.Store(never1)
	s.engine, s.service, s.Launcher, s.listener = serve(t, controller, herdr, func(w http.ResponseWriter, r *http.Request) {
		switch state := s.state.Load().(string); {
		case state == "":
			w.WriteHeader(404)
		case strings.HasSuffix(r.URL.Path, "/attach"):
			conn, _, err := http.NewResponseController(w).Hijack()
			defer conn.Close()
			io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			for n := 0; strings.HasPrefix(state, running1) && (n == 0 || strings.HasSuffix(state, " ")) && err == nil; n++ {
				_, err = io.WriteString(conn, tick)
			}
			gone := make(chan int)
			go func() { conn.Read(make([]byte, 1)); close(gone) }()
			select {
			case <-s.end:
			case <-gone:
				s.cut <- 1
			}
		case strings.HasSuffix(r.URL.Path, "/start"):
			s.state.Store(running1)
			w.WriteHeader(map[bool]int{false: 204, true: 500}[strings.HasSuffix(state, " ")])
		default:
			io.WriteString(w, state)
		}
	})
	return s
}

func (s *stage) show(t *testing.T, attempt, id string) chan error {
	done := make(chan error, 1)
	go func() { done <- s.Show(t.Context(), s, attempt, id, 50*time.Millisecond) }()
	return done
}

func wait[T any](t *testing.T, told chan T, limit time.Duration, late string) (what T) {
	t.Helper()
	select {
	case <-time.After(limit):
		t.Fatal(late)
	case what = <-told:
	}
	return what
}

func ends(t *testing.T, done chan error) error {
	return wait(t, done, 5*time.Second, "the attach mode did not end")
}

func TestPaneStartsOnceAndOutlivesTheLauncher(t *testing.T) {
	s := set(t, me+1, me)
	done := s.show(t, "a1", id)
	s.shows(t, "nothing was started now: no permit")
	s.state.Store("the engine says nothing usable")
	s.end <- 1
	s.shows(t, "the container engine: ")
	time.Sleep(200 * time.Millisecond)
	if n := strings.Count(s.shown(), "missing"); n != 1 {
		t.Errorf("one gap was marked %d times: %q", n, s.shown())
	}
	s.state.Store(never1)
	time.Sleep(200 * time.Millisecond)
	s.listener.Close() // only new connections notice
	s.end <- 1
	s.shows(t, "no connection to the launcher")
	must(0, s.service.Permits.Grant("a1", id))
	s.listen()
	s.shows(t, "the container was started]")
	for n := range 2 { // the output ends, but the container still runs
		s.end <- 1
		s.shows(t, strings.Repeat("\r\n[prifly: no connection to the launcher. Output may be missing from here on]\r\n"+tick, n+1))
	}
	if n := strings.Count(s.sent(), "/start"); n != 1 {
		t.Errorf("%d starts", n)
	}
	s.listener.Close()
	s.end <- 1
	time.Sleep(200 * time.Millisecond)
	s.state.Store(ended1)
	s.listen() // had the pane ended before this, it would not show what comes now
	if err := ends(t, done); err != nil || !strings.HasSuffix(s.screen.String(), "has ended]\r\n") {
		t.Errorf("got %v after %q", err, s.screen.String())
	}
}

func TestPaneEnds(t *testing.T) {
	for _, c := range []struct {
		attempt, id, state, shows, err string
		owner                          uint32
	}{
		{"a1", id, ended1, "has ended", "", me},
		{"a1", id, "", "is gone", "", me},
		{"a2", id, running1, "", "not this attempt's", me},
		{"", id, strings.Replace(running1, `"a1"`, `""`, 1), "", "not this attempt's", me},
		{"a1", id[:12], running1, "", "not an exact", me},
		{"\xff", id, never1, "", "not valid UTF-8", me},
		{"a1", id, never1, "", errStranger.Error(), me + 1}, // another user runs the launcher
	} {
		s := set(t, me+1, me)
		s.state.Store(c.state)
		s.User = c.owner
		err := ends(t, s.show(t, c.attempt, c.id))
		if (err == nil) != (c.err == "") || err != nil && (!refused(err, "attach") || !strings.Contains(err.Error(), c.err)) || !strings.Contains(s.screen.String(), c.shows) || strings.Contains(s.sent(), "/start") {
			t.Errorf("%+v: got %v and %q", c, err, s.screen.String())
		}
	}
}

func TestPaneEndsWithItsContainer(t *testing.T) {
	for state, want := range map[string]string{"": "is gone", ended1: "has ended"} {
		s := set(t, me+1, me)
		done := s.show(t, "a1", id)
		s.shows(t, "nothing was started now")
		if s.state.Store(state); state != "" { // the engine does not end the output of one that is removed before it started
			s.end <- 1
		}
		if err := ends(t, done); err != nil || !strings.Contains(s.shown(), want) || strings.Contains(s.shown(), "missing") {
			t.Errorf("got %v and %q", err, s.shown())
		}
	}
}

func TestPaneThatTakesNothingIsCutOff(t *testing.T) {
	s := set(t, me+1, me)
	s.limit = 3 * time.Second // so that a pane has one
	s.listen()
	s.state.Store(running1)
	quiet, leave := context.WithCancel(t.Context())
	go s.Show(quiet, s, "a1", id, time.Hour)
	s.shows(t, "tick")
	time.Sleep(s.limit / 2) // more than the third that a pane has to take a reply
	if strings.Contains(s.shown(), "missing") {
		t.Error("a pane that had nothing to take was cut off")
	}
	leave()
	wait(t, s.cut, 5*time.Second, "nobody closed the output") // the engine is not left with an output that nobody reads
	s.state.Store(running1 + " ")
	read, pane := io.Pipe()
	go s.Show(t.Context(), pane, "a1", id, 50*time.Millisecond)
	wait(t, s.cut, s.limit/2, "it holds the attempt's output up for longer than a pane has")
	go io.Copy(s, read)
	s.shows(t, "Output may be missing from here on]\r\n"+tick)
}

func TestPaneSaysThatAStartIsUnknown(t *testing.T) {
	s := set(t, me+1, me)
	s.state.Store(never1 + " ")
	must(0, s.service.Permits.Grant("a1", id))
	s.show(t, "a1", id)
	s.shows(t, "it is not known whether the container was started")
}
