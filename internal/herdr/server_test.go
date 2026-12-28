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
