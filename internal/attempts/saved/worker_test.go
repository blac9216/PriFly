package saved

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/workspaces"
)

// sender is a line with the real command to send through it.
type sender struct {
	*line
	home, exe, dir string
}

func worker(t *testing.T, more ...attempts.Kind) *sender {
	t.Helper()
	l := &sender{serve(t, more...), t.TempDir(), filepath.Join(t.TempDir(), "prifly-worker"), ""}
	l.dir = filepath.Join(l.base, tid("att", 1))
	build := exec.Command("go", "build", "-o", l.exe, "github.com/blac9216/PriFly/cmd/prifly-worker")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return l
}

// shows reports whether b holds the secret, as it is or in the usual forms.
func (l *sender) shows(b []byte) bool {
	return bytes.Contains(b, l.secret) || bytes.Contains(b, []byte(base64.StdEncoding.EncodeToString(l.secret))) || bytes.Contains(b, []byte(hex.EncodeToString(l.secret)))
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
	if all := out.String() + bad.String(); l.shows([]byte(all)) {
		t.Error("the output shows the secret")
	} else if strings.ContainsFunc(all, func(r rune) bool { return r != '\n' && r != '\t' && (r < ' ' || r > '~') }) {
		t.Errorf("the output is not plain: %q", all)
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
		if err := json.Unmarshal(b, &m); err != nil || i.Mode() != 0o600 || l.shows(b) {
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
	l.expect(t, 3, `{"outcome":"rejected","reason":"not_allowed","command_id":"blocker","published_sequence":2,"generation":7}`, "send", "blocker", l.body(t, blockedBy("a")))
	l.expect(t, 5, unknown, "status", l.ids(t)["blocker"])
	l.expect(t, 0, accepted, "status", l.ids(t)["context_request"])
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

// instead answers in the server's place.
func (l *sender) instead(t *testing.T, answer func(channel.Request) string) {
	l.stop()
	n, err := channel.Listen(l.base, tid("att", 1))
	if err != nil {
		t.Fatal(err)
	}
	l.stop = func() { n.Close() }
	go func() {
		for c, err := n.Accept(); err == nil; c, err = n.Accept() {
			var q channel.Request
			_ = json.NewDecoder(c).Decode(&q)
			_, _ = io.WriteString(c, answer(q))
			c.Close()
		}
	}()
}

// The same message gives the same bytes, and any other has others.
func TestOnlyTheSameMessageHasTheSameID(t *testing.T) {
	l := worker(t)
	l.turn = make(chan bool, 20) // so many commands run at the same moment
	sent := make(chan string, 20)
	l.instead(t, func(q channel.Request) string {
		files, _ := filepath.Glob(filepath.Join(l.home, ".prifly-worker", "*.json"))
		if !slices.ContainsFunc(files, func(f string) bool { b, _ := os.ReadFile(f); return bytes.Equal(b, q.Message) }) {
			t.Error("it was sent before it was saved")
		}
		procs, _ := filepath.Glob("/proc/[0-9]*")
		procs = slices.DeleteFunc(procs, func(p string) bool { exe, _ := os.Readlink(p + "/exe"); return exe != l.exe })
		for _, p := range procs {
			args, _ := os.ReadFile(p + "/cmdline")
			env, _ := os.ReadFile(p + "/environ")
			if l.shows(args) || l.shows(env) {
				t.Error("its arguments or its environment show the secret")
			}
		}
		if len(procs) == 0 {
			t.Error("the command isn't running")
		}
		sent <- string(q.Message)
		return accepted
	})
	other, _ := json.Marshal(channel.Credentials{Secret: l.secret, Identity: l.db.Who(t, 2)})
	one, two, all := l.body(t, `1`), l.body(t, `22`), map[string]bool{}
	for n, args := range [][]string{{"-number", "1", "send", "progress", one}, {"-number", "2", "send", "progress", one}, {"-number", "1", "send", "progress", two},
		{"-status", "completed", "send", "result", one}, {"-status", "incomplete", "send", "result", one}, {"-credentials", l.body(t, string(other)), "-number", "1", "send", "progress", one}} {
		for range 20 {
			go l.run(t, args...)
		}
		for range 20 {
			all[<-sent] = true // each with its command ID
		}
		if len(all) != n+1 {
			t.Fatalf("%v: %d sent for %d messages", args, len(all), n+1)
		}
	}
}

// The command shows no control character. It calls a cut answer unknown, and one that comes too late.
func TestTheCommandTrustsNoAnswer(t *testing.T) {
	l := worker(t)
	doc := l.body(t, `1`)
	for _, reply := range []string{``, `{"outcome":"rele`, `{}`, `{"outcome":"done"}`, `{"outcome":"released","reason":"` + strings.Repeat("x", 200<<10) + `"}`} {
		l.instead(t, func(channel.Request) string { return reply })
		l.expect(t, 1, ``, "-status", "incomplete", "send", "result", doc)
	}
	l.instead(t, func(channel.Request) string {
		return "{\"outcome\":\"rejected\",\"reason\":\"\\u001b[2J\u009b\u202e\U0001f600\"}\n"
	})
	l.expect(t, 3, `{"outcome":"rejected","reason":"\u001b[2J\u009b\u202e\ud83d\ude00"}`, "-status", "incomplete", "send", "result", doc)
	l.restart(t)
	l.keeper.during = func() { time.Sleep(time.Second) }
	l.expect(t, 1, ``, "-wait", "500ms", "-status", "incomplete", "send", "result", doc)
	if saved, _ := l.saved(t); saved != l.ids(t)["result"] {
		t.Fatal("it isn't accepted once the command has gone")
	}
	l.expect(t, 0, final, "-status", "incomplete", "send", "result", doc)
}

func TestWrongUseSendsNothing(t *testing.T) {
	l := worker(t)
	doc := l.body(t, `1`)
	for _, args := range [][]string{{}, {"status"}, {"status", ""}, {"status", "a", "b"}, {"send", "result"}, {"send", "result", doc}, {"-status", "done", "send", "result", doc}, {"send", "progress", doc}, {"-number", "-1", "send", "progress", doc}, {"send", "blockers", doc},
		{"-number", "1", "send", "blocker", doc}, {"-status", "completed", "send", "blocker", doc}, {"ask", "blocker", doc}, {"send", "blocker", doc, doc}, {"-x"}} {
		l.expect(t, 64, ``, append([]string{"-credentials", "/none"}, args...)...)
	}
	for _, body := range []string{l.body(t, `{ `), l.body(t, `"`+strings.Repeat("x", 64<<10)+`"`), "/none\x1b[2J\u009b"} {
		l.expect(t, 65, ``, "send", "contract_error", body)
	}
	l.expect(t, 65, ``, "-credentials", "/none", "send", "contract_error", doc)
	l.expect(t, 65, ``, "-kept", "here", "send", "contract_error", doc)
	if help, _ := exec.Command(l.exe, "-h").CombinedOutput(); strings.Count(string(help), workspaces.GivenAt+"/socket") != 1 || strings.Count(string(help), workspaces.GivenAt+"/credentials") != 1 || !strings.Contains(string(help), "45s") {
		t.Errorf("its defaults are others: %s", help)
	}
	if len(l.ids(t)) != 0 || len(l.delivered)+len(l.why) != 0 {
		t.Error("something was kept or sent:", l.ids(t), l.delivered, l.why)
	}
	l.expect(t, 0, accepted, "send", "contract_error", l.body(t, `"`+strings.Repeat("<", 60<<10)+`"`))
}

// The command holds no database code.
func TestTheCommandHoldsNoDatabase(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "github.com/blac9216/PriFly/cmd/prifly-worker").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range strings.Fields(string(out)) {
		if p == "database/sql" || strings.Contains(p, "sqlite") || strings.HasSuffix(p, "internal/store") {
			t.Errorf("it links %s", p)
		}
	}
}

// An attempt runs as another user. It reaches both only through what is mounted for it.
func TestAnotherUserNeedsTheMount(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can start the command as another user")
	}
	l := worker(t)
	far, err := os.MkdirTemp("", "worker") // t.TempDir's own parent admits this user only
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(far)
	exe := filepath.Join(far, "prifly-worker")
	if err := errors.Join(os.Chmod(far, 0o755), exec.Command("cp", l.exe, exe).Run(), os.Chmod(exe, 0o755)); err != nil {
		t.Fatal(err)
	}
	folder, err := os.Open(l.dir)
	file, err2 := os.Open(l.dir + "/credentials")
	if err := errors.Join(err, err2); err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	defer file.Close()
	const socket, credentials = "/proc/self/fd/3/socket", "/proc/self/fd/4" // the open folder and file stand for the mounts
	for _, c := range []struct {
		socket, credentials string
		want                int
	}{{socket, credentials, 5}, {l.dir + "/socket", credentials, 1}, {socket, l.dir + "/credentials", 65}} {
		cmd := exec.Command(exe, "-socket", c.socket, "-credentials", c.credentials, "status", tid("cmd", 9))
		cmd.ExtraFiles, cmd.Dir = []*os.File{folder, file}, "/"
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 23456, Gid: 23456}}
		l.turn <- true
		out, _ := cmd.CombinedOutput()
		<-l.turn
		if cmd.ProcessState.ExitCode() != c.want {
			t.Errorf("%s, %s: exit %d, %s", c.socket, c.credentials, cmd.ProcessState.ExitCode(), out)
		}
	}
}
