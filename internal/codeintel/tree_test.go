//go:build linux

package codeintel

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// uses asks who uses a function of a, and wants exactly these files.
func (w *running) uses(name string, want ...string) {
	w.Helper()
	got := w.ask("tools/call", fmt.Sprintf(`{"name":"find_referencing_symbols","arguments":{"name_path":%q,"relative_path":"a/a.go"}}`, name))
	var a struct{ Result map[string]json.RawMessage }
	var also struct { // for a harness that shows this instead of the text
		Result string
		On     *state `json:"rests_on"`
	}
	var found map[string]any
	_ = json.Unmarshal([]byte(got), &a)
	_ = json.Unmarshal(a.Result["structuredContent"], &also)
	_ = json.Unmarshal([]byte(also.Result), &found)
	if w.on == nil || !reflect.DeepEqual(also.On, w.on) || !slices.Equal(slices.Sorted(maps.Keys(found)), want) {
		w.Errorf("%s: want %q: %s", name, want, got)
		w.on = new(state)
	}
}

// refuses asks the same, and wants an error that says it, and nothing else.
func (w *running) refuses(want string) {
	w.Helper()
	if got := w.ask("tools/call", `{"name":"find_referencing_symbols","arguments":{"name_path":"Old"}}`); !strings.Contains(got, want) || !strings.Contains(got, `"isError":true`) || w.on != nil {
		w.Errorf("%s, want %s", got, want)
	}
}

func TestAnAnswerNamesWhatItRestsOn(t *testing.T) {
	w := start(t, true)
	objects := w.sh("git count-objects")
	w.uses("Old", "b/b.go")
	if on := w.on; on.Commit != w.one || on.Tree != w.sh("git rev-parse HEAD^{tree}") || !on.Clean || fmt.Sprint(on.Tools) != "map[git:"+w.sh("git version")+" go:go1.27.5 gopls:golang.org/x/tools/gopls v0.25.0 serena:Serena 2.1.0]" {
		t.Errorf("%+v", on)
	}
	w.sh("echo ignored >a.log")
	if w.uses("Nowhere"); !w.on.Clean || !strings.HasPrefix(w.on.Unseen, "Finding nothing proves nothing") || !strings.Contains(w.on.Unseen, ".gitignore names, also committed ones") || !strings.Contains(w.on.Unseen, "other Go modules") {
		t.Errorf("%+v", w.on)
	}
	w.sh("echo // more >>b/b.go; echo not added >new.txt")
	w.uses("Old", "b/b.go")
	if w.on.Commit != w.one || w.on.Clean || w.sh("git status --porcelain") != "M b/b.go\n?? new.txt" || w.sh("git count-objects") != objects || w.on.Tree != w.sh("git add --all; git write-tree") {
		t.Errorf("%+v, or something is left in the tree", w.on)
	}
}

// git status shows nothing after any of these, so the tree is the commit's.
func TestACommitThatGitWouldNotMakeAgain(t *testing.T) {
	for name, made := range map[string]string{
		"a file that .gitignore names":    "echo one >keep.log; git add -f keep.log",
		"line ends unlike .gitattributes": `printf 'a\r\n' >x.txt; git add x.txt; echo '* text=auto' >.gitattributes; git add .gitattributes`,
		"a submodule that isn't there":    "mkdir sub; git update-index --add --cacheinfo 160000,$(git rev-parse HEAD),sub",
	} {
		t.Run(name, func(t *testing.T) {
			w := start(t, true)
			w.sh(made + "; git -c user.name=t -c user.email=t@example.com commit -qm more")
			for range 2 {
				if w.uses("Old", "b/b.go"); !w.on.Clean || w.on.Tree != w.sh("git rev-parse HEAD^{tree}") || w.sh("git status --porcelain") != "" {
					t.Errorf("%+v", w.on)
				}
			}
			w.sh("echo two >>keep.log; git add -f keep.log; git reset -q")
			if w.uses("Old", "b/b.go"); w.on.Clean != (name != "a file that .gitignore names") {
				t.Errorf("a change to it: %+v", w.on)
			}
			w.sh("git init -q inner") // without a commit, so Git can't add it
			w.refuses("nothing can be said of the tree")
		})
	}
}

// The stand-in leaves out what the real tools were seen to. PRIFLY_TEST_SERENA is a folder with serena and gopls.
func TestANewFolderIsSeen(t *testing.T) {
	for tools, real := range map[string]bool{"stand-in": false, "real": true} {
		t.Run(tools, func(t *testing.T) {
			if real && os.Getenv("PRIFLY_TEST_SERENA") == "" {
				t.Skip("PRIFLY_TEST_SERENA names no folder")
			}
			w := start(t, true)
			w.ask("initialize", `{}`)
			fmt.Fprintln(w.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
			w.uses("Old", "b/b.go")
			w.sh("git checkout -q " + w.two)
			if w.uses("New", "b/b.go", "c/c.go"); w.on.Commit != w.two {
				t.Errorf("%+v", w.on)
			}
			w.sh("mkdir d; user d New >d/d.go")
			w.uses("New", "b/b.go", "c/c.go", "d/d.go")
			w.sh("user d Now >d/d.go") // as long as before
			w.uses("New", "b/b.go", "c/c.go")
			if !real {
				for _, name := range []string{"go.mod", "go.sum", "go.work"} { // it starts again for each, once
					w.sh("echo // changed >>" + name)
					w.uses("New", "b/b.go", "c/c.go")
				}
				w.sh("user d Now >d/e.go; user d Now >.git/x.go; echo x >x.txt") // and for none of these
				w.uses("Old")
				if n := strings.Count(w.end(nil), restart); n != 5 {
					t.Errorf("gopls started again %d times, want 5", n)
				}
				return
			}
			w.sh("user b New >b/z.go; mkdir sub; echo module example.com/sub >sub/go.mod; user sub New >sub/s.go")
			w.uses("New", "b/b.go", "c/c.go") // Git ignores one, and the other is of another module
			if got := w.ask("tools/call", `{"name":"rename_symbol","arguments":{"name_path":"New","relative_path":"a/a.go","new_name":"Fresh"}}`); w.on == nil || w.on.Clean {
				t.Error(got)
			}
			w.uses("Fresh", "b/b.go", "c/c.go")
			if got := w.sh("git grep -l Fresh"); got != "a/a.go\nb/b.go\nc/c.go" {
				t.Error("Git finds it in", got)
			}
			if got := w.ask("tools/call", `{"name":"find_symbol","arguments":{"name_path_pattern":"x","relative_path":"../.."}}`); !strings.Contains(got, "outside") {
				t.Error("it left the tree:", got)
			}
			if got, log := w.sh("git status --porcelain --ignored"), w.end(nil); strings.Contains(got, "serena") || strings.Contains(log, "usage info") {
				t.Error("it leaves something in the tree, or reports to its maker:", got)
			}
		})
	}
}

func TestAnIndexThatCannotBeMadeAgain(t *testing.T) {
	w := start(t, true)
	w.uses("Old", "b/b.go")
	w.sh("rm -r a b")
	w.refuses("the index is out of date")
	w.refuses("the index is out of date")
}

func TestATreeThatChangesMeanwhile(t *testing.T) {
	w := start(t, true)
	if got := w.find("write b/b.go"); !strings.Contains(got, "Ask again") || w.on != nil {
		t.Error(got)
	}
	got := w.ask("tools/call", `{"name":"rename_symbol","arguments":{"pattern":"write b/new.go"}}`)
	on := w.on
	if w.uses("Old"); on == nil || on.Tree != w.on.Tree || on.Tree != w.sh("git add --all; git write-tree") {
		t.Errorf("a tool that writes changes it, and names what is there then: %s %+v", got, on)
	}
	if got = w.ask("tools/call", `{"name":"rename_symbol","arguments":{"pattern":"write .git/HEAD"}}`); !strings.Contains(got, "nothing can be said of the tree") || w.on != nil {
		t.Error(got)
	}
}

func TestAReviewerSeesTheCandidateAlone(t *testing.T) {
	w := start(t, false)
	w.uses("Old", "b/b.go")
	w.sh("echo x >new.txt")
	w.refuses("unchanged: false")
	w.sh("rm new.txt")
	w.uses("Old", "b/b.go")
	w.sh("git checkout -q " + w.two)
	w.refuses("isn't the candidate " + w.one)
	w.sh("mv .git .gone")
	w.refuses("nothing can be said of the tree")
	if n := strings.Count(w.end(nil), "tools/call"); n != 2 {
		t.Error("Serena was asked", n, "times")
	}
	for _, tree := range []Tree{{Dir: w.dir, Home: w.home}, {Dir: w.dir, Home: w.home, Writes: true, Commit: w.one}} {
		if err := Serve(t.Context(), tree, strings.NewReader(""), t.Output(), t.Output()); err == nil || !strings.Contains(err.Error(), "either") {
			t.Errorf("%+v: %v", tree, err)
		}
	}
}
