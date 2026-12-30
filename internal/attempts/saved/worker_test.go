package saved

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/workspaces"
)

// sender is a line with the real command to send through it.
type sender struct {
	*line
	home, exe, dir string
}

func worker(t *testing.T) *sender {
	t.Helper()
	l := &sender{serve(t), t.TempDir(), filepath.Join(t.TempDir(), "prifly-worker"), ""}
	l.dir = filepath.Join(l.base, tid("att", 1))
	build := exec.Command("go", "build", "-o", l.exe, "github.com/blac9216/PriFly/cmd/prifly-worker")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return l
}

// run runs the real command, and returns its answer and its exit code.
func (l *sender) run(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(l.exe, append([]string{"-socket", l.dir + "/socket", "-credentials", l.dir + "/credentials"}, args...)...)
	cmd.Env = []string{"HOME=" + l.home}
	var out, bad bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bad
	l.turn <- true
	_ = cmd.Run()
	<-l.turn
	if all := out.String() + bad.String(); strings.Contains(all, string(l.secret)) || strings.Contains(all, "secret\":") {
		t.Fatal("the output shows the secret")
	}
	return strings.TrimSpace(out.String()), cmd.ProcessState.ExitCode()
}

func (l *sender) body(t *testing.T, s string) string {
	t.Helper()
	f := filepath.Join(l.home, fmt.Sprintf("%d.json", len(s)))
	if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// ids are the command IDs of the messages kept, with their kinds.
func (l *sender) ids(t *testing.T) map[string]string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(l.home, ".prifly-worker", "*"))
	ids := map[string]string{}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		i, _ := os.Stat(f)
		var m attempts.Message
		if err := json.Unmarshal(b, &m); err != nil || i.Mode() != 0o600 || bytes.Contains(b, l.secret) {
			t.Fatal(f, i.Mode(), err)
		}
		ids[string(m.Kind)] = m.CommandID
	}
	return ids
}

func (l *sender) expect(t *testing.T, code int, want string, args ...string) {
	t.Helper()
	got, exit := l.run(t, args...)
	for kind, id := range l.ids(t) {
		got = strings.ReplaceAll(got, id, kind)
	}
	if _, id, found := strings.Cut(got, `"id":"`); found {
		got = strings.ReplaceAll(got, id[:36], "atb")
	}
	if got != want || exit != code {
		t.Fatalf("%v: %s, exit %d; want %s, exit %d", args, got, exit, want, code)
	}
}

const (
	pending = `{"outcome":"unresolved","command_id":"result","next":"` + again + `","published_sequence":2,"generation":7}`
	final   = `{"outcome":"released","command_id":"result","changed":{"kind":"attempt_binding","id":"atb","revision":2},"published_sequence":3,"generation":7}`
)

func TestAWorkerSendsEachKindAndItsResult(t *testing.T) {
	l := worker(t)
	doc := l.body(t, `{"a": 1}`)
	l.expect(t, 0, accepted, "-number", "2", "send", "progress", doc)
	l.expect(t, 0, accepted, "send", "context_request", doc)
	l.expect(t, 0, accepted, "send", "contract_error", doc)
	l.expect(t, 3, `{"outcome":"rejected","reason":"not_allowed","provisional":true}`, "send", "blocker", doc)
	l.gone = true
	l.expect(t, 3, `{"outcome":"rejected","reason":"not_running","command_id":"result","published_sequence":2,"generation":7}`, "-status", "completed", "send", "result", doc)
	l.gone = false
	l.db.Port.Fail.Store(new(context.CancelFunc))
	l.expect(t, 4, pending, "-status", "completed", "send", "result", doc)
	l.keeper.broken = "Accept"
	l.expect(t, 5, unknown, "-status", "completed", "send", "result", doc)
	l.keeper.broken = ""
	l.works(t)
	l.expect(t, 0, final, "-status", "completed", "send", "result", doc)
	l.expect(t, 0, final, "-status", "completed", "send", "result", doc) // as after a lost answer
	if cmd, _ := l.saved(t); cmd != l.ids(t)["result"] {
		t.Fatal("another result is saved")
	}
}

// The command calls a cut answer unknown.
func TestTheCommandTrustsNoAnswer(t *testing.T) {
	l := worker(t)
	doc := l.body(t, `1`)
	for reply, want := range map[string]struct {
		out  string
		code int
	}{
		``: {``, 1}, `{"outcome":"rele`: {``, 1}, `{}`: {``, 1}, `{"outcome":"done"}`: {``, 1},
		`{"outcome":"released","reason":"` + strings.Repeat("x", 200<<10) + `"}`: {``, 1}, "silence": {``, 1},
	} {
		l.stop()
		n, err := channel.Listen(l.base, tid("att", 1))
		if err != nil {
			t.Fatal(err)
		}
		l.stop = func() { n.Close() }
		go func() {
			if c, err := n.Accept(); err == nil {
				_, _ = bufio.NewReader(c).ReadString('\n')
				if reply == "silence" {
					_, _ = io.Copy(io.Discard, c) // until the command goes
				}
				_, _ = io.WriteString(c, reply)
				c.Close()
			}
		}()
		l.expect(t, want.code, want.out, "-wait", "2s", "-status", "incomplete", "send", "result", doc)
	}
	before := l.ids(t)["result"]
	l.restart(t)
	l.expect(t, 0, final, "-status", "incomplete", "send", "result", doc)
	if l.ids(t)["result"] != before {
		t.Fatal("a lost answer led to a new ID")
	}
}

func TestWrongUseSendsNothing(t *testing.T) {
	l := worker(t)
	doc := l.body(t, `1`)
	for _, args := range [][]string{{}, {"send", "result"}, {"send", "result", doc}, {"-status", "done", "send", "result", doc}, {"send", "progress", doc}, {"send", "blockers", doc},
		{"-number", "1", "send", "blocker", doc}, {"-status", "completed", "send", "blocker", doc}, {"ask", "blocker", doc}, {"send", "blocker", doc, doc}, {"-x"}} {
		l.expect(t, 64, ``, append([]string{"-credentials", "/none"}, args...)...)
	}
	for _, body := range []string{l.body(t, `{ `), l.body(t, `"`+strings.Repeat("x", 64<<10)+`"`), "/none"} {
		l.expect(t, 65, ``, "send", "contract_error", body)
	}
	l.expect(t, 65, ``, "-credentials", "/none", "send", "contract_error", doc)
	l.expect(t, 65, ``, "-kept", "here", "send", "contract_error", doc)
	if help, _ := exec.Command(l.exe, "-h").CombinedOutput(); strings.Count(string(help), workspaces.GivenAt+"/socket") != 1 || strings.Count(string(help), workspaces.GivenAt+"/credentials") != 1 {
		t.Errorf("it looks elsewhere: %s", help)
	}
	if len(l.ids(t)) != 0 || len(l.delivered)+len(l.why) != 0 {
		t.Error("something was kept or sent:", l.ids(t), l.delivered, l.why)
	}
	l.expect(t, 0, accepted, "send", "contract_error", l.body(t, `"`+strings.Repeat("<", 60<<10)+`"`))
}
