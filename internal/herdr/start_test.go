//go:build linux

package herdr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

// good holds HerdR 0.9.5's replies, without the members the client does not read.
var good = map[string]string{
	"ping":             `{"id":"ping","result":{"type":"pong","version":"0.9.5","protocol":22}}`,
	"workspace.create": `{"id":"workspace.create","result":{"tab":{"tab_id":"w2:t1","workspace_id":"w2"}}}`,
	"layout.apply":     `{"id":"layout.apply","result":{"layout":{"workspace_id":"w2","root":{"pane_id":"w2:p2","command":["/bin/x","a <b>"]}}}}`,
}

// requests holds the bytes of a whole start, one line for each call.
var requests = []string{
	`{"id":"ping","method":"ping","params":{}}`,
	`{"id":"workspace.create","method":"workspace.create","params":{"cwd":"/","focus":false,"label":"one"}}`,
	`{"id":"layout.apply","method":"layout.apply","params":{"focus":false,"root":{"command":["/bin/x","a \u003cb\u003e"],"cwd":"/","type":"pane"},"tab_id":"w2:t1"}}`,
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// start runs Start against a fake server, which answers as good does except that fault answers method at.
// prepare may change the client or its socket first. The last result is what the server received.
func start(at string, fault func(net.Conn), prepare func(*Client), argv ...string) (started Started, e *Error, sent string) {
	sent = serve(at, fault, func(c *Client) {
		prepare(c)
		allowed := Allowed{"/bin/x", []func(string) bool{func(arg string) bool { return arg[0] != '-' }}}
		var err error
		started, err = c.Start(context.Background(), allowed, argv, "one")
		e, _ = err.(*Error)
	})
	return started, e, sent
}

// serve runs use with a client of the fake server, and returns what the server received.
func serve(at string, fault func(net.Conn), use func(*Client)) string {
	dir := must(os.MkdirTemp("", "h")) // t.TempDir can pass the 107 bytes a socket's path may have
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	server := must(net.Listen("unix", socket))
	must(0, os.Chmod(socket, 0o600))
	received := make(chan string)
	go func() {
		all := ""
		for conn, err := server.Accept(); err == nil; conn, err = server.Accept() {
			buf := make([]byte, 4096) // less than a long request, so that one can be cut off
			n, _ := conn.Read(buf)
			line := string(buf[:n])
			all += line
			if method := strings.Split(line+`""""`, `"`)[3]; fault != nil && method == at {
				fault(conn)
			} else {
				io.WriteString(conn, good[method]+seen[method]+"\n")
			}
			conn.Close()
		}
		received <- all
	}()
	c := New(socket, uint32(os.Getuid()))
	c.limit = 2 * time.Second
	use(c)
	server.Close()
	return <-received
}

func TestStartSendsTheseBytes(t *testing.T) {
	var last Process // each call finds another server, so the one that took the last call must be returned
	started, err, sent := start("", nil, func(c *Client) {
		c.inspect = func(pid int) (Process, []string, error) {
			last = Process{last.PID + 1, "boot 5"}
			return last, nil, nil
		}
	}, "/bin/x", "a <b>")
	if err != nil || !reflect.DeepEqual(started, Started{"w2", "w2:p2", []string{"/bin/x", "a <b>"}, Process{3, "boot 5"}}) || sent != strings.Join(requests, "\n")+"\n" {
		t.Errorf("got %v, %v after\n%s", started, err, sent)
	}
}

func TestPins(t *testing.T) {
	pins := fmt.Sprintf(`(?m)^HERDR_VERSION=%s\s.*\nHERDR_PROTOCOL=%d\n(#.*\n)*HERDR_SHA256=%s$`, regexp.QuoteMeta(Version), Protocol, Digest)
	if !regexp.MustCompile(pins).Match(must(os.ReadFile("../../scripts/qualification/early/launcher/env.sh"))) {
		t.Errorf("env.sh does not pin %s, %d and %s", Version, Protocol, Digest)
	}
}

func say(s string) func(net.Conn) { return func(c net.Conn) { io.WriteString(c, s) } }

type fault struct {
	at, name string
	answer   func(net.Conn)
	want     Outcome
}

func badReplies(at, reply string, unusable Outcome) []fault {
	return []fault{
		{at, "dropped before the reply", say(""), Unknown},
		{at, "dropped during the reply", say(reply[:40]), Unknown},
		{at, "dropped before the newline", say(reply), Unknown},
		{at, "late", func(c net.Conn) { time.Sleep(2500 * time.Millisecond); say(reply + "\n")(c) }, Unknown},
		{at, "endless", func(c net.Conn) { io.Copy(c, must(os.Open("/dev/zero"))) }, Unknown},
		{at, "too long", say(reply + strings.Repeat(" ", replyLimit) + "\n"), Unknown},
		{at, "another call's error", say(`{"id":"x","error":{"code":"no"}}` + "\n"), unusable},
		{at, "HerdR's own timeout", say(`{"id":"` + at + `","error":{"code":"timeout"}}` + "\n"), unusable},
		{at, "error", say(`{"id":"` + at + `","error":{"code":"no"}}` + "\n"), Refused},
	}
}

func TestBadReplies(t *testing.T) {
	var faults []fault
	for at, reply := range good {
		unusable := Unknown
		if at == "ping" {
			unusable = Refused // it changes nothing, so only the server is refused
		}
		faults = append(faults, badReplies(at, reply, unusable)...)
		for _, change := range [][2]string{{`{`, `[`}, {`"id":"`, `"id":"x`}, {"0.9.5", "0.9.6"}, {"22", "23"}, {"result", "other"},
			{`"w2"`, `""`}, {"w2:t1", ""}, {"w2:p2", ""}, {`"w2",`, `"w3",`}, {"a <b>", "a"}} {
			if changed := strings.Replace(reply, change[0], change[1], 1); changed != reply {
				faults = append(faults, fault{at, changed, say(changed + "\n"), unusable})
			}
		}
	}
	_, err, _ := start("layout.apply", say(""), func(*Client) {}, "/bin/x", strings.Repeat("a", replyLimit))
	if err == nil || err.Call != "layout.apply" || err.Outcome != Unknown || !strings.Contains(err.Error(), "write") || strings.Contains(err.Error(), "aa") {
		t.Errorf("dropped during the request: %v", err)
	}
	for _, f := range faults {
		t.Run(f.at+" "+f.name, func(t *testing.T) {
			t.Parallel()
			started, err, sent := start(f.at, f.answer, func(*Client) {}, "/bin/x", "a <b>")
			calls := slices.IndexFunc(requests, func(r string) bool { return strings.HasPrefix(r, `{"id":"`+f.at) }) + 1
			if err == nil || err.Call != f.at || err.Outcome != f.want || started.PaneID != "" || strings.Count(sent, "\n") != calls {
				t.Fatalf("got %v, %v after\n%s", started, err, sent)
			}
			if err.ShellMayRemain != (calls == 3 || calls == 2 && f.want == Unknown) || (err.WorkspaceID == "w2") != (calls == 3) || strings.Contains(err.Error(), "<b>") {
				t.Errorf("what is left behind, or an argument in the error: %v", err)
			}
		})
	}
}

func TestRefusedBeforeAnyRequest(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))    // a collection would close, and so hide, a connection left open
	start("", nil, func(*Client) {}, "/bin/x", "a <b>") // Go opens files of its own at the first use of a network
	open := len(must(os.ReadDir("/proc/self/fd")))
	chmod := func(up string, mode os.FileMode) func(*Client) {
		return func(c *Client) { must(0, os.Chmod(filepath.Join(c.socket, up), mode)) }
	}
	for _, refused := range []struct {
		why     string
		prepare func(*Client)
	}{
		{"/s is not a private socket", chmod(".", 0o666)},
		{"/s is not a private socket", chmod(".", 0o755)},
		{"is not a private directory", chmod("..", 0o710)},
		{"is not a private directory", chmod("..", 0o701)},
		{"/link is not a private socket", func(c *Client) {
			must(0, os.Symlink(c.socket, filepath.Dir(c.socket)+"/link"))
			c.socket = filepath.Dir(c.socket) + "/link"
		}},
		{"/link is not a private directory", func(c *Client) {
			must(0, os.Symlink(".", filepath.Dir(c.socket)+"/link"))
			c.socket = filepath.Dir(c.socket) + "/link/s"
		}},
		{"/s is not a private socket", func(c *Client) { must(0, os.Remove(c.socket)); must(0, os.WriteFile(c.socket, nil, 0o600)) }},
		{"not a clean path", func(c *Client) { c.socket = filepath.Dir(c.socket) + "/./s" }},
		{"is not a private directory", func(c *Client) { c.dirOwner++ }},
		{"/s is not a private socket", func(c *Client) { c.socketOwner++ }},
		{"is not run by user", func(c *Client) { c.serverUser++ }},
		{"cannot be identified: unreadable", func(c *Client) {
			c.inspect = func(int) (Process, []string, error) { return Process{}, nil, errors.New("unreadable") }
		}},
		{"cannot be identified", func(c *Client) { // it runs in a PID namespace that this one cannot see
			c.inspect = func(int) (Process, []string, error) { return Process{}, nil, nil }
		}},
	} {
		_, err, sent := start("", nil, refused.prepare, "/bin/x", "a <b>")
		if err == nil || err.Outcome != Refused || err.Call != "ping" || !strings.Contains(err.Error(), refused.why) || sent != "" {
			t.Errorf("%s: %v after %q", refused.why, err, sent)
		}
	}
	if now := len(must(os.ReadDir("/proc/self/fd"))); now > open {
		t.Errorf("%d files or connections left open", now-open)
	}
	for _, argv := range [][]string{nil, {"/bin/x"}, {"/bin/y", "a"}, {"/bin/x", "-a"}, {"/bin/x", "a", "b"}, {"/bin/x", "a\x00"}, {"/bin/x", "\xff"}} {
		if _, err, sent := start("", nil, func(*Client) {}, argv...); err == nil || err.Outcome != Refused || err.Call != "allowlist" || sent != "" {
			t.Errorf("%q: %v after %q", argv, err, sent)
		}
	}
	is := func(want string) func(string) bool { return func(arg string) bool { return arg == want } }
	two := Allowed{"/x", []func(string) bool{is("a"), is("b")}}
	if two.check([]string{"/x", "a", "b"}) != nil || two.check([]string{"/x", "b", "b"}) == nil || two.check([]string{"/x", "a", "a"}) == nil || (Allowed{Path: "x"}).check([]string{"x"}) == nil {
		t.Error("an argument is not checked by its own rule, or a relative path is allowed")
	}
}
