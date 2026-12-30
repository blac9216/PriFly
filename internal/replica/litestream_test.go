package replica

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This test program is also the Litestream that the tests start. It does what the file "does" in its directory says.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "killed" { // PriFly itself, which starts the program and is killed
		sum, _ := digest(os.Args[0])
		if _, err := Start(context.Background(), Setup{Program: os.Args[0], SHA256: sum, Dir: os.Args[2], Log: os.Stderr, Door: http.NotFoundHandler()}); err != nil {
			panic(err)
		}
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	if len(os.Args) < 2 || os.Args[1] != "replicate" {
		os.Exit(m.Run())
	}
	os.WriteFile("ran", []byte(strings.Join(os.Args[2:], " ")+"\n"+strings.Join(os.Environ(), "\n")), 0o600)
	switch does, _ := os.ReadFile("does"); string(does) {
	case "end":
		os.Exit(1)
	case "hang":
		time.Sleep(time.Hour)
	}
	if resp, err := http.Get(os.Getenv("PRIFLY_DOOR")); err == nil {
		os.WriteFile("answer", []byte(resp.Status), 0o600)
	}
	if _, err := net.Listen("unix", os.Getenv("PRIFLY_SOCKET")); err != nil {
		panic(err)
	}
	time.Sleep(time.Hour)
}

func setup(t *testing.T) (Setup, func(string)) {
	self, _ := os.Executable()
	sum, err := digest(self)
	dir, err2 := os.MkdirTemp("", "ls") // short, for the socket
	if err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return Setup{Program: self, SHA256: sum, Dir: dir, Database: "/d/factory.db", Bucket: "b", Prefix: "db/1/", Client: "litestream", Secret: "for the door", Log: io.Discard,
		Door: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) })}, func(s string) { os.WriteFile(filepath.Join(dir, "does"), []byte(s), 0o600) }
}

func TestLitestreamGetsItsSetupAndNothingElse(t *testing.T) {
	t.Setenv("AWS_SECRET_ACCESS_KEY", "the storage's key")
	s, _ := setup(t)
	l, err := Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	ran, _ := os.ReadFile(filepath.Join(s.Dir, "ran"))
	want := []string{"-config " + s.Dir + "/litestream.yml", "HOME=" + s.Dir, "PRIFLY_SOCKET=" + s.Dir + "/l.sock", "PRIFLY_DATABASE=/d/factory.db", "PRIFLY_BUCKET=b", "PRIFLY_PREFIX=db/1",
		"PRIFLY_DOOR=" + l.at, "LITESTREAM_ACCESS_KEY_ID=litestream", "LITESTREAM_SECRET_ACCESS_KEY=for the door"}
	if string(ran) != strings.Join(want, "\n") {
		t.Errorf("it ran with %s", ran)
	}
	settings, _ := os.ReadFile(filepath.Join(s.Dir, "litestream.yml"))
	if !bytes.Contains(settings, []byte("retention:\n  enabled: false")) || !bytes.Contains(settings, []byte("sign-payload: true")) || !bytes.Contains(settings, []byte("part-size: 256MiB")) || bytes.Contains(settings, []byte("door\"")) {
		t.Errorf("%s", settings)
	}
	if answer, _ := os.ReadFile(filepath.Join(s.Dir, "answer")); string(answer) != "418 I'm a teapot" {
		t.Errorf("the door answered the program %q", answer)
	}
	_, approved := Settings()
	if program, with := l.Digests(); program != s.SHA256 || with != approved {
		t.Errorf("it says that it runs %s with %s", program, with)
	}
	if _, with := (&Litestream{Setup: Setup{Config: "another"}}).Digests(); with == approved {
		t.Error("other settings pass for the approved ones")
	}
	if l.Wait != 100*time.Second {
		t.Errorf("without a limit of the caller's, a start may take %s", l.Wait)
	}
	if host, _, _ := net.SplitHostPort(strings.TrimPrefix(l.at, "http://")); !net.ParseIP(host).IsLoopback() {
		t.Errorf("the door is at %s", l.at)
	}
	if err := l.Stop(); err != nil {
		t.Error(err)
	}
	if _, err := http.Get(l.at); err == nil {
		t.Error("the door is still open")
	}
	if _, err := net.Dial("unix", l.socket()); err == nil {
		t.Error("the program still runs")
	}
	s.SHA256 = Pinned
	if _, err := Start(t.Context(), s); err == nil {
		t.Error("another program was started")
	}
}

func TestTheProgramIsComparedAtEveryStart(t *testing.T) {
	s, _ := setup(t)
	self := s.Program
	s.Program = filepath.Join(s.Dir, "litestream")
	if err := os.Symlink(self, s.Program); err != nil {
		t.Fatal(err)
	}
	l, err := Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	end := func() { l.stop(); <-l.ended }
	end()
	if err := l.run(t.Context()); err != nil {
		t.Fatal("the same program didn't start again:", err)
	}
	end()
	os.Remove(s.Program)
	if err := os.WriteFile(s.Program, []byte("#!/bin/sh\ntouch other\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := l.run(t.Context()); err == nil || !strings.Contains(err.Error(), "not the approved "+s.SHA256) {
		t.Error("a changed program:", err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "other")); err == nil {
		t.Error("the changed program ran")
	}
}

// check-register-pins.sh compares the same row with the storage probe's pin.
func TestPinnedIsTheRegistersProgram(t *testing.T) {
	register, err := os.ReadFile("../../docs/reference/source-register.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for line := range strings.Lines(string(register)) {
		if strings.HasPrefix(line, "| Litestream (") && strings.Contains(line, "executable SHA-256") {
			if rows++; !strings.Contains(line, "`litestream` executable SHA-256 `"+Pinned+"`") {
				t.Errorf("the register's row names another program than %s: %s", Pinned, line)
			}
		}
	}
	if rows != 1 {
		t.Errorf("the register has %d rows for the program", rows)
	}
}

func TestAProgramThatDoesNotListen(t *testing.T) {
	for _, what := range []string{"end", "hang"} {
		s, does := setup(t)
		does(what)
		s.Wait = 300 * time.Millisecond // the caller has no limit of its own
		if _, err := Start(t.Context(), s); err == nil || errors.Is(err, context.DeadlineExceeded) != (what == "hang") {
			t.Error(what, err)
		}
		ran, _ := os.ReadFile(filepath.Join(s.Dir, "ran"))
		_, door, _ := strings.Cut(string(ran), "PRIFLY_DOOR=")
		if door, _, _ = strings.Cut(door, "\n"); door == "" {
			t.Error("it never ran")
		} else if _, err := http.Get(door); err == nil {
			t.Error(what, "left the door open")
		}
	}
}

func TestTheProgramEndsWithPriFly(t *testing.T) {
	s, _ := setup(t)
	if out, err := exec.Command(s.Program, "killed", s.Dir).CombinedOutput(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("%v: %s", err, out)
	}
	socket := filepath.Join(s.Dir, "l.sock")
	if _, err := os.Stat(socket); err != nil {
		t.Fatal("it never listened:", err)
	}
	for range 100 {
		if _, err := net.Dial("unix", socket); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the program outlives PriFly")
}
