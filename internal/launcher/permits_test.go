//go:build linux

package launcher

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
)

var other = strings.Repeat("2b", 32)

func refused(err error, call string) bool {
	e, ok := err.(*Error)
	return ok && e.Outcome == Refused && e.Call == call && e.Err != nil
}

func TestPermitIsUsedOnce(t *testing.T) {
	p := Permits(t.TempDir())
	e := fake(t, func(w http.ResponseWriter, _ *http.Request) {
		if _, err := os.Stat(string(p) + "/" + id + ".used"); err != nil {
			t.Errorf("the start was sent before its permit was used: %v", err)
		}
		w.WriteHeader(204)
	})
	start := func(attempt, id string, want error) {
		t.Helper()
		if err := e.StartOnce(context.Background(), p, attempt, id); !errors.Is(err, want) || (err == nil) != (want == nil) || err != nil && !refused(err, "start") {
			t.Errorf("%s: want %v, got %v", attempt, want, err)
		}
	}
	start("a1", id, ErrNoPermit)
	for _, bad := range [][2]string{{"", id}, {"a1", "one"}, {"a1", "../" + id}, {"a1", id + ".used"}} {
		if !refused(p.Grant(bad[0], bad[1]), "permit") {
			t.Errorf("%q was granted", bad)
		}
		start(bad[0], bad[1], ErrNoPermit)
	}
	if err := p.Grant("a1", id); err != nil {
		t.Fatal(err)
	}
	start("a2", id, ErrNoPermit)
	start("", id, ErrNoPermit)
	start("a1", other, ErrNoPermit)
	if e.sent() != "" {
		t.Errorf("sent %s", e.sent())
	}
	var all sync.WaitGroup // many at once
	for range 20 {
		all.Go(func() {
			if err := e.StartOnce(context.Background(), p, "a1", id); err != nil && !errors.Is(err, ErrUsed) {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if !refused(p.Grant("a1", id), "permit") || !refused(p.Grant("a2", id), "permit") {
		t.Error("a permit was given twice")
	}
	start("a1", id, ErrUsed)
	if e.sent() != "POST /v1.52/containers/"+id+"/start\n" {
		t.Errorf("sent %s", e.sent())
	}
}

// The launcher ends without a trace after it saved the use, before or after the engine took the start.
func TestNoSecondStartAfterACrash(t *testing.T) {
	cut := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	for name, want := range map[string]int{"before it is sent": 0, "before the reply": 1} {
		p := Permits(t.TempDir())
		e := fake(t, cut)
		if want == 0 {
			os.Rename(e.engine, e.engine+"x") // nothing listens
		}
		if err := errors.Join(p.Grant("a1", id), e.StartOnce(context.Background(), p, "a1", id)); err == nil {
			t.Errorf("%s: no error", name)
		}
		os.Rename(e.engine+"x", e.engine)
		again := &Client{e.engine, e.seen, e.limit, e.proof} // as after a restart: only the folder is left
		if err := again.StartOnce(context.Background(), p, "a1", id); !errors.Is(err, ErrUsed) || strings.Count(e.sent(), "\n") != want {
			t.Errorf("%s: got %v after %q", name, err, e.sent())
		}
	}
}

func TestUnreadablePermitsStartNothing(t *testing.T) {
	e := fake(t, status(204, ""))
	for name, spoil := range map[string]func(dir string) error{
		"no folder":        os.RemoveAll,
		"a file":           func(dir string) error { return errors.Join(os.RemoveAll(dir), os.WriteFile(dir, nil, 0o600)) },
		"permit unread":    func(dir string) error { return errors.Join(os.Remove(dir+"/"+id), os.Mkdir(dir+"/"+id, 0o700)) },
		"permit cut short": func(dir string) error { return os.Truncate(dir+"/"+id, 0) },
		"use is a link":    func(dir string) error { return os.Symlink(dir+"/x", dir+"/"+id+".used") },
	} {
		p := Permits(t.TempDir() + "/p")
		if err := errors.Join(os.Mkdir(string(p), 0o700), p.Grant("a1", id), spoil(string(p))); err != nil {
			t.Fatal(err)
		}
		for _, attempt := range []string{"a1", ""} {
			if err := e.StartOnce(context.Background(), p, attempt, id); !refused(err, "start") || e.sent() != "" {
				t.Errorf("%s: got %v after %q", name, err, e.sent())
			}
		}
	}
}

// notSaved starts with a permit whose use can't be saved.
func notSaved(t *testing.T, p Permits) {
	t.Helper()
	e := fake(t, status(204, ""))
	if err := e.StartOnce(context.Background(), p, "a1", id); !refused(err, "start") || !strings.Contains(err.Error(), "can't be saved") || e.sent() != "" {
		t.Errorf("got %v after %q", err, e.sent())
	}
}

func TestUseThatCannotBeMade(t *testing.T) {
	long := t.TempDir() // the permit's path gets the 4095 bytes that Linux takes, so with ".used" it is too long
	for len(long) < 4030 {
		long += "/" + strings.Repeat("x", min(200, 4030-len(long)-1))
	}
	if err := errors.Join(os.MkdirAll(long, 0o700), Permits(long).Grant("a1", id)); err != nil {
		t.Fatal(err)
	}
	notSaved(t, Permits(long))
}

func TestWhatIsNotFlushed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can open every folder")
	}
	p := Permits(t.TempDir())
	if err := errors.Join(p.Grant("a1", id), os.Chmod(string(p), 0o300)); err != nil { // files can be made in it, but it can't be opened
		t.Fatal(err)
	}
	defer os.Chmod(string(p), 0o700)
	notSaved(t, p)
	if err := p.Grant("a1", other); err == nil || err.(*Error).Outcome != Unknown || err.(*Error).Call != "permit" { // it may still allow a start
		t.Errorf("got %v", err)
	}
}
