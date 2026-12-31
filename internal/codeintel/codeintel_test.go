//go:build linux

package codeintel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// world is a tree, and the tools and the private folder of an attempt.
type world struct {
	*testing.T
	dir, bin, home string
	one, two       string // its commits, once it is a repository: two renames a.Old to a.New, and has a new folder that uses it
}

func made(t *testing.T) *world {
	w := &world{T: t, dir: t.TempDir(), bin: t.TempDir(), home: t.TempDir()}
	t.Setenv("PATH", w.bin+":"+os.Getenv("PATH"))
	if real := os.Getenv("PRIFLY_TEST_SERENA"); real != "" && strings.HasSuffix(t.Name(), "/real") {
		t.Setenv("PATH", real+":"+os.Getenv("PATH"))
		return w
	}
	w.says("serena", "Serena 2.1.0")
	w.says("gopls", "golang.org/x/tools/gopls v0.25.0")
	w.says("go", "go1.27.5")
	w.says("git", "git version 2.43.0")
	return w
}

// repository makes the tree one, at commit one. The real Git answers from here on.
func (w *world) repository() {
	os.Remove(filepath.Join(w.bin, "git"))
	commits := strings.Fields(w.sh(`printf 'module example.com/fix\n\ngo 1.27\n' >go.mod; printf '*.log\nz.go\n' >.gitignore; git init -q; mkdir a b
		commit() { printf 'package a\n\nfunc '$1'() {}\n' >a/a.go; user b $1 >b/b.go; git add --all; git -c user.name=t -c user.email=t@example.com commit -qm $1; git rev-parse HEAD; }
		commit Old; mkdir c; user c New >c/c.go; commit New; git checkout -q HEAD~`))
	w.one, w.two = commits[0], commits[1]
}

// sh runs a script in the tree. "user d New" prints a Go file of package d that uses a.New.
func (w *world) sh(script string) string {
	w.Helper()
	c := exec.Command("sh", "-ec", `user() { printf 'package '$1'\n\nimport "example.com/fix/a"\n\nfunc init() { a.'$2'() }\n'; }; `+script)
	c.Dir = w.dir
	out, err := c.CombinedOutput()
	if err != nil {
		w.Fatal(err, string(out))
	}
	return strings.TrimSpace(string(out))
}

// says puts a script for a tool in front of all others, which names this version.
func (w *world) says(tool, version string) {
	w.Helper()
	text := fmt.Sprintf("#!/bin/sh\n[ \"$1\" = start-mcp-server ] && STANDIN=1 exec '%s' \"$@\"\necho '%s'\n", os.Args[0], version)
	if err := os.WriteFile(filepath.Join(w.bin, tool), []byte(text), 0o700); err != nil {
		w.Fatal(err)
	}
}

func TestOnlyTheAdmittedVersions(t *testing.T) {
	for _, c := range [][]string{{"serena", "Serena 2.1.1", "Serena 2.1.0.1", "Serena 2.1.0rc1", "Serena 2.1", "serena 2.1.0", "Serena 2x1.0", ""},
		{"gopls", "golang.org/x/tools/gopls v0.25.01", "golang.org/x/tools/gopls v0.25.0-pre.1", "golang.org/x/tools/gopls (devel)", "v0.25.0"},
		{"go", "go1.27.50", "go1.27.5.1", "go1.27.4", "go1.27", "go1.27.5 X:nocoverageredesign"},
		{"git", "git version 3.0", "git version 20.1", "git version 2", "a git version 2.43.0"}} {
		for _, version := range c[1:] {
			w := made(t)
			w.says(c[0], version)
			_, err := open(t.Context(), Tree{Dir: w.dir, Home: w.home})
			if !errors.Is(err, ErrProfile) || !strings.Contains(err.Error(), fmt.Sprintf("tool: %s says %q", c[0], version)) || strings.Count(err.Error(), " says ") != 1 {
				t.Errorf("%s: %v", version, err)
			}
		}
	}
	w := made(t)
	w.says("go", "go1.27.6")
	w.says("git", "git version 2.43.0'; echo no >&2; exit 1; '")
	t.Setenv("PATH", w.bin) // so gopls, which goes now, isn't anywhere else
	if err := os.Remove(filepath.Join(w.bin, "gopls")); err != nil {
		t.Fatal(err)
	}
	_, err := open(t.Context(), Tree{Dir: w.dir, Home: w.home})
	for _, want := range []string{"tool: git says", "status 1: no", "tool: go says", "tool: gopls says", "executable file not found"} {
		if !errors.Is(err, ErrProfile) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "serena") {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestTheSettings(t *testing.T) {
	w := made(t)
	path := os.Getenv("PATH")
	for _, name := range []string{"SOME_TOKEN", "HTTPS_PROXY", "SERENA_USAGE_REPORTING", "GOFLAGS", "GOPROXY", "XDG_CONFIG_HOME", "GIT_DIR", "GOMODCACHEX"} {
		t.Setenv(name, "secret")
	}
	read := []any{"search_for_pattern", "get_symbols_overview", "find_symbol", "find_referencing_symbols", "find_implementations", "find_declaration", "get_diagnostics_for_file"}
	write := []any{"rename_symbol", "replace_symbol_body", "insert_after_symbol", "insert_before_symbol", "replace_content"}
	for modules, tools := range map[string][]any{"": read, "/modules": slices.Concat(read, write)} {
		t.Setenv("GOMODCACHE", modules)
		r, err := open(t.Context(), Tree{Dir: w.dir, Home: w.home, Writes: modules != ""})
		if err != nil {
			t.Fatal(err)
		}
		env := []string{"HOME=" + w.home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "SERENA_USAGE_REPORTING=false", "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOTOOLCHAIN=local", "PATH=" + path}
		if modules != "" {
			env = append(env, "GOMODCACHE="+modules)
		}
		says, err := r.run(t.Context(), nil, "/usr/bin/env")
		if got := strings.Split(says, "\n"); err != nil || !reflect.DeepEqual(got, env) {
			t.Errorf("%q %v", got, err)
		}
		if in, err := r.run(t.Context(), nil, "/bin/pwd"); err != nil || in != w.dir {
			t.Errorf("the tools run in %q: %v", in, err)
		}
		raw, err := os.ReadFile(filepath.Join(w.home, ".serena/serena_config.yml"))
		want := map[string]any{"language_backend": "LSP", "agent_interface": "tools", "web_dashboard": false, "web_dashboard_open_on_launch": false, "gui_log_window": false,
			"base_modes": []any{}, "default_modes": []any{}, "projects": []any{}, "tool_timeout": 120.0, "token_count_estimator": "CHAR_COUNT",
			"fixed_tools": append(slices.Clone(tools), "restart_language_server"), "project_serena_folder_location": filepath.Join(w.home, "project")}
		var got map[string]any
		if err := errors.Join(err, json.Unmarshal(raw, &got)); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%v %v", got, err)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(w.home, ".config/go/telemetry/mode")); err != nil || string(raw) != "off" {
		t.Errorf("%s %v", raw, err)
	}
	for home, dir := range map[string]string{w.dir: w.dir, w.dir + "/home": w.dir, w.dir + "/a/../..home": w.dir, "home": w.dir, "": w.dir, "../home": "."} {
		if _, err := open(t.Context(), Tree{Dir: dir, Home: home}); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("%q was taken: %v", home, err)
		}
	}
	if left, err := os.ReadDir(w.dir); err != nil || len(left) > 0 {
		t.Error(left, err)
	}
	if _, err := open(t.Context(), Tree{Dir: w.dir, Home: w.dir + "-home"}); err != nil {
		t.Error(err)
	}
}

// faked returns a go-between whose Serena says this, and what it and the harness hear.
func faked(said string) (r *relay, asked, out *bytes.Buffer) {
	asked, out = new(bytes.Buffer), new(bytes.Buffer)
	return &relay{serena: struct {
		io.Writer
		io.Closer
	}{Writer: asked}, out: out, said: lines(strings.NewReader(said))}, asked, out
}

func TestWhatSerenaSaysMeanwhile(t *testing.T) {
	long := `{"text":"` + strings.Repeat("größe <&> ", 2_600_000) + `"}` // 30 of the 32 MiB that a line may have
	r, asked, out := faked(strings.Repeat(`{"id":0,"result":{}}
{"id":"1","result":{}}
{"id":10,"result":{}}
{"id":1,"method":"roots/list"}
{"id":"q","method":"x"}
{"id":23,"method":"x"}
{"method":"notifications/message","params":[1]}
`, 3) + `{"id":1,"result":` + long + `}
{"id":1,"result":{"late":1}}
{"id":2,"error":{"code":1}}
{"id":2,"result":{"late":1}}
{"id":3,"result":{}}
`)
	for i, want := range []string{long, `{"code":1}`, "{}"} {
		if m, err := r.ask("some/thing", json.RawMessage(`{"a":1}`)); err != nil || string(m.Result)+string(m.Error) != want || (m.Error != nil) != (i == 1) {
			t.Errorf("answer %d: %.80s %s %v", i+1, m.Result, m.Error, err)
		}
	}
	refused, question := "", `{"jsonrpc":"2.0","id":%d,"method":"some/thing","params":{"a":1}}`+"\n"
	for _, id := range []string{"1", `"q"`, "23"} {
		refused += `{"jsonrpc":"2.0","id":` + id + `,"error":{"code":-32601,"message":"not here"}}` + "\n"
	}
	if got := asked.String(); got != fmt.Sprintf(question+"%s"+question+question, 1, strings.Repeat(refused, 3), 2, 3) {
		t.Error("Serena heard", got)
	}
	if got := out.String(); got != strings.Repeat(`{"jsonrpc":"2.0","method":"notifications/message","params":[1]}`+"\n", 3) {
		t.Error("the harness heard", got)
	}
}

func TestNoAnswerIsAnError(t *testing.T) {
	for said, want := range map[string]string{
		`{"id":2,"result":{}}`:                "serena gave no answer",
		"":                                    "serena gave no answer",
		`{"id":1,"result":{"cut`:              "serena said",
		"no JSON\n" + `{"id":1,"result":{}}`:  `serena said "no JSON"`,
		`{"id":1}`:                            "that is no answer",
		`{"id":1,"result":null}`:              "that is no answer",
		`{"id":1,"error":null}`:               "that is no answer",
		`{"id":1,"result":null,"error":null}`: "that is no answer",
		`{"id":1,"result":"text"}`:            "that is no answer",
		`{"id":1,"error":"text"}`:             "that is no answer",
		`{"id":1,"result":{},"error":{}}`:     "that is no answer",
		`{"id":null,"error":{"code":1}}`:      "that is no answer",
		`{"error":{"code":1}}`:                "that is no answer",
		strings.Repeat("x", 5000):             "serena said",
		strings.Repeat("x", 32<<20+1):         "token too long",
	} {
		r, _, _ := faked(said)
		if m, err := r.ask("x", nil); err == nil || !strings.Contains(err.Error(), want) || m.Result != nil || len(err.Error()) > 400 {
			t.Errorf("%.80s: %.300v, want %s", said, err, want)
		}
	}
}
