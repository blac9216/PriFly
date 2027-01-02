package artifacts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestTheStatusShowsWhatWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		s := Watch(u)
		shows := func(want string) {
			t.Helper()
			got := ""
			for _, one := range s.Waiting() {
				until := max(0, time.Until(one.Until).Round(10*time.Second))
				got += fmt.Sprintln(one.Command, one.Digest == digest([]byte("x")), until, one.Why != "", one.Until.IsZero())
			}
			if got != want {
				t.Fatalf("%q, not %q", got, want)
			}
		}
		w.takes = 2 * time.Second
		w.fails = func(key string, at time.Duration) int {
			shows("") // while a round runs
			return map[bool]int{true: 503}[key == "a/"+digest([]byte("x")) && at < 20*time.Second]
		}
		ctx, stop := context.WithCancel(context.Background())
		done, asked := make(chan error), atomic.Bool{}
		put := func(ctx context.Context, command, body string) {
			p, err := Of{s, command}.Put(ctx, "text/"+body, []byte(body), func(context.Context) error { asked.Store(true); return nil })
			if err == nil && p.Digest != digest([]byte(body)) {
				err = errors.New("another file's proof")
			}
			done <- err
		}
		go put(ctx, "cmd_0", "x")
		go put(context.Background(), "cmd_1", "x")
		later(time.Second)
		shows("")
		for n := 0; n < 60 && len(s.Waiting()) == 0; n++ {
			later(time.Second)
		}
		shows("cmd_0 true 30s true false\ncmd_1 true 30s true false\n")
		late, leaves := context.WithCancel(context.Background())
		go put(late, "cmd_3", "x")
		go put(context.Background(), "cmd_1", "y") // it goes on
		synctest.Wait()
		shows("cmd_0 true 30s true false\ncmd_1 true 30s true false\ncmd_3 true 30s true false\n")
		u.OnPause(digest([]byte("y")), errors.New("held"), time.Time{})
		shows("cmd_0 true 30s true false\ncmd_1 true 30s true false\ncmd_1 false 0s true true\ncmd_3 true 30s true false\n")
		u.OnPause(digest([]byte("y")), errors.New("it goes on"), time.Now())
		stop()
		leaves()
		if a, b := <-done, <-done; !errors.Is(a, context.Canceled) || !errors.Is(b, context.Canceled) {
			t.Fatal(a, b)
		}
		shows("cmd_1 true 30s true false\n")
		u.OnPause(digest([]byte("x")), errors.New("held"), time.Time{})
		shows("cmd_1 true 0s true true\n")
		u.OnPause(digest([]byte("x")), errors.New("it goes on"), time.Now())
		shows("")
		u.OnPause(digest([]byte("x")), errors.New("tried again now"), time.Now())
		if err := errors.Join(<-done, <-done); err != nil || !asked.Load() {
			t.Fatal(err, "asked:", asked.Load())
		}
		shows("")
		w.fails = func(string, time.Duration) int { return 0 }
		u.OnPause(digest([]byte("z")), errors.New("held"), time.Time{}) // no command waits for it now
		go put(context.Background(), "cmd_4", "z")
		synctest.Wait()
		shows("cmd_4 false 0s true true\n")
		if err := <-done; err != nil || !slices.Equal(slices.Sorted(slices.Values(w.types)), []string{"text/x", "text/y", "text/z"}) {
			t.Error(err, w.types)
		}
	})
}

// The uploads say it themselves, whatever ends or holds a round.
func TestTheStatusShowsWhatIsHeld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		s, body := Watch(u), []byte("x")
		inOrder := func() { // with the owner's answer
			tells := u.OnPause
			u.OnPause = func(digest string, why error, until time.Time) {
				if until.IsZero() && u.mu.TryLock() {
					u.mu.Unlock()
					t.Error("allowed before the hold is told")
				}
				tells(digest, why, until)
			}
		}
		inOrder()
		put := func(ctx context.Context, s *Waits, command string) {
			go Of{s, command}.Put(ctx, "text/plain", body, yes)
			synctest.Wait()
		}
		shows := func(what string, s *Waits, left time.Duration, why string, commands ...string) {
			t.Helper()
			got := []string{}
			for _, one := range s.Waiting() {
				if got = append(got, one.Command); !strings.Contains(one.Why, why) || one.Until.IsZero() != (left == 0) || left > 0 && time.Until(one.Until) != left {
					t.Errorf("%s: %+v", what, one)
				}
			}
			if !slices.Equal(got, commands) {
				t.Errorf("%s: %q wait, want %q", what, got, commands)
			}
		}
		w.takes = 5 * time.Second
		ctx, stop := context.WithCancel(t.Context())
		put(ctx, s, "cmd_0")
		all, leave := context.WithCancel(t.Context())
		put(all, s, "cmd_1")
		later(time.Second)
		stop()
		synctest.Wait()
		shows("the command that sent it ended", s, 30*time.Second, "has ended: create a/", "cmd_1")
		says := func(status int) { // while uploads read it
			w.mu.Lock()
			defer w.mu.Unlock()
			w.fails = func(string, time.Duration) int { return status }
		}
		says(400)
		later(time.Minute)
		put(all, s, "cmd_2")
		shows("a final answer", s, 0, "400", "cmd_1", "cmd_2")
		leave()
		synctest.Wait()
		shows("every command has ended", s, 0, "")
		put(t.Context(), s, "cmd_4")
		shows("a new command for the held file", s, 0, "400", "cmd_4")
		if len(w.holds) != 1 {
			t.Error("the owner hears of it once:", w.holds)
		}

		u = w.uploads()
		s = Watch(u)
		inOrder()
		u.KeepHeld(digest(body), errors.New("stopped before PriFly started"))
		put(t.Context(), s, "cmd_3")
		shows("held after a restart", s, 0, "before PriFly started", "cmd_3")
		says(503)
		if err := u.Allow(digest(body)); err != nil {
			t.Error(err)
		}
		synctest.Wait()
		shows("allowed", s, 0, "")
		for n := 0; n < 60 && len(s.Waiting()) == 0; n++ {
			later(time.Second)
		}
		if got := s.Waiting(); len(got) != 1 || got[0].Until.IsZero() || !strings.Contains(got[0].Why, "503") {
			t.Errorf("it is tried again, and paused: %+v", got)
		}
	})
}

func TestCancelledUploads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		s := Watch(u)
		w.fails = func(string, time.Duration) int { return 403 }
		done := map[string]chan error{}
		for _, id := range []string{"cmd_1", "cmd_2", "cmd_1"} {
			if done[id] == nil {
				done[id] = make(chan error, 2)
			}
			go func() {
				_, err := Of{s, id}.Put(context.Background(), "text/plain", []byte("x"), yes)
				done[id] <- err
			}()
		}
		synctest.Wait()
		if s.Cancel("cmd_3") || !s.Cancel("cmd_1") {
			t.Error("the wrong command")
		}
		var end *Cancelled
		if err := <-done["cmd_1"]; !errors.As(err, &end) || len(done["cmd_2"]) != 0 {
			t.Error(err)
		}
		if synctest.Wait(); len(done["cmd_1"]) != 1 || !s.Cancel("cmd_1") {
			t.Fatal("one caller's upload goes on, or the command is forgotten before its end is over")
		}
		end.Over()
		errors.As(<-done["cmd_1"], &end)
		if end.Over(); s.Cancel("cmd_1") {
			t.Error("its end is over")
		}
		gone, stop := context.WithCancel(context.Background())
		stop()
		if _, err := (Of{s, "cmd_4"}).Put(gone, "text/plain", []byte("x"), yes); err != context.Canceled {
			t.Error("its caller has gone:", err)
		}
		if s.Cancel("cmd_2"); !errors.As(<-done["cmd_2"], &end) {
			t.Error("the second")
		}
	})
}
