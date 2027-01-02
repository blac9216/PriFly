//go:build linux

package gittransport

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hash is what follows h1: in go.sum. secret looks like a credential, and is put together here, so that this file holds none.
var (
	hash   = "zQ8vN3xK7mR1tY5w" + "B9cF2hJ6pL4sD0gA" + "uE7iO3kM8nV"
	secret = strings.Join([]string{"gh", "p_", "aB3dE6gH9jK2", "mN5pQ8sT1vW4", "xY7zC0fR2hL5"}, "")
)

var paths = []string{"src/", "docs/a.md", "go.sum", "a", "b"}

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

// git runs without the maintenance that a commit starts. It goes on in the background, and a test may copy the folder.
func (w worker) git(args ...string) string {
	w.Helper()
	run := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "user.name=w", "-c", "user.email=w@example.com"}, args...)...)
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
	return w.say("x")
}

// say commits everything with that text.
func (w worker) say(text string) string {
	w.Helper()
	w.git("add", "-A")
	w.git("commit", "-q", "-m", text)
	return w.git("rev-parse", "HEAD")
}

// begin gives a Worker's tree with one commit on its branch main, and PriFly's copy, which has that commit.
func begin(t *testing.T) (c *Copy, base string, w worker) {
	t.Helper()
	top := t.TempDir()
	scanner, err := exec.LookPath("gitleaks")
	if err != nil && os.Getenv("CI") == "" {
		t.Skip("there is no gitleaks here:", err)
	}
	c, w = &Copy{top + "/copy.git", scanner}, worker{t, top + "/tree"}
	w.must(err)
	w.must(os.Mkdir(w.tree, 0o755))
	w.git("init", "-q", "-b", "main")
	base = w.commit("docs/a.md", "a\n")
	w.must(empty(ctx, c.Dir))
	w.must(os.Mkdir(c.Dir+"/hooks", 0o755)) // it has none, not even examples
	w.must(git(ctx, c.Dir, nil, io.Discard, "fetch", "-q", w.tree, "main:refs/provider/main"))
	return c, base, w
}

// both merges two branches that each add lines to go.sum, and keeps the lines of both.
func (w worker) both(line string) string {
	w.Helper()
	w.git("checkout", "-q", "-b", "side")
	w.commit("go.sum", line)
	w.git("checkout", "-q", "main")
	w.commit("go.sum", "a v1.1.0 h1:"+hash+"=\n")
	w.git("merge", "-q", "--no-commit", "-X", "ours", "side")
	return w.commit("go.sum", "a v1.1.0 h1:"+hash+"=\n"+line)
}

// large commits one text of that many bytes under each name.
func (w worker) large(size int64, names ...string) string {
	for _, name := range names {
		w.write(name, "")
		w.must(os.Truncate(filepath.Join(w.tree, name), size))
	}
	return w.commit("src/a.go", "")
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
	w.must(os.Mkdir(w.tree+"/.git/locked", 0)) // it isn't needed, so nobody may ask what is in it
}

func TestWhatIsTaken(t *testing.T) {
	for name, c := range map[string]struct {
		want string // why it is refused, or ""
		work func(w worker) string
	}{
		"two commits":         {"", func(w worker) string { w.commit("src/a.go", "a\n"); return w.commit("src/b/c.go", "b\n") }},
		"cut off at the base": {"", func(w worker) string { w.write(".git/shallow", w.git("rev-parse", "@")); return w.commit("a", "") }},
		"cut off after it":    {"doesn't go on from", func(w worker) string { w.write(".git/shallow", w.commit("a", "")+"\n"); return w.commit("b", "") }},
		"nothing":             {"nothing new", func(w worker) string { return w.git("rev-parse", "HEAD") }},
		"a commit not there":  {"not our ref", func(w worker) string { return other }},
		"a folder, no commit": {"it is no commit", func(w worker) string { w.commit("a", ""); return w.git("rev-parse", "HEAD^{tree}") }},
		"a file missing":      {"unable to read", func(w worker) string { return w.damaged("HEAD:src/a.go", "") }},
		"a folder missing":    {"bad tree object", func(w worker) string { return w.damaged("HEAD:src", "") }},
		"a commit missing":    {"Could not read", func(w worker) string { return w.damaged("HEAD^", "") }},
		"a file damaged":      {"is corrupt", func(w worker) string { return w.damaged("HEAD:src/a.go", "x") }},
		"a link to nowhere, too": {"is corrupt", func(w worker) string {
			at := w.damaged("HEAD:src/a.go", "x")
			w.must(os.Symlink("nowhere", w.tree+"/.git/x"))
			for i := 0; ; i++ { // a commit's ID differs from run to run, and with it which of Git's folders are there
				if err := os.Symlink("nowhere", fmt.Sprintf("%s/.git/objects/%02x", w.tree, i)); !errors.Is(err, os.ErrExist) {
					w.must(err)
					return at
				}
			}
		}},
		"a file for another": {"did not receive expected object", func(w worker) string { return w.damaged("HEAD:src/a.go", "x\x9cK\xca\xc9OR0`\x00\x00\x09\xb0\x01\xf0") }}, // an empty one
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
			w.must(errors.Join(os.Rename(w.tree+"/.git", w.tree+"/../old"), os.Rename(w.tree+"/../other/.git", w.tree+"/.git")))
			return w.commit("src/a.go", "another project's\n")
		}},
		"a file beside":            {`"docs/b.md"`, func(w worker) string { return w.commit("docs/b.md", "b\n") }},
		"a name that begins alike": {"not in its scope", func(w worker) string { return w.commit("docs/a.md.x", "b\n") }},
		"a file taken away":        {`"docs/c.md"`, func(w worker) string { w.git("mv", "docs/a.md", "docs/c.md"); return w.commit("a", "") }},
		"a file beside, put back": {"not in its scope", func(w worker) string {
			w.commit("docs/b.md", "")
			w.git("rm", "-q", "docs/b.md")
			return w.commit("a", "")
		}},
		"a file beside in a merge, put back in one": {`"docs/b.md"`, func(w worker) string {
			for _, text := range []string{"added", ""} {
				w.git("checkout", "-q", "-B", "side", "HEAD")
				w.commit("a", text)
				w.git("checkout", "-q", "main")
				w.commit("b", text+"b")
				w.git("merge", "-q", "--no-commit", "-s", "ours", "side")
				if w.write("docs/b.md", text); text == "" {
					w.must(os.Remove(w.tree + "/docs/b.md"))
				}
				w.commit("b", text)
			}
			return w.git("rev-parse", "HEAD")
		}},
		"a submodule": {"submodule", func(w worker) string {
			w.git("update-index", "--add", "--cacheinfo", "160000,"+other+",src/sub")
			w.git("commit", "-q", "-m", "x")
			return w.git("rev-parse", "HEAD")
		}},
		"too large":              {"its files: more than 128 MiB", func(w worker) string { return w.large((limit-2)/3+1, "a", "b", "src/c") }},
		"too large before":       {"what is new in it: more than 128 MiB", func(w worker) string { w.large(limit-100, "a"); return w.commit("a", "") }},
		"a secret in a name":     {"look like a secret", func(w worker) string { return w.commit("src/"+secret, secret+"\n") }},
		"a secret like a hash":   {"1 places", func(w worker) string { return w.commit("go.sum", "example.com/a v1.1.0 h1:"+secret+"\n") }},
		"a secret beside a hash": {"1 places", func(w worker) string { return w.commit("go.sum", "x = "+secret+" h1:"+hash+"=\n") }},
		"a hash in go.sum":       {"", func(w worker) string { return w.commit("go.sum", "example.com/token v1.1.0 h1:"+hash+"=\n") }},
		"a secret in go.sum":     {"go.sum", func(w worker) string { return w.commit("go.sum", "token "+secret+"\n") }},
		"a secret": {"src/a.go", func(w worker) string {
			w.write("a", "a\n")
			w.write("src/b.go", "b\n")
			return w.commit("src/a.go", "x = "+secret+"\n")
		}},
		"a secret taken away": {"1 places", func(w worker) string { w.commit("a", secret+"\n"); return w.commit("a", "") }},
		"a secret in a text": {"2 places", func(w worker) string {
			w.write("a", "")
			return w.say("x\n\n@@ -1 +1 @@\n- " + secret + "\n--- " + secret)
		}},
		"a secret allowed there": {"1 places", func(w worker) string {
			w.write("src/.gitattributes", "* -diff\n")
			w.write("src/.gitleaks.toml", "[allowlist]\nregexes = ['.*']\n")
			return w.commit("src/a.go", secret+" # gitleaks:allow\n")
		}},
		"a secret in a binary file": {"1 places", func(w worker) string {
			return w.commit("a", "PK\x03\x04"+strings.Repeat("\x00", 200_000)+"\n"+secret+"\n")
		}},
		"a secret behind an archive": {"1 places", func(w worker) string { // it looks like one at byte 257 of what is scanned
			w.write("a", "")
			return w.say("xxx" + strings.Repeat("ustar", 60) + "\n\n" + secret)
		}},
		"a secret in a merge": {"1 places", func(w worker) string {
			w.git("checkout", "-q", "-b", "side")
			w.commit("a", "s\n")
			w.git("checkout", "-q", "main")
			w.commit("b", "m\n")
			w.git("merge", "-q", "--no-commit", "side")
			w.commit("a", secret+"\n")
			return w.commit("a", "s\n")
		}},
		"a secret in a line like a name": {"1 places", func(w worker) string { return w.commit("a", "++ "+secret+"\n") }},
		"a secret in a person's name": {"2 places", func(w worker) string {
			w.write("a", "")
			w.git("add", "a")
			w.git("-c", "user.name="+secret, "commit", "-q", "-m", "x") // the author and the committer
			return w.git("rev-parse", "HEAD")
		}},
		"a secret below its name":  {"1 places", func(w worker) string { return w.commit("a", "const apiKey =\n  \""+hash+"\";\n") }},
		"a hash of another length": {"1 places", func(w worker) string { return w.commit("go.sum", "token v1 h1:"+hash[:30]+"=\n") }},
		"a secret on a side branch": {"1 places", func(w worker) string {
			w.git("checkout", "-q", "-b", "side")
			w.commit("a", secret)
			w.commit("a", "")
			w.git("checkout", "-q", "main")
			w.commit("b", "")
			w.git("merge", "-q", "-m", "x", "side")
			return w.git("rev-parse", "HEAD")
		}},
		"both sides' hashes in a merge":      {"", func(w worker) string { return w.both("token v1.1.0 h1:" + hash + "=\n") }},
		"both sides' lines, one is a secret": {"2 places", func(w worker) string { return w.both(secret + "\n") }},
		"many secrets":                       {"9000 places", func(w worker) string { return w.commit("a", strings.Repeat(secret+"\n", 9000)) }},
		"a secret in a moved file": {"2 places", func(w worker) string {
			w.commit("a", secret)
			w.git("mv", "a", "b")
			return w.say("x")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			own, base, w := begin(t)
			at := c.work(w)
			w.hostile()
			if n, err := own.Take(ctx, w.tree, Candidate{Commit: at, Base: base, Paths: paths}); (err == nil) != (n > 100) || err != nil && strings.Contains(err.Error(), secret) || (err == nil) != (c.want == "") || err != nil && (!errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.want)) {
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
		{"a short ID", w.tree, Candidate{Commit: at[:7], Base: base}, "", "not full"},
		{"something before", w.tree, Candidate{Commit: "1" + at, Base: base}, "", "not full"},
		{"something after", w.tree, Candidate{Commit: at + "1", Base: base}, "", "not full"},
		{"a base's name", w.tree, Candidate{Commit: at, Base: "refs/provider/main"}, "", "not full"},
		{"a branch's name", w.tree, Candidate{Commit: at, Base: base, Before: "refs/provider/main"}, "", "not full"},
		{"the Worker's own base", w.tree, Candidate{Commit: next, Base: at}, "", "the copy doesn't have"},
		{"an unknown branch", w.tree, Candidate{Commit: at, Base: base, Before: other}, "", "the copy doesn't have"},
		{"no folder", w.tree + "/none", Candidate{Commit: at, Base: base}, "", "no such file"},
		{"a vast file", w.tree, Candidate{Commit: at, Base: base}, `mkdir -p $d/theirs/objects/info; ln -s ` + w.tree + `/vast $d/theirs/objects/info/alternates; truncate -s 1100M ` + w.tree + `/vast; ` + real + ` "$@"; e=$?; rm ` + w.tree + `/vast; exit $e`, "limit of 1 GiB of memory. The commit, or the text, may be the cause, but this isn't certain"},
		{"no answer on the base", w.tree, Candidate{Commit: at, Base: base}, ";; *--count*) exit 1", "git rev-list"},
		{"no answer on the roots", w.tree, Candidate{Commit: at, Base: base}, ";; *--max-parents*) exit 1", "git rev-list"},
		{"no memory", w.tree, Candidate{Commit: at, Base: base}, "echo is corrupt, cannot allocate memory >&2; exit 1", "limit of 1 GiB"},
		{"no answer on the end", w.tree, Candidate{Commit: at, Base: base}, ";; *diff-tree*) exit 1", "git diff-tree"},
		{"no answer on the way", w.tree, Candidate{Commit: at, Base: base}, ";; *--name-only*--format*) exit 1", "git log"},
		{"no answer on a size", w.tree, Candidate{Commit: at, Base: base}, ";; *--batch-check*) cat >$d/x; echo missing; exit", "invalid syntax"},
		{"no pack", w.tree, Candidate{Commit: at, Base: base}, `;; *--quiet\ --revs*) exit 1`, "git pack-objects"},
		{"many new objects", w.tree, Candidate{Commit: at, Base: base}, ";; *--no-object-names*) exec head -c 99M /dev/zero", "refused: it names too many files"},
		{"many sizes", w.tree, Candidate{Commit: at, Base: base}, ";; *--batch-check*) exec head -c 99M /dev/zero", "refused: it names too many files"},
		{"no room", w.tree, Candidate{Commit: at, Base: base}, "ulimit -f 1", "git fetch"},
		{"Git killed", w.tree, Candidate{Commit: at, Base: base}, "echo Could not read from remote repository >&2; kill -9 $$", "killed"},
		{"no time", w.tree, Candidate{Commit: at, Base: base}, "sleep 60; exit", "deadline exceeded"},
		{"too much", w.tree, Candidate{Commit: at, Base: base}, "truncate -s 200M $d/a; truncate -s 57M $d/b; sleep 60; exit", "refused: more than 256 MiB arrived"},
		{"much", w.tree, Candidate{Commit: at, Base: base}, "truncate -s 200M $d/a; truncate -s 55M $d/b; sleep 0.2", ""},
		{"beside its branch", w.tree, Candidate{Commit: beside, Base: base, Before: at}, "", "refused: it doesn't go on from " + at},
		{"the folder gone", w.tree, Candidate{Commit: at, Base: base}, real + ` "$@"; rm -rf $d; exit`, "git cat-file"},
		{"what its branch holds", w.tree, Candidate{Commit: at, Base: base, Before: at}, "", "refused: there is nothing new in it"},
		{"its own checkpoint", w.tree, Candidate{Commit: at, Base: base, Before: at, Own: true}, "", ""},
		{"its own checkpoint, with nothing new", w.tree, Candidate{Commit: base, Base: base, Before: base, Own: true}, "", "refused: there is nothing new in it"},
		{"after its branch", w.tree, Candidate{Commit: next, Base: base, Before: at}, "", ""},
		{"Git's settings", w.tree, Candidate{Commit: beside, Base: base}, `[ "$LC_ALL$GIT_CONFIG_NOSYSTEM$GIT_NO_LAZY_FETCH $3" = "C11 maintenance.auto=false" ] || exit 7`, ""},
		{"beside its base", w.tree, Candidate{Commit: next, Base: beside, Before: base}, "", "refused: it doesn't go on from " + beside},
		{"a long answer", w.tree, Candidate{Commit: at, Base: base}, "seq 9999 >&2; echo not our ref >&2; exit 1", "refused: it can't be taken"},
	} {
		w.write("../git", "#!/bin/sh\nd=${1#*=}\ncase \"$*\" in *:refs/taken/new) "+c.instead+"\nesac\nexec "+real+" \"$@\"\n")
		w.must(os.Rename(w.tree+"/../git", bin+"/git"))
		if slow = time.Minute; c.what == "no time" {
			slow = 2 * time.Second
		}
		began := time.Now()
		c.k.Paths = paths
		_, err := own.Take(ctx, c.tree, c.k)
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

func TestWhatCantBeChecked(t *testing.T) {
	own, base, w := begin(t)
	for _, paths := range [][]string{{"/"}, {""}, {"./"}, {"src/../"}, {"/src/"}, {}} {
		if err := scope(ctx, own.Dir, Candidate{Commit: base, Base: base, Paths: paths}); err == nil || errors.Is(err, ErrRefused) {
			t.Error(paths, err)
		}
	}
	file := "100644 blob " + w.git("hash-object", "-w", "/dev/null")
	folder := func(list string) string {
		var out text
		w.must(git(ctx, w.tree+"/.git", strings.NewReader(list), &out, "mktree"))
		return "040000 tree " + strings.TrimSpace(out.String())
	}
	deep, long := file, file
	for range 8 { // in the end, folders in each other give one empty file 100 million names
		list := ""
		for i := range 10 {
			list += fmt.Sprintf("%s\t%d\n", deep, i)
		}
		deep, long = folder(list), folder(long+"\t"+strings.Repeat("x", 999)+"\n")
	}
	for want, tree := range map[string]string{"too many files": deep, "xxx\", which is not in its scope": long} {
		at := w.git("commit-tree", "-p", base, "-m", "x", tree[len("040000 tree "):])
		if _, err := own.Take(ctx, w.tree, Candidate{Commit: at, Base: base, Paths: paths}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), want) || len(err.Error()) > 2000 {
			t.Errorf("%s: %.2000v", want, err)
		}
	}
}

// A merge can undo what the target got meanwhile. No commit on the way shows that, only the end.
func TestAMergeThatUndoes(t *testing.T) {
	own, _, w := begin(t)
	w.git("checkout", "-q", "-b", "work")
	w.commit("a", "a\n")
	w.git("checkout", "-q", "main")
	base := w.commit("docs/a.md", "somebody else's\n")
	w.must(git(ctx, own.Dir, nil, io.Discard, "fetch", "-q", w.tree, "main:refs/provider/new"))
	for how, want := range map[string]string{"ours": `"docs/a.md"`, "ort": "<nil>"} {
		w.git("checkout", "-q", "-B", how, "work")
		w.git("merge", "-q", "-s", how, "-m", "x", "main")
		if _, err := own.Take(ctx, w.tree, Candidate{Commit: w.git("rev-parse", "HEAD"), Base: base, Paths: []string{"a"}}); !strings.Contains(fmt.Sprint(err), want) {
			t.Error(how, err)
		}
	}
}

// A move takes a file away where it was. The pack holds what is new, and not the large file that the base has.
func TestAMove(t *testing.T) {
	own, _, w := begin(t)
	content := make([]byte, 9999)
	_, _ = rand.Read(content)
	base := w.commit("go.sum", string(content))
	w.must(git(ctx, own.Dir, nil, io.Discard, "fetch", "-q", w.tree, "main:refs/provider/new"))
	w.git("mv", "docs/a.md", "b")
	k := Candidate{Commit: w.commit("a", ""), Base: base, Paths: []string{"a", "b"}}
	if _, err := own.Take(ctx, w.tree, k); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `"docs/a.md"`) {
		t.Error(err)
	}
	k.Paths = paths
	if n, err := own.Take(ctx, w.tree, k); err != nil || n > 1000 {
		t.Error(n, err)
	}
}

func TestWhatJustFits(t *testing.T) {
	own, base, w := begin(t)
	w.write("../scan", "#!/bin/sh\n/bin/cat >/dev/null; echo []\n") // gitleaks takes a minute for this
	own.Scanner = filepath.Dir(w.tree) + "/scan"
	files := w.large((limit-2)/3, "a", "b", "src/c") // the base has two bytes
	w.git("checkout", "-q", "--detach", base)
	for what, commit := range map[string]string{"files": files, "new": w.large(limit-2000, "a")} {
		if _, err := own.Take(ctx, w.tree, Candidate{Commit: commit, Base: base, Paths: paths}); err != nil {
			t.Error(what, err)
		}
	}
	base = w.git("rev-parse", "HEAD") // the copy has it now, and what it holds isn't new
	if _, err := own.Take(ctx, w.tree, Candidate{Commit: w.large(limit-3000, "a"), Base: base, Paths: paths}); err != nil {
		t.Error("as much again:", err)
	}
}

func TestFaultsOfTheHost(t *testing.T) {
	own, base, w := begin(t)
	k := Candidate{Commit: w.commit("a", ""), Base: base, Paths: paths}
	w.git("repack", "-adq")
	pack, _ := filepath.Glob(w.tree + "/.git/objects/pack/*.pack")
	for name, mode := range map[string]os.FileMode{pack[0]: 0o644, filepath.Dir(pack[0]): 0o755} {
		w.must(os.Chmod(name, 0))
		if _, err := own.Take(ctx, w.tree, k); os.Getuid() != 0 && (err == nil || errors.Is(err, ErrRefused)) { // root reads it
			t.Errorf("%s can't be read: %v", name, err)
		}
		w.must(os.Chmod(name, mode))
	}
	w.must(errors.Join(os.RemoveAll(own.Dir + "/objects/pack")))
	worker{t, own.Dir}.write("objects/"+base[:2]+"/"+base[2:], "x")
	if _, err := own.Take(ctx, w.tree, k); err == nil || errors.Is(err, ErrRefused) {
		t.Error("a damaged copy:", err)
	}
}

// An attempt can know the ID of a text that isn't its own. PriFly's user may read that text, so nothing in the attempt's
// repository may say where it is.
func TestWhatBelongsToOthers(t *testing.T) {
	put := func(name, text string) error { return os.WriteFile(name, []byte(text), 0o644) }
	link := func(to, name string) error { return errors.Join(os.RemoveAll(name), os.Symlink(to, name)) }
	// Each gets the attempt's repository, and another one that has everything of the attempt's too, in one pack.
	for how, change := range map[string]func(git, others, pack string) error{
		"": func(git, others, pack string) error {
			return os.CopyFS(git+"/objects/pack", os.DirFS(others+"/objects/pack"))
		}, // it has the text
		"other objects":  func(git, others, pack string) error { return put(git+"/objects/info/alternates", others+"/objects") },
		"linked objects": func(git, others, pack string) error { return link(others+"/objects", git+"/objects") },
		"linked packs":   func(git, others, pack string) error { return link(others+"/objects/pack", git+"/objects/pack") },
		"a linked .git":  func(git, others, pack string) error { return link(others, git) },
		"a .git file": func(git, others, pack string) error {
			return errors.Join(os.RemoveAll(git), put(git, "gitdir: "+others))
		},
		"a common folder": func(git, others, pack string) error { return put(git+"/commondir", others) },
		"one beside": func(git, others, pack string) error {
			return errors.Join(os.Remove(git+"/HEAD"), os.CopyFS(git+"/..", os.DirFS(others)))
		},
		"a linked pack": func(git, others, pack string) error {
			return errors.Join(link(others+pack+".pack", git+pack+".pack"), link(others+pack+".idx", git+pack+".idx"))
		},
		"a list of packs": func(git, others, pack string) error { // it has the names first, after 12 bytes and a table with 12 for each part
			list, err := os.ReadFile(others + "/objects/pack/multi-pack-index")
			parts := int(list[6])
			first := 12 + 12*(parts+1)
			name := strings.Repeat("../", 40) + others[1:] + pack + ".idx"
			name += strings.Repeat("\x00", 4-len(name)%4)
			second := int(binary.BigEndian.Uint64(list[12+12+4:]))
			for at := 12 + 12 + 4; at < first; at += 12 {
				binary.BigEndian.PutUint64(list[at:], binary.BigEndian.Uint64(list[at:])+uint64(first+len(name)-second))
			}
			return errors.Join(err, put(git+"/objects/pack/multi-pack-index", string(list[:first])+name+string(list[second:])))
		},
	} {
		own, base, w := begin(t)
		o := worker{t, filepath.Dir(w.tree) + "/others"}
		at := w.commit("a", "another project's\n")
		w.must(os.CopyFS(o.tree, os.DirFS(w.tree)))
		id := w.git("rev-parse", "HEAD:a")
		w.must(errors.Join(os.Remove(w.tree+"/.git/objects/"+id[:2]+"/"+id[2:]), os.MkdirAll(w.tree+"/.git/objects/pack", 0o755)))
		o.git("repack", "-adq")
		o.git("multi-pack-index", "write")
		packs, _ := filepath.Glob(o.tree + "/.git/objects/pack/*.pack")
		w.must(change(w.tree+"/.git", o.tree+"/.git", "/objects/pack/"+strings.TrimSuffix(filepath.Base(packs[0]), ".pack")))
		if _, err := own.Take(ctx, w.tree, Candidate{Commit: at, Base: base, Paths: paths}); (err == nil) != (how == "") || err != nil && !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v", how, err)
		}
	}
}

func TestOnlyFourKindsOfFileAreLinked(t *testing.T) {
	one, pack := "objects/ab/"+strings.Repeat("c", 38), "objects/pack/pack-"+other
	_, _, w := begin(t)
	w.must(os.RemoveAll(w.tree + "/.git"))
	want := map[string]bool{one: true, pack + ".pack": true, pack + ".idx": true, "shallow": true}
	for _, name := range []string{one + "c", one + ".x", "x/" + one, "objects/x/" + one, pack, pack + ".idx.x", pack + ".rev", pack + ".keep", pack + ".promisor", pack + ".bitmap", "objects/pack/x.pack", "objects/pack/x" + pack[13:] + ".pack",
		"objects/pack/multi-pack-index", "objects/info/alternates", "objects/info/commit-graph", "config", "commondir", "HEAD", "packed-refs", "info/grafts", "x/shallow", "objects/ab/shallow", "shallow.lock", "xshallow", "refs/heads/shallow"} {
		want[name] = false
	}
	for name := range want {
		w.write(".git/"+name, "")
	}
	w.must(objects(ctx, w.tree+"/.git", w.tree+"/../theirs"))
	for name, linked := range want {
		if to, _ := os.Readlink(w.tree + "/../theirs/" + name); (to == w.tree+"/.git/"+name) != linked {
			t.Errorf("%s: linked to %q", name, to)
		}
	}
}

func TestTheLookAtTheFilesEndsInTime(t *testing.T) {
	_, _, w := begin(t)
	defer func(was time.Duration) { slow = was }(slow)
	slow = time.Nanosecond
	if err := files(ctx, w.tree+"/.git", func(string) error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
}

// A Worker can give one file very many names, and PriFly makes a link for each.
func TestVeryManyFiles(t *testing.T) {
	_, _, w := begin(t)
	repo, to := w.tree+"/.git", w.tree+"/../theirs"
	w.must(errors.Join(os.RemoveAll(repo+"/objects"), os.MkdirAll(repo+"/objects/ab", 0o755)))
	for i := range many + 1 {
		if i == many {
			w.must(errors.Join(objects(ctx, repo, to), os.RemoveAll(to)))
		}
		file := fmt.Sprintf("%s/x%d", repo, i/50_000) // it can't have many more names
		if i%50_000 == 0 {
			w.must(os.WriteFile(file, nil, 0o644))
		}
		w.must(os.Link(file, fmt.Sprintf("%s/objects/ab/%038x", repo, i)))
	}
	if err := objects(ctx, repo, to); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "more than 65536 files") {
		t.Error(err)
	}
}

func TestATreeUnderAnotherSpelling(t *testing.T) {
	own, base, w := begin(t)
	at := w.commit("a", "")
	t.Chdir(filepath.Dir(w.tree))
	for _, tree := range []string{"tree", w.tree + "/", w.tree + "/../tree"} {
		if _, err := own.Take(ctx, tree, Candidate{Commit: at, Base: base, Paths: paths}); err != nil {
			t.Error(tree, err)
		}
	}
}

func TestOneCheckAtATime(t *testing.T) {
	own, base, w := begin(t)
	w.write("../scan", "#!/bin/sh\ncat >/dev/null; echo x >>"+w.tree+"/../scans; until [ -e "+w.tree+"/../go ]; do sleep 0.01; done; echo []\n")
	own.Scanner = w.tree + "/../scan"
	k := Candidate{Commit: w.commit("a", "x\n"), Base: base, Paths: paths}
	scans := func() int { b, _ := os.ReadFile(w.tree + "/../scans"); return len(b) / 2 }
	ended := make(chan error, 2)
	check := func() { _, err := own.Take(ctx, w.tree, k); ended <- err }
	go check()
	for scans() == 0 {
		time.Sleep(time.Millisecond)
	}
	short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if _, err := (&Copy{own.Dir, own.Scanner}).Take(short, w.tree, k); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrRefused) {
		t.Error("a caller who gives up:", err)
	}
	if left, _ := filepath.Glob(w.tree + "/../.taken-*"); len(left) != 1 || scans() != 1 {
		t.Error("it began before the first had ended:", left, scans())
	}
	go check()
	w.write("../go", "")
	w.must(errors.Join(<-ended, <-ended))
	if scans() != 2 {
		t.Error("the second was not checked")
	}
}
