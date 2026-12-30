//go:build linux

package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// started runs run in a new directory, waits until the log holds until, calls then, and returns the exit and the log.
func started(t *testing.T, until string, then func(cancel func(), said string), args ...string) (code int, said string) {
	path := filepath.Join(t.TempDir(), "log")
	log, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ended := make(chan int, 1)
	go func() { ended <- run(ctx, args, log) }()
	for ctx.Err() == nil && !strings.Contains(said, until) {
		b, _ := os.ReadFile(path)
		said = string(b)
		time.Sleep(10 * time.Millisecond)
	}
	then(cancel, said)
	select {
	case code = <-ended:
	case <-time.After(20 * time.Second):
		t.Fatalf("still running after 20 seconds: %s", said)
	}
	b, _ := os.ReadFile(path)
	return code, string(b)
}

func settings(program, dir string) []string {
	return []string{"-herdr=" + program, "-private=" + dir, "-socket=" + dir + "/own", "-controller=10003", "-launcher=10002"}
}

func TestRefused(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		want string
		code int
		args []string
	}{
		{"only its settings", 2, []string{"x"}},
		{"not defined: -y", 2, []string{"-y"}},
		{"out of range", 2, []string{"-controller=4294977299"}},
		{"not HerdR 0.9.5's", 1, settings(os.Args[0], dir)},
		{"users of their own", 1, append(settings("", ""), "-controller=0")},
		{"users of their own", 1, append(settings("", ""), "-launcher=0")},
		{"users of their own", 1, append(settings("", ""), "-launcher=10003")},
		{"users of their own", 1, append(settings("", ""), "-controller="+strconv.Itoa(os.Getuid()))},
		{"users of their own", 1, append(settings("", ""), "-launcher="+strconv.Itoa(os.Getuid()))},
	} {
		code, said := started(t, c.want, func(func(), string) {}, c.args...)
		if code != c.code || !strings.Contains(said, c.want) || strings.Contains(said, "ready") {
			t.Errorf("%q: exit %d, %s", c.args, code, said)
		}
	}
	if _, err := os.Stat(dir + "/own"); err == nil {
		t.Error("the controller could connect although no server had started")
	}
}

// TestRun needs the real HerdR, which tests/herdr/test-real.sh names.
func TestRun(t *testing.T) {
	program := os.Getenv("PRIFLY_TEST_HERDR")
	if program == "" {
		t.Skip("PRIFLY_TEST_HERDR names no HerdR")
	}
	dir, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	kill := func(_ func(), said string) {
		_, id, _ := strings.Cut(said, ", process ")
		id, _, _ = strings.Cut(id, "\n") // HerdR may have said something after it
		if pid, err := strconv.Atoi(id); err != nil || pid < 2 || syscall.Kill(pid, syscall.SIGKILL) != nil {
			t.Errorf("nothing to kill: %s", said)
		}
	}
	args := settings(program, dir)
	// Without its socket it does not run, and leaves no server that would keep the next one out.
	if code, said := started(t, "not started", func(func(), string) {}, append(args, "-socket="+dir+"/no/own")...); code != 1 || strings.Contains(said, "ready") {
		t.Errorf("no socket: exit %d, %s", code, said)
	}
	if code, said := started(t, "ready", kill, args...); code != 1 || !strings.Contains(said, "the server died: signal: killed") {
		t.Errorf("killed: exit %d, %s", code, said)
	}
	connect := func(cancel func(), _ string) { // the first run left its socket behind
		if conn, err := net.Dial("unix", dir+"/own"); err != nil {
			t.Error(err)
		} else {
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			if said, _ := io.ReadAll(conn); !strings.Contains(string(said), "may ask nothing") {
				t.Errorf("a stranger got %q", said)
			}
		}
		cancel()
	}
	if code, said := started(t, "ready", connect, args...); code != 0 || !strings.Contains(said, "stopped: ") {
		t.Errorf("told to stop: exit %d, %s", code, said)
	}
}
