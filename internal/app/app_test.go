//go:build linux

package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/api"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/controller"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/owner"
)

var id = bundletest.ID

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// machine is one on which a Program can run.
type machine struct {
	*testing.T
	Settings
}

func on(t *testing.T) *machine {
	short, err := os.MkdirTemp("", "app") // a socket's path has a limit
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(short) })
	me := uint32(os.Getuid())
	return &machine{t, Settings{Dir: filepath.Join(short, "d"), Owner: filepath.Join(short, "o"), Work: filepath.Join(short, "w"), User: me, OwnerActor: id("act", 1), Actors: map[uint32]string{me: id("act", 3)}}}
}

func (m *machine) program() *Program { return &Program{Settings: m.Settings, Log: func(string) {}} }

// start runs a new process.
func (m *machine) start() *Program {
	m.Helper()
	p := m.program()
	must(m.T, p.Start())
	m.Cleanup(func() { p.Stop(context.Background()) })
	return p
}

// exchange is what cmd/prifly sends and gets.
func exchange(socket string, request, reply any) error {
	c, err := net.Dial("unix", socket)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = launcher.Send(c, wait, request) // a user who may ask nothing is answered before this is read
	_, err = launcher.ReceiveUpTo(1<<24, c, wait, reply, uint32(os.Getuid()))
	return err
}

func ask[T any](t *testing.T, socket string, request any) (out T) {
	t.Helper()
	must(t, exchange(socket, request, &out))
	return out
}

// is fails unless the owner sees this state.
func (m *machine) is(state string) {
	m.Helper()
	if r := ask[owner.Reply](m.T, m.Owner, owner.Request{Operation: "status"}); !strings.HasPrefix(r.Text, "state: "+state+"\nwhy: ") || !strings.Contains(r.Text, "\nwhat helps: ") {
		m.Errorf("it isn't %s: %+v", state, r)
	}
}

// refuses fails unless both sockets refuse everything else, with the reason.
func (m *machine) refuses(state string) {
	m.Helper()
	const why, never = "isn't active", "can't do that yet"
	for operation, want := range map[string]string{"release.ask": why, "release.show": why, "release.list": why, "pilot": why, "x": why, "factory.create": never, "takeover.begin": never} {
		if got := ask[owner.Reply](m.T, m.Owner, owner.Request{Operation: operation, Action: id("oac", 1)}); !strings.Contains(got.Refused, want) || got.Text != "" {
			m.Errorf("%s while %s: %+v", operation, state, got)
		}
	}
	for _, r := range []api.Request{{Operation: "bundle.import", Command: id("cmd", 10), Files: map[string][]byte{"a": nil}}, {Operation: "query"}} {
		if got := ask[api.Reply](m.T, m.Work, r); !strings.Contains(fmt.Sprintf("%+v", got), "isn't active") {
			m.Errorf("%s while %s: %+v", r.Operation, state, got)
		}
	}
}

// Only one process has the local state.
func TestOnlyOneProgram(t *testing.T) {
	m := on(t)
	p := m.start()
	other, twice := on(t), on(t) // with folders of their own: one has the first one's socket, one the same for both of its own
	other.Owner, twice.Owner = m.Owner, twice.Work
	for want, second := range map[string]*machine{"another priflyd uses " + m.Dir: m, "another program listens at " + m.Owner: other, "another program listens at " + twice.Work: twice} {
		if err := second.program().Start(); err == nil || !strings.Contains(err.Error()+":", want+":") {
			t.Error(want, err)
		}
	}
	m.is(owner.Starting) // the first goes on
	m.refuses(owner.Starting)
	must(t, p.Stop(t.Context()))
	m.start()
	m.is(owner.Starting)
}

func TestOnlyTheOwnerIsTold(t *testing.T) {
	m := on(t)
	m.User++
	m.Actors = nil
	p := m.start()
	for path, mode := range map[string]os.FileMode{m.Owner: 0o666, m.Work: 0o666, m.Dir: 0o700} { // anyone may ask, and only this user sees the folder
		if i, err := os.Stat(path); err != nil || i.Mode().Perm() != mode {
			t.Error(path, i, err)
		}
	}
	if p.owner.Load().Wait >= 40*time.Second || p.work.Load().Wait >= 40*time.Second { // or "prifly bundle import" gives up first
		t.Error("a caller waits too long")
	}
	if got := ask[owner.Reply](t, m.Owner, owner.Request{Operation: "status"}); !strings.Contains(fmt.Sprint(got), "may ask nothing here") || got.Text != "" {
		t.Errorf("%+v", got)
	}
	if got := ask[api.Reply](t, m.Work, api.Request{Operation: "query"}); !strings.Contains(fmt.Sprint(got), "may ask nothing here") {
		t.Errorf("%+v", got)
	}
}

// A caller that says nothing doesn't hold the program up, and neither does a time that is over keep the sockets open.
func TestStop(t *testing.T) {
	m := on(t)
	over, end := context.WithCancel(t.Context())
	end()
	for _, ctx := range []context.Context{t.Context(), over} {
		p := m.start()
		for _, socket := range []string{m.Owner, m.Work} {
			c, err := net.Dial("unix", socket)
			must(t, err)
			defer c.Close()
		}
		began := time.Now()
		if err := p.Stop(ctx); err != nil && ctx != over || time.Since(began) > controller.DefaultShutdownBound {
			t.Error(err, time.Since(began))
		}
		for _, socket := range []string{m.Owner, m.Work} {
			if _, err := os.Lstat(socket); !os.IsNotExist(err) {
				t.Errorf("%s is still there: %v", socket, err)
			}
		}
		p.lock.Close() // as the end of the process does
	}
}

// Only a socket that a killed run left is taken away.
func TestWhatIsAtTheSocketsPlace(t *testing.T) {
	m := on(t)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: m.Work, Net: "unix"})
	must(t, err)
	l.SetUnlinkOnClose(false)
	must(t, l.Close())
	must(t, m.start().Stop(t.Context()))
	must(t, os.WriteFile(m.Work, []byte("kept"), 0o600))
	if err := m.program().Start(); err == nil || !strings.Contains(err.Error(), "is no socket") {
		t.Error(err)
	}
	if b, _ := os.ReadFile(m.Work); string(b) != "kept" {
		t.Errorf("the file has %q", b)
	}
	if _, err := os.Lstat(m.Owner); !os.IsNotExist(err) {
		t.Error("the other socket is still open")
	}
	must(t, os.Remove(m.Work))
	m.start() // the folder is free again
}

// A socket that doesn't answer may still be in use.
func TestASocketInUseStays(t *testing.T) {
	for _, kind := range []int{syscall.SOCK_DGRAM, syscall.SOCK_STREAM} {
		m := on(t)
		s, err := syscall.Socket(syscall.AF_UNIX, kind, 0)
		must(t, err)
		defer syscall.Close(s)
		must(t, syscall.Bind(s, &syscall.SockaddrUnix{Name: m.Work}))
		if kind == syscall.SOCK_STREAM { // a listener whose queue is full: it holds one caller
			must(t, syscall.Listen(s, 0))
			c, err := net.Dial("unix", m.Work)
			must(t, err)
			defer c.Close()
		}
		err = m.program().Start()
		if _, gone := os.Lstat(m.Work); gone != nil || err == nil || !strings.Contains(err.Error(), "another program may use "+m.Work) {
			t.Error(kind, gone, err)
		}
	}
}
