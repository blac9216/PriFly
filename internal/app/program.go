//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/blac9216/PriFly/internal/api"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/owner"
)

// Program is priflyd. It always starts not active: it only reads, and says what is missing. It is active once
// the published record says that the Factory's active generation is this machine's own, and what that one left is published.
type Program struct {
	Settings
	Log func(string)

	lock    *os.File
	owner   atomic.Pointer[owner.Server]
	work    atomic.Pointer[api.Server]
	sockets []net.Listener
	mu      sync.Mutex
	why     owner.Status
	stop    context.CancelFunc
	done    chan struct{}
}

// wait is the longest that a caller waits for its request to arrive, and then for its outcome. The door for work
// takes it up to three times, with the reply, and "prifly bundle import" waits 2 minutes in all: so it stays under 40 seconds.
const wait = 30 * time.Second

// Start takes the local state for itself, opens both sockets, and returns. The rest goes on beside it.
func (p *Program) Start() (err error) {
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return err
	}
	if p.lock, err = os.OpenFile(filepath.Join(p.Dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return err
	}
	if err := syscall.Flock(int(p.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Join(fmt.Errorf("another priflyd uses %s: %w", p.Dir, err), p.lock.Close())
	}
	p.done = make(chan struct{})
	p.rest(owner.Status{State: owner.Starting, Why: "this PriFly can't read the storage yet.", Next: "A newer one."})
	for _, s := range []struct {
		path   string
		answer func(net.Conn)
	}{{p.Owner, func(c net.Conn) { p.owner.Load().Answer(c) }}, {p.Work, func(c net.Conn) { p.work.Load().Answer(c) }}} {
		if old, err := os.Lstat(s.path); err == nil && old.Mode().Type() != os.ModeSocket {
			return errors.Join(fmt.Errorf("%s is there, and is no socket", s.path), p.close())
		} else if err == nil {
			if c, err := net.Dial("unix", s.path); err == nil {
				return errors.Join(fmt.Errorf("another program listens at %s", s.path), c.Close(), p.close())
			} else if !errors.Is(err, syscall.ECONNREFUSED) { // only that says that nobody is there, as after a run that was killed
				return errors.Join(fmt.Errorf("another program may use %s: %w", s.path, err), p.close())
			} else if err := os.Remove(s.path); err != nil {
				return errors.Join(err, p.close())
			}
		}
		l, err := net.Listen("unix", s.path)
		if err != nil {
			return errors.Join(err, p.close())
		}
		if err := os.Chmod(s.path, 0o666); err != nil { // each request's user is checked
			return errors.Join(err, l.Close(), p.close())
		}
		p.sockets = append(p.sockets, l)
		go launcher.Serve(l, s.answer)
	}
	ctx, stop := context.WithCancel(context.Background())
	p.stop = stop
	go func() { <-ctx.Done(); close(p.done) }()
	return nil
}

func (p *Program) close() error { return errors.Join(p.deaf(), p.lock.Close()) }

// deaf closes both sockets, which also takes their files away.
func (p *Program) deaf() (err error) {
	for _, l := range p.sockets {
		err = errors.Join(err, l.Close())
	}
	return err
}

// Stop takes no more requests, and ends the program. If that takes too long, the local state stays taken until the process ends.
func (p *Program) Stop(ctx context.Context) error {
	err := p.deaf()
	p.stop()
	select {
	case <-p.done:
		return errors.Join(err, p.lock.Close())
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

// rest makes the program not active, for this reason. Everything but the question for the status is refused.
func (p *Program) rest(s owner.Status) {
	p.mu.Lock()
	p.why = s
	p.mu.Unlock()
	refuse := func() string { s := p.Status(); return "PriFly isn't active: " + s.Why }
	p.owner.Store(&owner.Server{User: p.User, Actor: p.OwnerActor, Wait: wait, Status: func(context.Context) owner.Status { return p.Status() }, Refuse: refuse})
	p.work.Store(&api.Server{Actors: p.Actors, Folder: p.Dir, Wait: wait, Refuse: refuse})
	p.Log(s.State + ": " + s.Why)
}

// Status is what is known now. It is provisional.
func (p *Program) Status() owner.Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.why
}
