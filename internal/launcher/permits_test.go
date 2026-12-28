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
		if err := e.StartOnce(context.Background(), p, attempt, id); !errors.Is(err, want) || (err == nil) != (want == nil) {
			t.Errorf("%s: want %v, got %v", attempt, want, err)
		}
	}
	start("a1", id, ErrNoPermit)
	for _, bad := range [][2]string{{"", id}, {"a1", "one"}, {"a1", "../" + id}, {"a1", id + ".used"}} {
		if p.Grant(bad[0], bad[1]) == nil {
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
	if p.Grant("a1", id) == nil || p.Grant("a2", id) == nil {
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
		again := &Client{e.engine, e.seen, e.limit} // as after a restart: only the folder is left
		if err := again.StartOnce(context.Background(), p, "a1", id); !errors.Is(err, ErrUsed) || strings.Count(e.sent(), "\n") != want {
			t.Errorf("%s: got %v after %q", name, err, e.sent())
		}
	}
}

func TestUnreadablePermitsStartNothing(t *testing.T) {
	e := fake(t, status(204, ""))
	for name, spoil := range map[string]func(dir string){
		"no folder":          func(dir string) { os.RemoveAll(dir) },
		"a file":             func(dir string) { os.RemoveAll(dir); os.WriteFile(dir, nil, 0o600) },
		"permit unread":      func(dir string) { os.Remove(dir + "/" + id); os.Mkdir(dir+"/"+id, 0o700) },
		"permit cut short":   func(dir string) { os.Truncate(dir+"/"+id, 0) },
		"use can't be saved": func(dir string) { os.Symlink("/nonexistent/x", dir+"/"+id+".used") },
	} {
		p := Permits(t.TempDir() + "/p")
		if err := errors.Join(os.Mkdir(string(p), 0o700), p.Grant("a1", id)); err != nil {
			t.Fatal(err)
		}
		spoil(string(p))
		if err := e.StartOnce(context.Background(), p, "a1", id); err == nil || e.sent() != "" {
			t.Errorf("%s: got %v after %q", name, err, e.sent())
		}
	}
}
