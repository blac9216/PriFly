//go:build linux

package codeintel

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestMain is the test, or a stand-in for Serena if a script of world says so.
func TestMain(m *testing.M) {
	if os.Getenv("STANDIN") == "" {
		os.Exit(m.Run())
	}
	standin()
}

// standin does what a pattern asks for. It tells its log what it hears. As the real tools were seen to, it finds uses only in
// the folders that were there when it started, and says nothing about others.
func standin() {
	known, _ := filepath.Glob("[a-z]")
	fmt.Fprintf(os.Stderr, "started %q %q\n", os.Args[1:], os.Environ())
	in := lines(os.Stdin)
	for in.Scan() {
		fmt.Fprintf(os.Stderr, "heard %.300s\n", in.Bytes())
		var m message
		var p struct {
			Name      string
			Arguments struct {
				Pattern string
				Name    string `json:"name_path"`
			}
		}
		_ = json.Unmarshal(in.Bytes(), &m)
		_ = json.Unmarshal(m.Params, &p)
		say := func(format string, args ...any) {
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,`+format+"}\n", append([]any{m.ID}, args...)...)
		}
		switch what, rest, _ := strings.Cut(p.Arguments.Pattern, " "); {
		case m.ID == nil, m.Method == "subscriptions/listen": // never answered for good
		case m.Method == "initialize":
			say(`"result":{"instructions":"call restart_language_server"}`)
		case m.Method == "tools/list" && strings.Contains(string(m.Params), "none"):
			say(`"result":{}`)
		case m.Method == "tools/list":
			say(`"result":{"nextCursor":"more","tools":[{"name":"find_symbol","inputSchema":{"maximum":12345678901234567890}},{"name":"rename_symbol"},{"name":"restart_language_server"},{"name":"find_symbols"},{"name":7}]}`)
		case p.Name == restart:
			known, _ = filepath.Glob("[a-z]")
			say(`"result":{"content":[],"isError":%t}`, len(known) == 0)
		case what == "write": // somebody changes the tree meanwhile
			if err := os.WriteFile(rest, []byte("package b // changed\n"), 0o600); err != nil {
				panic(err)
			}
			say(`"result":{"content":[]}`)
		case p.Name == "find_referencing_symbols":
			found := map[string]bool{}
			for _, dir := range known {
				files, _ := filepath.Glob(dir + "/*.go")
				for _, f := range files {
					if b, _ := os.ReadFile(f); strings.Contains(string(b), "a."+p.Arguments.Name+"()") {
						found[f] = true
					}
				}
			}
			raw, _ := json.Marshal(found)
			say(`"result":{"content":[],"structuredContent":{"result":%q}}`, raw)
		case what == "die":
			os.Exit(3)
		case what == "hang":
			fmt.Print(rest)
			_ = (&exec.Cmd{Path: "/bin/sleep", Args: []string{"sleep", "30"}, Stdout: os.Stdout}).Run() // this child holds the output too
		case what == "raw":
			say("%s", rest)
		default:
			raw, _ := json.Marshal(p.Name + " " + p.Arguments.Pattern)
			say(`"result":{"content":[{"type":"text","text":%s}],"isError":false}`, raw)
		}
	}
}

// running is an attempt's go-between.
type running struct {
	*world
	in    io.WriteCloser
	out   *bufio.Scanner
	log   bytes.Buffer
	ended chan error
	asked int
	on    *state // what the last answer rests on
}

func start(t *testing.T, writes bool) *running {
	w := &running{world: made(t)}
	w.repository()
	tree := Tree{Dir: w.dir, Home: w.home, Writes: writes, Commit: map[bool]string{false: w.one}[writes]}
	r, in := io.Pipe()
	out, o := io.Pipe()
	w.in, w.out, w.ended = in, lines(out), make(chan error, 1)
	t.Cleanup(func() { // the next test writes scripts, and no process may be starting meanwhile
		in.Close()
		out.Close()
		for range w.ended {
		}
	})
	go func() {
		defer close(w.ended)
		w.ended <- Serve(t.Context(), tree, r, o, &w.log)
		r.Close()
		o.Close()
	}()
	return w
}

var restsOn = regexp.MustCompile(`,?\{"text":("This answer rests on (?:[^"\\]|\\.)*"),"type":"text"\}`)

// ask returns the whole next line, without what it rests on. The ID is left out of it only if it is the right one.
func (w *running) ask(method, params string) string {
	w.asked++
	id := fmt.Sprintf([]string{`"id":%d,`, `"id":"%d",`}[w.asked%2], 100+w.asked) // as a number and as a text
	fmt.Fprintf(w.in, `{"jsonrpc":"2.0",%s"method":%q,"params":%s}`+"\n", id, method, params)
	w.out.Scan() // there is no text after the end
	w.on = nil
	got := strings.Replace(w.out.Text(), id, "", 1)
	if found := restsOn.FindStringSubmatch(got); found != nil {
		var says string
		_ = json.Unmarshal([]byte(found[1]), &says)
		_ = json.Unmarshal([]byte(strings.TrimPrefix(says, "This answer rests on ")), &w.on)
	}
	return restsOn.ReplaceAllString(got, "")
}

func (w *running) find(pattern string) string {
	raw, _ := json.Marshal(pattern)
	return w.ask("tools/call", fmt.Sprintf(`{"name":"find_symbol","arguments":{"pattern":%s}}`, raw))
}

func TestWhoMayCallWhat(t *testing.T) {
	for _, writes := range []bool{false, true} {
		w := start(t, writes)
		may := map[string]bool{"find_symbol": true, "get_diagnostics_for_file": true, "rename_symbol": writes, "replace_content": writes}
		for _, name := range []string{"find_symbol", "get_diagnostics_for_file", "rename_symbol", "replace_content", "restart_language_server", "execute_shell_command",
			"find_symbols", "find_symbo", "Find_symbol", " find_symbol", "find-symbol", ""} {
			want := `{"jsonrpc":"2.0","result":{"content":[{"text":"\"` + name + `\" isn't a tool of this job","type":"text"}],"isError":true}}`
			if may[name] {
				want = `{"jsonrpc":"2.0","result":{"content":[{"type":"text","text":"` + name + ` x"}],"isError":false}}`
			}
			if got := w.ask("tools/call", `{"name":"`+name+`","arguments":{"pattern":"x"}}`); got != want {
				t.Errorf("%v: %s, want %s", writes, got, want)
			}
		}
		if got := w.ask("tools/list", `{"cursor":"c"}`); got != `{"jsonrpc":"2.0","result":{"tools":[{"name":"find_symbol","inputSchema":{"maximum":12345678901234567890}}`+map[bool]string{true: `,{"name":"rename_symbol"}`}[writes]+`],"nextCursor":"more"}}` {
			t.Error(got)
		}
		// Go takes the last of two names, however it is spelled, and Python the one that is spelled right.
		if got := w.ask("tools/call", `{"name":"execute_shell_command","Name":"find_symbol","_meta":{},"arguments":{"pattern":"x"}}`); !strings.Contains(got, "find_symbol x") || strings.Contains(w.end(nil), "shell_command") {
			t.Error("another tool was called:", got)
		}
	}
}

// end closes the go-between and returns what the stand-in heard. The go-between has to end with an error that says want.
func (w *running) end(want []string) string {
	w.Helper()
	w.in.Close()
	select {
	case err := <-w.ended:
		if (err != nil) != (want != nil) {
			w.Errorf("it ended with %.400v, want %q", err, want)
		}
		for _, part := range want {
			if !strings.Contains(fmt.Sprint(err), part) {
				w.Errorf("it ended with %.400v, want %q", err, part)
			}
		}
	case <-time.After(20 * time.Second):
		w.Fatal("it doesn't end")
	}
	return w.log.String()
}

func TestWhatPassesThrough(t *testing.T) {
	t.Setenv("SOME_TOKEN", "secret")
	w := start(t, true)
	for _, method := range []string{"server/discover", "subscriptions/listen", "resources/read", "tools/lists", "Ping", "notifications/initialized", ""} {
		if got := w.ask(method, "{}"); got != `{"jsonrpc":"2.0","error":{"code":-32601,"message":"not here"}}` {
			t.Errorf("%s: %s", method, got)
		}
	}
	if got := w.ask("initialize", `{"protocolVersion":"v","capabilities":{"roots":{}}}`); got != `{"jsonrpc":"2.0","result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"prifly-worker","version":"1"}}}` {
		t.Error(got)
	}
	for _, method := range []string{"notifications/initialized", "notifications/cancelled", "tools/call", "tools/list", "notifications/roots/list_changed"} {
		fmt.Fprintf(w.in, `{"jsonrpc":"2.0","method":%q,"params":{"name":"rename_symbol"}}`+"\n", method)
	}
	if got := w.ask("ping", `{}`); !strings.Contains(got, `"result":{"content"`) {
		t.Error(got)
	}
	long := strings.Repeat("größe <&> \u2028", 200_000)
	raw, _ := json.Marshal("find_symbol " + long)
	if got := w.find(long); got != `{"jsonrpc":"2.0","result":{"content":[{"type":"text","text":`+string(raw)+`}],"isError":false}}` {
		t.Errorf("%d bytes: %.300s", len(got), got)
	}
	if got := w.find(`raw "result":{"content":[],"structuredContent":{"a":1}}`); !strings.HasPrefix(got, `{"jsonrpc":"2.0","result":{"content":[],"isError":false,"structuredContent":{"a":1,"rests_on":{"commit":"`+w.one+`"`) {
		t.Error(got)
	}
	if got := w.find(`raw "error":{"code":1,"message":"no such thing"}`); !strings.Contains(got, `no such thing`) || !strings.Contains(got, `"isError":true`) {
		t.Error(got)
	}
	heard := w.end(nil)
	for _, want := range []string{`"--project" "` + w.dir + `" "--context" "ide"`, `heard {"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n",
		`"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"prifly-worker","version":"1"}}}`} {
		if strings.Count(heard, want) != 1 {
			t.Errorf("not once %s: %.3000s", want, heard)
		}
	}
	if n := strings.Count(heard, "heard "); n != 6 || strings.Contains(heard, "secret") {
		t.Errorf("Serena heard %d messages: %.3000s", n, heard)
	}
}

func TestSerenaRefuses(t *testing.T) {
	for _, method := range []string{"initialize", "ping", "tools/list"} {
		r, _, out := faked(`{"id":1,"error":{"code":1}}`)
		if err := r.answer(t.Context(), []byte(`{"id":5,"method":"`+method+`"}`)); err != nil || out.String() != `{"jsonrpc":"2.0","id":5,"error":{"code":1}}`+"\n" {
			t.Errorf("%s: %s %v", method, out, err)
		}
	}
	r, _, _ := faked(`{"id":1,"result":{}}`)
	if r.out, _ = os.Open(os.DevNull); r.answer(t.Context(), []byte(`{"id":5,"method":"ping"}`)) == nil { // open for reading only
		t.Error("an answer that can't be written is no error")
	}
}

func TestALostAnswerEndsIt(t *testing.T) {
	if patience != 10*time.Second || longest != 135*time.Second {
		t.Error("other limits:", patience, longest)
	}
	defer func(p, l time.Duration) { patience, longest = p, l }(patience, longest)
	patience, longest = 3*time.Second, time.Hour // with -race a program takes a second longer to end
	w := start(t, false)
	fmt.Fprintln(w.in, `{"id":1,"method":"tools/call","params":{"name":"find_symbol","arguments":{"pattern":"hang"}}}`+strings.Repeat("\n"+`{"id":2,"method":"ping"}`, 50))
	w.end([]string{"no answer", "the harness had ended, and it still ran after 3s", "killed"})
	longest = 5 * time.Second
	w = start(t, false)
	w.find("x")
	time.Sleep(longest + time.Second) // the limit is for each question
	w.end(nil)
	for pattern, want := range map[string][]string{
		"die":                             {"serena gave no answer", "exit status 3"},
		"hang":                            {"no answer", "it had not finished an answer after 5s", "killed"},
		"hang no JSON\n":                  {`serena said "no JSON"`, "nobody could ask any more, and it still ran after 3s", "killed"},
		`raw "result":null`:               {"that is no answer"},
		`raw "result":{}`:                 {"no content"},
		`raw "result":{"content":null}`:   {"no content"},
		`raw "result":{"content":"text"}`: {"no content"},
		`raw "result":"text"`:             {"that is no answer"},
	} {
		w := start(t, false)
		if got := w.find(pattern); got != "" {
			t.Errorf("%s: an answer came from nowhere: %s", pattern, got)
		}
		w.end(want)
	}
	for _, line := range []string{"no JSON", `{"id":1,"method":"tools/call"}`, `{"id":1,"method":"tools/list","params":"none"}`, strings.Repeat("x", 32<<20+1)} {
		w := start(t, false)
		go fmt.Fprintln(w.in, line)
		if w.out.Scan() {
			t.Errorf("%.80s: an answer came from nowhere: %s", line, w.out.Text())
		}
		w.end([]string{""})
	}
}
