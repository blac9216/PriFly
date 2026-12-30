//go:build linux && herdr

package saved

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/herdr"
)

// TestMain also makes this binary the launcher that a pane runs: it starts a Worker, which is a shell script, and
// gives it nothing of the pane's but the terminal. It stands in for a container, and isolates nothing.
func TestMain(m *testing.M) {
	if len(os.Args) != 4 || os.Args[1] != "launch" {
		os.Exit(m.Run())
	}
	cmd := exec.Command("/bin/sh", "-c", os.Args[3])
	cmd.Dir, cmd.Env = os.Args[2], []string{"HOME=" + os.Args[2]}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	_ = cmd.Run()
}

// These tests need the pinned server, which tests/herdr/test-real.sh starts on $PRIFLY_TEST_HERDR_SOCKET.
func TestAPaneEndsNoAttempt(t *testing.T) {
	l := worker(t)
	self, _ := os.Executable()
	c := herdr.New(os.Getenv("PRIFLY_TEST_HERDR_SOCKET"), uint32(os.Getuid()))
	l.body(t, `{"a": 1}`) // 8.json
	until := func(what string, look func() (string, bool)) {
		t.Helper()
		last, ok := look()
		for end := time.Now().Add(20 * time.Second); !ok; last, ok = look() {
			if time.Now().After(end) {
				t.Fatalf("not in 20 seconds: %s, but %s", what, last)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	// start runs script in a pane, and returns its launcher.
	start := func(script string) (p herdr.Program) {
		t.Helper()
		script = `send() { ` + l.exe + ` -socket ` + l.dir + `/socket -credentials ` + l.dir + `/credentials "$@"; }; ` + script
		argv := []string{self, "launch", l.home, script}
		given := func(n int) func(string) bool { return func(s string) bool { return s == argv[n] } }
		started, err := c.Start(ctx, herdr.Allowed{Path: self, Args: []func(string) bool{given(1), given(2), given(3)}}, argv, "attempt 1")
		if err != nil {
			t.Fatal(err)
		}
		until("a first reading", func() (string, bool) {
			first, o, ok := c.Recognize(ctx, started)
			p = first
			return o.Reason, ok
		})
		return p
	}
	shows := func(p herdr.Program, text string) (all string) {
		t.Helper()
		until(text, func() (string, bool) {
			s, _, err := c.ReadPane(ctx, p)
			all = strings.ReplaceAll(string(s), "\n", "") // the pane wraps its lines
			return fmt.Sprint(all, err), strings.Contains(all, text)
		})
		return all
	}
	ends := func(p herdr.Program) {
		t.Helper()
		until("its end", func() (string, bool) { o := c.Observe(ctx, p); return o.Reason, o.State == herdr.StateEnded })
		if ended, err := l.Ended(ctx, tid("att", 1)); ended || err != nil {
			t.Fatal("the attempt has a published result, or nobody knows:", err)
		}
	}
	// A pane that is killed, and one that says that it is done, leave the attempt without a result.
	p := start(`read go`)
	_ = syscall.Kill(p.Process.PID, syscall.SIGKILL)
	ends(p)
	p = start(`echo completed; echo '` + final + `'; sleep 2`)
	shows(p, final)
	ends(p)

	// The Worker sends the same until it knows that its result is released. Readers see it only then.
	l.db.Port.Fail.Store(new(context.CancelFunc))
	l.turn <- true // from here on the server may use all of l
	p = start(`env; ls -l /proc/self/fd; send -number 1 send progress 8.json
		until send -status completed send result 8.json; do sleep 0.1; done; sleep 2`)
	if all := shows(p, `"outcome":"unresolved"`); strings.Contains(all, "HERDR") || strings.Contains(all, "socket:") || !strings.Contains(all, "HOME=") || !strings.Contains(all, "/dev/pts/") {
		t.Errorf("the Worker was given more than its terminal: %s", all)
	}
	<-l.turn
	if command, _ := l.saved(t); command != "" {
		t.Error("readers see a result that is not published:", command)
	}
	l.works(t)
	l.turn <- true
	id := l.ids(t)["result"]
	shows(p, `"outcome":"released","command_id":"`+id)
	until("its end", func() (string, bool) { o := c.Observe(ctx, p); return o.Reason, o.State == herdr.StateEnded })
	<-l.turn
	if command, raw := l.saved(t); command != id || !strings.Contains(string(raw), `{"a":1}`) || !slices.Equal(l.delivered, []string{"progress"}) {
		t.Errorf("saved %s %s, delivered %v", command, raw, l.delivered)
	}
}
