//go:build linux

package gittransport

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ctx, other = context.Background(), strings.Repeat("1", 40)

// worker is somebody who works in a tree, with settings of their own.
type worker struct {
	*testing.T
	tree string
}

func (w worker) must(err error) {
	if w.Helper(); err != nil {
		w.Fatal(err)
	}
}

func (w worker) git(args ...string) string {
	w.Helper()
	run := exec.Command("git", append([]string{"-c", "user.name=w", "-c", "user.email=w@example.com"}, args...)...)
	run.Dir, run.Env = w.tree, append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := run.CombinedOutput()
	if err != nil {
		w.Fatalf("git %q: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w worker) write(name, text string) {
	w.Helper()
	w.must(os.MkdirAll(filepath.Dir(filepath.Join(w.tree, name)), 0o755))
	w.must(os.WriteFile(filepath.Join(w.tree, name), []byte(text), 0o755))
}

// commit writes a file and commits everything.
func (w worker) commit(name, text string) string {
	w.Helper()
	w.write(name, text)
	w.git("add", "-A")
	w.git("commit", "-q", "-m", "x")
	return w.git("rev-parse", "HEAD")
}

// begin gives a Worker's tree with one commit on its branch main, and PriFly's copy, which has that commit.
func begin(t *testing.T) (c *Copy, base string, w worker) {
	t.Helper()
	top := t.TempDir()
	c, w = &Copy{Dir: top + "/copy.git"}, worker{t, top + "/tree"}
	w.must(os.Mkdir(w.tree, 0o755))
	w.git("init", "-q", "-b", "main")
	base = w.commit("docs/a.md", "a\n")
	w.must(empty(ctx, c.Dir))
	w.must(os.Mkdir(c.Dir+"/hooks", 0o755)) // it has none, not even examples
	w.must(git(ctx, c.Dir, io.Discard, "fetch", "-q", w.tree, "main:refs/provider/main"))
	return c, base, w
}

// damaged gives a commit that needs an object which holds something else, or is missing if that is "".
func (w worker) damaged(what, with string) string {
	w.Helper()
	w.commit("src/a.go", "a\n")
	at := w.commit("src/a.go", "b\n")
	id := w.git("rev-parse", what)
	object := filepath.Join(w.tree, ".git/objects", id[:2], id[2:])
	w.must(os.Remove(object))
	if with != "" {
		w.must(os.WriteFile(object, []byte(with), 0o644))
	}
	return at
}

// hostile makes what can name a program in a tree name one, and a remote that is asked for what is missing.
func (w worker) hostile() {
	run, here := "touch "+filepath.Dir(w.tree)+"/ran\n", w.tree+"/hooks\n"
	w.write(".git/config", "[core] repositoryformatversion = 1\n[core] fsmonitor = "+run+"[core] hooksPath = "+here+"[uploadpack] packObjectsHook = "+run+
		"[filter \"x\"] clean = "+run+"[extensions] partialClone = o\n[remote \"o\"] promisor = true\n[remote \"o\"] url = ext::"+run+"[protocol \"ext\"] allow = always\n")
	w.write(".gitattributes", "* filter=x\n")
	w.write("hooks/reference-transaction", "#!/bin/sh\n"+run)
}

func TestWhatIsTaken(t *testing.T) {
	for name, c := range map[string]struct {
		want string // why it is refused, or ""
		work func(w worker) string
	}{
		"two commits":         {"", func(w worker) string { w.commit("src/a.go", "a\n"); return w.commit("src/b/c.go", "b\n") }},
		"as large as allowed": {"", func(w worker) string { return w.commit("a", strings.Repeat("a", limit)) }},
		"cut off at the base": {"", func(w worker) string { w.write(".git/shallow", w.git("rev-parse", "@")); return w.commit("a", "") }},
		"cut off after it":    {"doesn't go on from", func(w worker) string { w.write(".git/shallow", w.commit("a", "")+"\n"); return w.commit("b", "") }},
		"nothing":             {"nothing new", func(w worker) string { return w.git("rev-parse", "HEAD") }},
		"a commit not there":  {"not our ref", func(w worker) string { return other }},
		"a folder, no commit": {"it is no commit", func(w worker) string { w.commit("a", ""); return w.git("rev-parse", "HEAD^{tree}") }},
		"a file missing":      {"unable to read", func(w worker) string { return w.damaged("HEAD:src/a.go", "") }},
		"a folder missing":    {"bad tree object", func(w worker) string { return w.damaged("HEAD:src", "") }},
		"a commit missing":    {"Could not read", func(w worker) string { return w.damaged("HEAD^", "") }},
		"a file damaged":      {"is corrupt", func(w worker) string { return w.damaged("HEAD:src/a.go", "x") }},
		"a file for another":  {"did not receive expected object", func(w worker) string { return w.damaged("HEAD:src/a.go", "x\x9cK\xca\xc9OR0`\x00\x00\x09\xb0\x01\xf0") }}, // an empty one
		"a commit by nobody": {"fsck error", func(w worker) string {
			w.write("../bad", "tree "+w.git("rev-parse", "HEAD^{tree}")+"\nparent "+w.git("rev-parse", "HEAD")+"\nauthor\ncommitter\n\nx\n")
			return w.git("hash-object", "-t", "commit", "-w", "--literally", "../bad")
		}},
		"a history of its own": {"doesn't go on from", func(w worker) string { w.git("checkout", "-q", "--orphan", "own"); return w.commit("a", "") }},
		"a history merged in": {"a history of its own", func(w worker) string {
			w.git("checkout", "-q", "--orphan", "own")
			w.commit("a", "")
			w.git("merge", "-q", "--allow-unrelated-histories", "-m", "x", "main")
			return w.git("rev-parse", "HEAD")
		}},
		"another repository": {"doesn't go on from", func(w worker) string {
			w.git("init", "-q", "../other")
			w.must(errors.Join(os.Rename(w.tree+"/.git", w.tree+"/../old"), os.Symlink("../other/.git", w.tree+"/.git")))
			return w.commit("src/a.go", "another project's\n")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			own, base, w := begin(t)
			at := c.work(w)
			w.hostile()
			if err := own.Take(ctx, w.tree, Candidate{at, base, ""}); (err == nil) != (c.want == "") || err != nil && (!errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.want)) {
				t.Error(err)
			}
			_, there := ask(ctx, own.Dir, "rev-list", "--objects", at)
			if refs, _ := ask(ctx, own.Dir, "for-each-ref", "refs/taken"); (refs == "") != (c.want != "") || at != base && (there == nil) != (c.want == "") {
				t.Errorf("in the copy: %q, %v", refs, there)
			}
			if left, _ := filepath.Glob(w.tree + "/../[.r]*"); len(left) != 0 { // .taken-* and ran
				t.Error("left behind, or a program of the tree ran:", left)
			}
			if name == "two commits" { // the control
				w.git("add", "-A")
				w.must(os.Remove(w.tree + "/../ran"))
			}
		})
	}
}

func TestWhatIsNotTheWorkersFault(t *testing.T) {
	own, base, w := begin(t)
	at := w.commit("src/a.go", strings.Repeat("x\n", 1<<20))
	next := w.commit("src/a.go", "y\n")
	w.git("checkout", "-q", "-b", "beside", base)
	beside := w.commit("src/a.go", "z\n")
	bin, real := t.TempDir(), filepath.Join(w.git("--exec-path"), "git")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	w.write("../.gitconfig", "no settings") // Git ends if it reads this
	t.Setenv("HOME", filepath.Dir(w.tree))
	t.Setenv("GIT_OBJECT_DIRECTORY", "/nonexistent")
	for _, c := range []struct {
		what, tree string
		k          Candidate
		instead    string // what happens when the commit is to be copied from the tree. $d is where it goes
		want       string
	}{
		{"a short ID", w.tree, Candidate{at[:7], base, ""}, "", "not full"},
		{"something before", w.tree, Candidate{"1" + at, base, ""}, "", "not full"},
		{"something after", w.tree, Candidate{at + "1", base, ""}, "", "not full"},
		{"a base's name", w.tree, Candidate{at, "refs/provider/main", ""}, "", "not full"},
		{"a branch's name", w.tree, Candidate{at, base, "refs/provider/main"}, "", "not full"},
		{"the Worker's own base", w.tree, Candidate{next, at, ""}, "", "the copy doesn't have"},
		{"an unknown branch", w.tree, Candidate{at, base, other}, "", "the copy doesn't have"},
		{"no folder", w.tree + "/none", Candidate{at, base, ""}, "", "not appear to be a git repository"},
		{"a vast file", w.tree, Candidate{at, base, ""}, "f=" + w.tree + `/.git/objects/info/alternates; truncate -s 1100M $f; ` + real + ` "$@"; e=$?; rm $f; exit $e`, "emory"},
		{"no answer on the base", w.tree, Candidate{at, base, ""}, ";; *--count*) exit 1", "git rev-list"},
		{"no answer on the roots", w.tree, Candidate{at, base, ""}, ";; *--max-parents*) exit 1", "git rev-list"},
		{"no room", w.tree, Candidate{at, base, ""}, "ulimit -f 1", "git fetch"},
		{"Git killed", w.tree, Candidate{at, base, ""}, "echo Could not read from remote repository >&2; kill -9 $$", "killed"},
		{"no time", w.tree, Candidate{at, base, ""}, "sleep 60; exit", "deadline exceeded"},
		{"too much", w.tree, Candidate{at, base, ""}, "truncate -s 200M $d/a; truncate -s 57M $d/b; sleep 60; exit", "refused: more than 256 MiB arrived"},
		{"much", w.tree, Candidate{at, base, ""}, "truncate -s 200M $d/a; truncate -s 55M $d/b; sleep 0.2", ""},
		{"beside its branch", w.tree, Candidate{beside, base, at}, "", "refused: it doesn't go on from " + at},
		{"the folder gone", w.tree, Candidate{at, base, ""}, real + ` "$@"; rm -rf $d; exit`, "git cat-file"},
		{"after its branch", w.tree, Candidate{next, base, at}, "", ""},
		{"Git's settings", w.tree, Candidate{beside, base, ""}, `[ "$LC_ALL$GIT_CONFIG_NOSYSTEM$GIT_NO_LAZY_FETCH $3" = "C11 maintenance.auto=false" ] || exit 7`, ""},
		{"beside its base", w.tree, Candidate{next, beside, base}, "", "refused: it doesn't go on from " + beside},
		{"a long answer", w.tree, Candidate{at, base, ""}, "seq 9999 >&2; echo not our ref >&2; exit 1", "refused: it can't be taken"},
	} {
		w.write("../git", "#!/bin/sh\nd=${1#*=}\ncase \"$*\" in *:refs/taken/new) "+c.instead+"\nesac\nexec "+real+" \"$@\"\n")
		w.must(os.Rename(w.tree+"/../git", bin+"/git"))
		if slow = time.Minute; c.what == "no time" {
			slow = 2 * time.Second
		}
		began, err := time.Now(), own.Take(ctx, c.tree, c.k)
		if (err == nil) != (c.want == "") || err != nil && (len(err.Error()) > 2000 || !strings.Contains(err.Error(), c.want) || errors.Is(err, ErrRefused) != strings.HasPrefix(c.want, "refused")) || time.Since(began) > 9*time.Second {
			t.Error(c.what, time.Since(began), err)
		}
	}
	for _, address := range []string{"https://127.0.0.1:1/x", "ext::touch " + w.tree + "/ran"} {
		if _, err := ask(ctx, own.Dir, "ls-remote", address); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Error(address, err)
		}
	}
}

func TestFaultsOfTheHost(t *testing.T) {
	own, base, w := begin(t)
	k := Candidate{w.commit("a", ""), base, ""}
	w.git("repack", "-adq")
	pack, _ := filepath.Glob(w.tree + "/.git/objects/pack/*.pack")
	w.must(errors.Join(os.Chmod(pack[0], 0), os.Rename(w.tree+"/.git", w.tree+"/../git"), os.Symlink("../git", w.tree+"/.git")))
	if err := own.Take(ctx, w.tree, k); os.Getuid() != 0 && (err == nil || errors.Is(err, ErrRefused)) { // root reads it
		t.Error("a file that can't be read:", err)
	}
	w.must(errors.Join(os.Chmod(pack[0], 0o644), os.RemoveAll(own.Dir+"/objects/pack")))
	worker{t, own.Dir}.write("objects/"+base[:2]+"/"+base[2:], "x")
	if err := own.Take(ctx, w.tree, k); err == nil || errors.Is(err, ErrRefused) {
		t.Error("a damaged copy:", err)
	}
}
