package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// selfSignaler is priflyd's stderr under test. Its first write is the startup
// line, which mainImpl prints only after registering its handler, so it then
// signals this process; a signal mainImpl does not handle kills the test binary.
type selfSignaler struct {
	strings.Builder
	sig syscall.Signal
}

func (w *selfSignaler) Write(p []byte) (int, error) {
	if w.Len() == 0 {
		_ = syscall.Kill(os.Getpid(), w.sig)
	}
	return w.Builder.Write(p)
}

func TestMainImplHandlesSignalsAndExitCodes(t *testing.T) {
	done := func(context.Context) error { return nil }
	failing := func(context.Context) error { return errors.New("hook failed") }
	for _, tc := range []struct {
		sig  syscall.Signal
		hook func(context.Context) error
		code int
		want string
	}{
		{syscall.SIGTERM, done, 0, "priflyd stopped cleanly\n"},
		{syscall.SIGINT, done, 0, "priflyd stopped cleanly\n"},
		{syscall.SIGTERM, failing, 1, "priflyd shutdown error: hook failed\n"},
	} {
		w := &selfSignaler{sig: tc.sig}
		if code := mainImpl(w, tc.hook); code != tc.code || !strings.HasSuffix(w.String(), tc.want) {
			t.Errorf("%v: exit %d, stderr %q; want %d, suffix %q", tc.sig, code, w.String(), tc.code, tc.want)
		}
	}
}

func TestTheArgumentIsTheSettingsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"dir": "/d", "owner_socket": "/o", "work_socket": "/w", "owner_user": 7, "owner_actor": "a", "storage": "https://s", "bucket": "b", "region": "r", "key_file": "/k", "short": "/s", "actor": "act_0000000000000000000000000000000c", "litestream": "/l"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := program([]string{file}, io.Discard); err != nil || p.Dir != "/d" || p.Every != 10*time.Minute {
		t.Error(err)
	}
	for _, args := range [][]string{nil, {file, file}, {file + "x"}} {
		if _, err := program(args, io.Discard); err == nil {
			t.Errorf("it starts with %q", args)
		}
	}
}
