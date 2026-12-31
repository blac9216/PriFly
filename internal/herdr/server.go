//go:build linux

package herdr

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// Digest is the SHA-256 of the only program Launch runs: HerdR's release asset for Linux x86-64 (P2).
const Digest = "14d9e8bc8b4a9e0118d77c32266f76d461f09b40342eb23752960bd89f59929d"

// settings turn off everything HerdR would fetch, and the return of an agent after a restart.
const settings = `onboarding = false
[update]
version_check = false
manifest_check = false
[session]
resume_agents_on_restore = false
[experimental]
pane_history = false
`

// Server is a HerdR server that Launch started. While it runs, no other Launch on its directory succeeds.
type Server struct {
	Client  *Client
	Process Process
	cmd     *exec.Cmd
	lock    *os.File
	died    chan struct{} // closed once it has ended, for whatever reason
	limit   time.Duration
}

// Launch starts program, a copy of the pinned HerdR, as this process's user, and returns once its client accepts it.
// ctx ends the start, not the server. dir is a private directory of that user. A server that an earlier process left
// on it is stopped first; anything else on its socket is refused and left alone. log gets what HerdR prints.
func Launch(ctx context.Context, program, dir string, log *os.File) (*Server, error) {
	return launch(ctx, program, Digest, dir, log, callLimit)
}

func launch(ctx context.Context, program, digest, dir string, log *os.File, limit time.Duration) (s *Server, err error) {
	if err := pinned(program, digest); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			lock.Close()
		}
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("another process has a server on %s: %w", dir, err)
	}
	socket := filepath.Join(dir, "s")
	c := New(socket, uint32(os.Getuid()))
	if err := c.stopOld(ctx, digest, limit); err != nil {
		return nil, fmt.Errorf("the server that is already on %s: %w", socket, err)
	}
	// HerdR brings back the panes it finds in its home, so each server gets an empty one.
	home := filepath.Join(dir, "home")
	config := filepath.Join(home, ".config", "herdr")
	if err := errors.Join(os.RemoveAll(home), os.MkdirAll(config, 0o700), os.WriteFile(filepath.Join(config, "config.toml"), []byte(settings), 0o600)); err != nil {
		return nil, err
	}
	cmd := exec.Command(program, "server")
	cmd.Dir, cmd.Stdout, cmd.Stderr = home, log, log
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/sh", "LANG=C.UTF-8", "HERDR_SOCKET_PATH=" + socket}
	// If this process is killed, the server is too: one that is still starting could take the socket from the next.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	s = &Server{Client: c, cmd: cmd, lock: lock, died: make(chan struct{}), limit: limit}
	started := make(chan error)
	go func() {
		runtime.LockOSThread() // the signal comes when the thread that started the server ends
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		started <- err
		if err == nil {
			cmd.Wait()
			close(s.died)
		}
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	if err := s.ready(ctx, digest); err != nil {
		s.Stop()
		return nil, err
	}
	return s, nil
}

// pinned refuses a program that is not the pinned one.
func pinned(program, digest string) error {
	f, err := os.Open(program)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != digest {
		return fmt.Errorf("%s has SHA-256 %s, not HerdR %s's", program, got, Version)
	}
	return nil
}

// stopOld stops a server that an earlier process left on the socket, if its program is the pinned one.
func (c *Client) stopOld(ctx context.Context, digest string, limit time.Duration) error {
	// HerdR takes over a socket that a killed server left.
	free := func(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) }
	conn, old, err := c.connect(ctx)
	if errors.Is(err, errMode) { // HerdR was killed before it made its socket private, if nobody listens. Nobody else can reach it there.
		conn, asked := new(net.Dialer).DialContext(ctx, "unix", c.socket)
		if asked == nil {
			conn.Close()
		} else if free(asked) {
			return nil
		}
	}
	if free(err) {
		return nil
	} else if err != nil {
		return err
	}
	conn.Close()
	process, err := os.FindProcess(old.PID) // from here on, it is this process or none, even if its ID is used again
	if err != nil {
		return err
	}
	defer process.Release()
	if err := pinned(fmt.Sprintf("/proc/%d/exe", old.PID), digest); err != nil {
		return err
	}
	if now, argv, err := c.inspect(old.PID); err != nil || now != old || len(argv) != 2 || argv[1] != "server" {
		return fmt.Errorf("process %d is not a HerdR server: %q, %v", old.PID, argv, err)
	}
	gone := func() bool { // a process that is ending shows nothing of itself a moment before it lets go of the socket
		conn, _, err := c.connect(ctx)
		if err == nil {
			conn.Close()
		}
		now, _, _ := c.inspect(old.PID)
		return free(err) && now != old
	}
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		process.Signal(sig)
		for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if gone() {
				return nil
			} else if ctx.Err() != nil { // gone cannot tell any more
				return fmt.Errorf("cancelled while process %d was being stopped: %w", old.PID, ctx.Err())
			}
		}
	}
	return fmt.Errorf("process %d does not end, or its socket stays in use", old.PID)
}

// ready waits until the client accepts the server: its version, protocol, user and socket,
// and that it runs the pinned program.
func (s *Server) ready(ctx context.Context, digest string) error {
	ctx, cancel := context.WithTimeout(ctx, s.limit)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var why error // the last answer's fault, not that of the call the limit cut off
	for {
		by, e := s.Client.ping(ctx)
		if e == nil && by.PID == s.cmd.Process.Pid {
			s.Process = by
			// The file may have changed since launch read it. The one that runs cannot be written to.
			return pinned(fmt.Sprintf("/proc/%d/exe", by.PID), digest)
		} else if e == nil {
			return fmt.Errorf("process %d answers, not the server that was started", by.PID)
		} else if why == nil || time.Now().Before(deadline) {
			why = e
		}
		select {
		case <-s.died:
			return fmt.Errorf("HerdR ended before it was ready: %v", s.cmd.ProcessState)
		case <-ctx.Done():
			return fmt.Errorf("HerdR is not ready: %w: %w", ctx.Err(), why)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Died is closed once the server has ended. Its panes are gone then, and Client must not be used any more. After a
// kill, a program that was in a pane and ignores the hang-up signal still runs.
func (s *Server) Died() <-chan struct{} { return s.died }

// Stop ends the server and the programs in its panes, and says how it ended.
func (s *Server) Stop() string {
	s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.died:
	case <-time.After(s.limit):
		s.cmd.Process.Kill()
		<-s.died
	}
	s.lock.Close()
	return s.cmd.ProcessState.String()
}
