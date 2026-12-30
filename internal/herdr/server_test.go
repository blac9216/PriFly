//go:build linux

package herdr

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Run as a server, this binary is a stand-in for HerdR. It does what the name it is run by says.
func init() {
	if len(os.Args) != 2 || os.Args[1] != "server" {
		return
	}
	name := filepath.Base(os.Args[0])
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	if name == "ends" {
		os.Exit(3)
	}
	socket := os.Getenv("HERDR_SOCKET_PATH")
	if name == "swapped" { // as if its file was replaced after it was checked
		other := filepath.Dir(socket) + "/other"
		must(0, os.WriteFile(other, append(must(os.ReadFile("/proc/self/exe")), 0), 0o700))
		must(0, syscall.Exec(other, []string{other, "server"}, os.Environ()))
	}
	if name == "parent of a server" {
		name = "mute"
		must(0, exec.Command(must(os.Executable()), "server").Start())
	}
	if name != "mute" {
		if conn, err := net.Dial("unix", socket); err == nil {
			conn.Close()
			os.Exit(4) // in use
		}
		os.Remove(socket)
		listener := must(net.Listen("unix", socket))
		must(0, os.Chmod(socket, 0o600))
		pong := good["ping"]
		if name == "other version" {
			pong = strings.Replace(pong, "0.9.5", "0.9.6", 1)
		}
		go func() {
			for {
				conn := must(listener.Accept())
				if _, err := bufio.NewReader(conn).ReadString('\n'); err == nil {
					io.WriteString(conn, pong+"\n")
				}
				conn.Close()
				if name == "other version" {
					return // the next call waits until the limit cuts it off
				}
			}
		}()
	}
	for range stop {
		if name != "stubborn" {
			os.Exit(0)
		}
	}
}

// stand returns the stand-in under a name, its digest, and a private directory for its server.
func stand(t *testing.T, name string) (program, digest, dir string) {
	dir = must(os.MkdirTemp("", "h"))
	t.Cleanup(func() { os.RemoveAll(dir) })
	program = filepath.Join(t.TempDir(), name)
	must(0, os.Symlink(must(os.Executable()), program))
	if real := os.Getenv("PRIFLY_TEST_HERDR"); real != "" && name == "herdr" {
		return real, Digest, dir
	}
	return program, fmt.Sprintf("%x", sha256.Sum256(must(os.ReadFile(program)))), dir
}

func gone(p Process) bool { now, _, _ := inspect(p.PID); return now != p }

// These two also run against the real HerdR, when PRIFLY_TEST_HERDR names it.
func TestLaunch(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "a credential")
	program, digest, dir := stand(t, "herdr")
	for range 2 { // the second time, the first server's files are there
		ctx, cancel := context.WithCancel(t.Context())
		s, err := launch(ctx, program, digest, dir, nil, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		cancel() // the server outlives the caller's context
		home := dir + "/home"
		config := string(must(os.ReadFile(home + "/.config/herdr/config.toml")))
		for _, off := range []string{"version_check", "manifest_check", "resume_agents_on_restore", "pane_history"} {
			if !strings.Contains(config, "\n"+off+" = false\n") {
				t.Errorf("%s is not off: %s", off, config)
			}
		}
		if digest == Digest { // the real HerdR ignores a setting it does not know, and says so only when asked
			ask := exec.Command(program, "server", "reload-config")
			ask.Env = []string{"HOME=" + home, "HERDR_SOCKET_PATH=" + dir + "/s"}
			if said := string(must(ask.CombinedOutput())); !strings.Contains(said, `"diagnostics":[],"status":"applied"`) {
				t.Errorf("the server does not take its settings: %s", said)
			}
		}
		if _, err := os.Stat(home + "/old"); err == nil {
			t.Error("the home was used before")
		}
		must(0, os.WriteFile(home+"/old", nil, 0o600))
		want := []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/sh", "LANG=C.UTF-8", "HERDR_SOCKET_PATH=" + dir + "/s", ""}
		if got := strings.Split(string(must(os.ReadFile(fmt.Sprintf("/proc/%d/environ", s.Process.PID)))), "\x00"); !slices.Equal(got, want) {
			t.Errorf("environment: %q", got)
		}
		if _, err := launch(t.Context(), program, digest, dir, nil, 5*time.Second); err == nil || !strings.Contains(err.Error(), "another process has a server") {
			t.Errorf("two at once: %v", err)
		}
		if by, e := s.Client.ping(t.Context()); e != nil || by != s.Process {
			t.Errorf("the first of two: %v, %v", by, e)
		}
		if _, err := os.Stat(home + "/old"); err != nil {
			t.Errorf("the refused start changed the first one's home: %v", err)
		}
		if how := s.Stop(); how == "signal: killed" || !gone(s.Process) {
			t.Errorf("stopped: %s", how)
		}
	}
}

func TestDied(t *testing.T) {
	program, digest, dir := stand(t, "herdr")
	s := must(launch(t.Context(), program, digest, dir, nil, 5*time.Second))
	select {
	case <-s.Died():
		t.Error("reported as dead while it runs")
	default:
	}
	syscall.Kill(s.Process.PID, syscall.SIGKILL)
	select {
	case <-s.Died():
	case <-time.After(5 * time.Second):
		t.Fatal("its death is not reported")
	}
	if how := s.Stop(); how != "signal: killed" {
		t.Errorf("ended: %s", how)
	}
	must(launch(t.Context(), program, digest, dir, nil, 5*time.Second)).Stop() // it takes over the socket file
	program, digest, dir = stand(t, "stubborn")
	s = must(launch(t.Context(), program, digest, dir, nil, 500*time.Millisecond))
	if how := s.Stop(); how != "signal: killed" || !gone(s.Process) {
		t.Errorf("one that does not stop: %s", how)
	}
}

func TestLaunchRefuses(t *testing.T) {
	program, digest, dir := stand(t, "herdr")
	changed := append(must(os.ReadFile(program)), 0)
	must(0, os.WriteFile(dir+"x", changed, 0o700))
	t.Cleanup(func() { os.Remove(dir + "x") })
	if _, err := launch(t.Context(), dir+"x", digest, dir, nil, time.Second); err == nil || !strings.Contains(err.Error(), "SHA-256") || len(must(os.ReadDir(dir))) != 0 {
		t.Errorf("one byte more: %v", err)
	}
	other := t.TempDir() + "/not executable"
	must(0, os.WriteFile(other, changed[:len(changed)-1], 0o600))
	if _, err := launch(t.Context(), other, digest, dir, nil, time.Second); !errors.Is(err, os.ErrPermission) {
		t.Errorf("not executable: %v", err)
	}
	must(launch(t.Context(), program, digest, dir, nil, 5*time.Second)).Stop() // the last refusal holds nothing
	limited, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, c := range []struct {
		name, want string
		ctx        context.Context
	}{
		{"other version", "0.9.6", limited},
		{"ends", "exit status 3", limited},
		{"mute", "not ready", limited},
		{"swapped", "SHA-256", limited},
		{"parent of a server", "not the server that was started", limited},
		{"stubborn", "canceled", cancelled},
	} {
		program, digest, dir := stand(t, c.name)
		limit := 500 * time.Millisecond
		if slices.Contains([]string{"ends", "swapped", "parent of a server"}, c.name) {
			limit = 5 * time.Second // these end by themselves
		}
		if s, err := launch(c.ctx, program, digest, dir, nil, limit); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, %v", c.name, s, err)
		}
		if conn, child, err := New(dir+"/s", uint32(os.Getuid())).connect(limited); err == nil && c.name == "parent of a server" {
			conn.Close()
			for syscall.Kill(child.PID, syscall.SIGKILL); !gone(child) && limited.Err() == nil; time.Sleep(time.Millisecond) {
			}
		}
		if limited.Err() != nil {
			t.Fatalf("%s: launch did not end by itself", c.name)
		}
		program, digest, _ = stand(t, "herdr")
		if s, err := launch(t.Context(), program, digest, dir, nil, 5*time.Second); err != nil { // nothing of the last is left
			t.Errorf("after %s: %v", c.name, err)
		} else {
			s.Stop()
		}
	}
}

// What an earlier process left on the socket is stopped if it is known to be HerdR, and is otherwise left alone.
func TestLaunchFindsAServer(t *testing.T) {
	for _, c := range []struct {
		name, arg string
		change    []byte
		want      string
	}{
		{"herdr", "server", nil, ""},
		{"stubborn", "server", nil, ""},
		{"another program", "server", []byte{0}, "SHA-256"},
	} {
		program, digest, dir := stand(t, c.name)
		old := dir + "/" + c.name
		must(0, os.WriteFile(old, append(must(os.ReadFile(program)), c.change...), 0o700))
		cmd := exec.Command(old, c.arg)
		cmd.Env = []string{"HERDR_SOCKET_PATH=" + dir + "/s"}
		must(0, cmd.Start())
		ended := make(chan bool)
		go func() { cmd.Wait(); close(ended) }()
		client := New(dir+"/s", uint32(os.Getuid()))
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if _, e := client.ping(t.Context()); e == nil {
				break
			}
		}
		before, _, _ := inspect(cmd.Process.Pid)
		must(0, os.MkdirAll(dir+"/home/its own", 0o700))
		s, err := launch(t.Context(), program, digest, dir, nil, time.Second)
		if c.want == "" && (err != nil || !gone(before)) || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || gone(before)) {
			t.Errorf("%s: %v; gone: %t", c.name, err, gone(before))
		}
		if _, home := os.Stat(dir + "/home/its own"); (home == nil) != (c.want != "") {
			t.Errorf("%s: its home: %v", c.name, home)
		}
		if s != nil {
			s.Stop()
		}
		cmd.Process.Kill()
		<-ended
		program, digest, _ = stand(t, "herdr")
		if s, err := launch(t.Context(), program, digest, dir, nil, 5*time.Second); err != nil {
			t.Errorf("after %s: %v", c.name, err)
		} else {
			s.Stop()
		}
	}
	// The right program, but not run as a server: this test.
	program, digest, dir := stand(t, "herdr")
	listener := must(net.Listen("unix", dir+"/s"))
	defer listener.Close()
	must(0, os.Chmod(dir+"/s", 0o600))
	if os.Getenv("PRIFLY_TEST_HERDR") == "" {
		if _, err := launch(t.Context(), program, digest, dir, nil, time.Second); err == nil || !strings.Contains(err.Error(), "is not a HerdR server") {
			t.Errorf("not run as a server: %v", err)
		}
	}
}

// left leaves a socket with this mode in dir, as a killed server does.
func left(dir string, mode os.FileMode) *net.UnixListener {
	l := must(net.ListenUnix("unix", &net.UnixAddr{Name: dir + "/s", Net: "unix"}))
	l.SetUnlinkOnClose(false)
	must(0, os.Chmod(dir+"/s", mode))
	return l
}

// HerdR makes its socket private only after it is there. If it is killed in between, the next one takes it over.
func TestLaunchAfterAnEarlyKill(t *testing.T) {
	for _, mode := range []os.FileMode{0o755, 0o750, 0o700, 0o775} {
		program, digest, dir := stand(t, "herdr")
		left(dir, mode).Close()
		s, err := launch(t.Context(), program, digest, dir, nil, 5*time.Second)
		if err != nil {
			t.Errorf("%o: %v", mode, err)
			continue
		}
		if now := must(os.Lstat(dir + "/s")).Mode(); now != os.ModeSocket|0o600 {
			t.Errorf("%o became %v", mode, now)
		}
		s.Stop()
	}
	for name, change := range map[string]func(dir string, l net.Listener, c *Client){
		"somebody listens": func(string, net.Listener, *Client) {},
		"another owner":    func(_ string, l net.Listener, c *Client) { l.Close(); c.socketOwner++ },
		"a link": func(dir string, l net.Listener, _ *Client) {
			l.Close()
			must(0, errors.Join(os.Rename(dir+"/s", dir+"/t"), os.Symlink("t", dir+"/s")))
		},
		"a plain file": func(dir string, l net.Listener, _ *Client) {
			l.Close()
			must(0, errors.Join(os.Remove(dir+"/s"), os.WriteFile(dir+"/s", nil, 0o755)))
		},
		"others use the folder": func(dir string, l net.Listener, _ *Client) { l.Close(); must(0, os.Chmod(dir, 0o750)) },
	} {
		_, digest, dir := stand(t, "herdr")
		l, c := left(dir, 0o755), New(dir+"/s", uint32(os.Getuid()))
		change(dir, l, c)
		before := must(os.Lstat(dir + "/s"))
		if err := c.stopOld(t.Context(), digest, time.Second); err == nil || !strings.Contains(err.Error(), "is not a private") {
			t.Errorf("%s: %v", name, err)
		}
		if !os.SameFile(before, must(os.Lstat(dir+"/s"))) {
			t.Errorf("%s: it was removed", name)
		}
		l.Close()
	}
	_, digest, dir := stand(t, "herdr")
	left(dir, 0o755).Close()
	cut, cancel := context.WithCancel(t.Context())
	cancel()
	if err := New(dir+"/s", uint32(os.Getuid())).stopOld(cut, digest, time.Second); err == nil {
		t.Error("taken over, though it isn't known whether somebody listens")
	}
}

func TestOldServerDoesNotEnd(t *testing.T) {
	program, digest, dir := stand(t, "herdr")
	s := must(launch(t.Context(), program, digest, dir, nil, 5*time.Second))
	defer s.Stop()
	s.Client.inspect = func(int) (Process, []string, error) { return s.Process, []string{program, "server"}, nil } // it is always there
	if err := s.Client.stopOld(t.Context(), digest, 100*time.Millisecond); err == nil || !strings.Contains(err.Error(), "does not end") {
		t.Error(err)
	}
	program, digest, dir = stand(t, "stubborn")
	ending := must(launch(t.Context(), program, digest, dir, nil, 5*time.Second))
	defer ending.Stop()
	looks := 0
	ending.Client.inspect = func(pid int) (Process, []string, error) { // its ID goes to another process after it answered
		p, argv, err := inspect(pid)
		if looks++; looks > 1 {
			p.Start += "0"
		}
		return p, argv, err
	}
	if err := ending.Client.stopOld(t.Context(), digest, 100*time.Millisecond); err == nil || !strings.Contains(err.Error(), "is not a HerdR server") || gone(ending.Process) {
		t.Errorf("another process with its ID: %v", err)
	}
	ending.lock.Close() // as if its prifly-herdr had gone
	must(0, os.WriteFile(dir+"/home/old", nil, 0o600))
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	began := time.Now()
	if _, err := launch(ctx, program, digest, dir, nil, 3*time.Second); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "does not end") || time.Since(began) > 2*time.Second {
		t.Errorf("cancelled while the old server is stopped: after %v: %v", time.Since(began), err)
	}
	if _, err := os.Stat(dir + "/home/old"); err != nil || gone(ending.Process) {
		t.Errorf("the start went on after the cancel: %v", err)
	}
	looks = 0
	ending.Client.inspect = func(pid int) (Process, []string, error) { // it is ending: only its socket still answers
		if looks++; looks > 2 { // connect looks, then stopOld
			return Process{}, nil, nil
		}
		return inspect(pid)
	}
	if err := ending.Client.stopOld(t.Context(), digest, 100*time.Millisecond); err != nil || !gone(ending.Process) {
		t.Errorf("the socket still answers: %v", err)
	}
}
