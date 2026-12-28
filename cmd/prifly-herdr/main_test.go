//go:build linux

package main

import (
	"context"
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

func TestRefused(t *testing.T) {
	for _, c := range []struct {
		want string
		code int
		args []string
	}{{"usage: ", 2, []string{"x"}}, {"not HerdR 0.9.5's", 1, []string{os.Args[0], t.TempDir()}}} {
		code, said := started(t, c.want, func(func(), string) {}, c.args...)
		if code != c.code || !strings.Contains(said, c.want) || strings.Contains(said, "ready") {
			t.Errorf("%q: exit %d, %s", c.args, code, said)
		}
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
		_, id, _ := strings.Cut(strings.TrimSpace(said), ", process ")
		if pid, err := strconv.Atoi(id); err != nil || pid < 2 || syscall.Kill(pid, syscall.SIGKILL) != nil {
			t.Errorf("nothing to kill: %s", said)
		}
	}
	if code, said := started(t, "ready", kill, program, dir); code != 1 || !strings.Contains(said, "the server died: signal: killed") {
		t.Errorf("killed: exit %d, %s", code, said)
	}
	if code, said := started(t, "ready", func(cancel func(), _ string) { cancel() }, program, dir); code != 0 || !strings.Contains(said, "stopped: ") {
		t.Errorf("told to stop: exit %d, %s", code, said)
	}
}
