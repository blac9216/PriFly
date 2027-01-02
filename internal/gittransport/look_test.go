//go:build linux

package gittransport

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLook(t *testing.T) {
	c, base, w := begin(t)
	w.write(".gitignore", "*.log\n.gitattributes\n")
	w.write("src/.gitignore", "/out/\n/bin/\n")
	w.must(os.Rename(w.tree+"/docs/a.md", w.tree+"/docs/b.md"))
	k := Candidate{Base: base, Commit: w.commit("src/a.go", "// $Id$\n"), Paths: []string{"src/", "docs/", ".gitignore"}}
	w.write(".git/shallow", "nonsense")
	if _, err := c.Take(ctx, w.tree, k); err == nil || errors.Is(err, ErrRefused) {
		t.Error("a Git folder that can't be read says nothing about the commit", err)
	}
	w.must(os.Remove(w.tree + "/.git/shallow"))
	_, err := c.Take(ctx, w.tree, k)
	w.must(err)
	is := w.git("rev-parse", "HEAD^{tree}")
	mine := []string{"-c", "core.fsmonitor=false", "-c", "filter.x.clean=cat"}
	for _, step := range []struct {
		left string // everything that isn't in the commit by then
		do   func()
	}{
		{"", func() {}},
		{"", func() {
			w.write("a.log", "the commit ignores it")
			w.write("src/out/.gitignore", "!x\n")
			w.write("src/out/x", "and that")
			w.write("src/out/deep/.git", "and a repository there")
			w.write("src/bin/.git", "and one alone")
		}},
		// From here on, what Git asks in the tree runs a program, and everything new is left out.
		{"", func() {
			w.git("config", "core.fsmonitor", "touch "+filepath.Dir(w.tree)+"/ran")
			w.git("config", "filter.x.clean", "touch "+filepath.Dir(w.tree)+"/ran")
			w.write(".git/info/attributes", "* filter=x\n")
			w.write(".git/info/exclude", "*\n")
			w.write(".git/x/.git", "in the tree's own")
		}},
		{"src/a.go", func() { w.write("src/a.go", "// $Id: hidden $\n"); w.write(".gitattributes", "* ident\n") }},
		{"new/.git src/a.go", func() { w.write("new/.git/config", "x"); w.write("new/a.log", "") }},
		{":(x)/er/.git new/.git src/a.go", func() { w.write(":(x)/er/.git", "x") }},
		{"", func() {
			w.must(errors.Join(os.RemoveAll(w.tree+"/:(x)"), os.RemoveAll(w.tree+"/new"), os.Remove(w.tree+"/.gitattributes"), unix.Mkfifo(w.tree+"/.gitattributes", 0o600)))
			w.write("src/a.go", "// $Id$\n")
		}},
		{"z/.git/HEAD", func() { w.write("z/.git/x", ""); w.must(unix.Mkfifo(w.tree+"/z/.git/HEAD", 0o600)) }},
		{"src/b c.go", func() {
			w.must(errors.Join(os.RemoveAll(w.tree+"/z"), os.Remove(w.tree+"/.gitattributes")))
			w.write("src/b c.go", "new")
		}},
		{"src/a.go src/b c.go", func() { w.write("src/a.go", "b\n") }},
		{"src/a.go src/b c.go", func() { w.git(append(mine, "add", "-f", "src/a.go")...); w.must(os.Remove(w.tree + "/src/a.go")) }},
		{"docs/.gitignore docs/c.md src/a.go src/b c.go", func() { w.write("docs/.gitignore", "*\n"); w.write("docs/c.md", "hidden") }},
		{".gitignore docs/.gitignore docs/c.md src/a.go src/b c.go", func() { w.write(".gitignore", "*\n") }},
		{".gitignore docs/.gitignore docs/c.md src/.git src/a.go src/b c.go", func() { w.write("src/.git/config", "x") }},
		{".gitignore docs/.gitignore docs/c.md other/ other/.git src/.git src/a.go src/b c.go", func() { w.git(append(mine, "init", "-q", "other")...) }},
		{".gitignore docs docs/b.md other/ other/.git src/.git src/a.go src/b c.go", func() {
			w.must(os.Rename(w.tree+"/docs", w.tree+"/../docs"))
			w.must(os.Symlink("../docs", w.tree+"/docs"))
		}},
	} {
		step.do()
		l, err := c.Look(ctx, w.tree, k)
		w.must(err)
		slices.Sort(l.Left)
		if got := strings.Join(l.Left, " "); got != step.left {
			t.Errorf("left %q, want %q", got, step.left)
		}
		if l.Tree != is || !slices.Equal(l.Paths, []string{".gitignore", "docs/a.md", "docs/b.md", "src/.gitignore", "src/a.go"}) {
			t.Errorf("%+v", l)
		}
	}
	if _, err := os.Stat(w.tree + "/../ran"); !errors.Is(err, os.ErrNotExist) {
		t.Error("a program that the tree names was run", err)
	}
	k.Commit = other
	if _, err := c.Look(ctx, w.tree, k); err == nil || errors.Is(err, ErrRefused) {
		t.Error("a commit that wasn't taken", err)
	}
	if all, _ := os.ReadDir(filepath.Dir(c.Dir)); slices.ContainsFunc(all, func(f os.DirEntry) bool { return strings.HasPrefix(f.Name(), ".look-") }) {
		t.Error("something is left behind")
	}
}

func TestWhatAnAttemptLeft(t *testing.T) {
	c, _, w := begin(t)
	real, err := exec.LookPath("git")
	w.must(err)
	last := w.commit("src/a.go", "password = 'not looked for here'\n")
	strange := worker{t, w.tree + "/../strange"}
	w.must(os.Mkdir(strange.tree, 0o755))
	strange.git("init", "-q")
	theirs := strange.commit("a", "another project's")
	w.must(errors.Join(os.Remove(w.tree+"/.git/config"), unix.Mkfifo(w.tree+"/.git/config", 0o600))) // Git would wait for it
	for _, step := range []struct {
		do     func()
		commit string
		more   bool
		why    string
	}{
		{func() {}, last, false, ""},
		{func() { w.write("src/b.go", "new") }, last, true, ""},
		{func() { w.must(os.Remove(w.tree + "/src/b.go")); w.write("new/.git", "x") }, last, true, ""},
		{func() { w.must(errors.Join(os.RemoveAll(w.tree+"/new"), unix.Mkfifo(w.tree+"/.gitattributes", 0o600))) }, last, false, ""},
		{func() { w.write("src/a.go", "b") }, last, true, ""},
		{func() {
			w.write(".git/HEAD", theirs)
			w.write(".git/objects/info/alternates", strange.tree+"/.git/objects\n")
		}, "", false, "not a tree object"},
		{func() {
			w.write(".git/HEAD", last)
			w.write("../git", "#!/bin/sh\ncase \"$*\" in *read-tree*) truncate -s 257M ${1#*=}/a; exec sleep 60; esac\nexec "+real+" \"$@\"\n")
			t.Setenv("PATH", filepath.Dir(w.tree)+":"+os.Getenv("PATH"))
		}, "", false, "refused: more than 256 MiB arrived"},
		{func() { w.write(".git/HEAD", "x") }, "", false, "names no commit"},
		{func() { w.must(os.RemoveAll(w.tree + "/.git")) }, "", false, "names no commit"},
	} {
		step.do()
		if at, more, err := c.Unsaved(ctx, w.tree); at != step.commit || more != step.more || (err == nil) != (step.why == "") || err != nil && !strings.Contains(err.Error(), step.why) {
			t.Error(at, more, err, step.why)
		}
	}
	if _, err := ask(ctx, c.Dir, "cat-file", "-e", last); err == nil {
		t.Error("a commit that nobody checked stays in the copy")
	}
	if all, _ := filepath.Glob(filepath.Dir(c.Dir) + "/.look-*"); len(all) != 0 {
		t.Error("it leaves", all)
	}
}

func TestHead(t *testing.T) {
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for name, c := range map[string]struct {
		files map[string]string // what begins with "->" is a link, and "|" is a pipe
		want  string
	}{
		"detached":        {map[string]string{"HEAD": a + "\n"}, a},
		"a branch":        {map[string]string{"HEAD": "ref: refs/heads/x\n", "refs/heads/x": b + "\n", "packed-refs": a + " refs/heads/x\n"}, b},
		"a packed one":    {map[string]string{"HEAD": "ref: refs/heads/x\n", "packed-refs": "# pack-refs\n" + b + " refs/heads/x\n" + a + " refs/heads/xy\n"}, b},
		"no commit yet":   {map[string]string{"HEAD": "ref: refs/heads/x\n"}, ""},
		"out of the tree": {map[string]string{"HEAD": "ref: ../../secret\n", "../../secret": a}, ""},
		"no name":         {map[string]string{"HEAD": "-" + a + "\n"}, ""},
		"a large file":    {map[string]string{"HEAD": a + strings.Repeat("\n", 1<<20)}, ""},
		"a link":          {map[string]string{"HEAD": "->there", "there": a}, ""},
		"a linked folder": {map[string]string{"HEAD": "ref: refs/x\n", "refs": "->other", "other/x": a}, ""},
		"up from a link":  {map[string]string{"HEAD": "ref: a/../p\n", "p": a, "a": "->sub/deep", "sub/deep/x": "", "sub/p": "|"}, ""}, // to a pipe
		"and to a file":   {map[string]string{"HEAD": "ref: a/../p\n", "p": "x", "a": "->sub/deep", "sub/deep/x": "", "sub/p": a}, ""},
		"a pipe":          {map[string]string{"HEAD": "|"}, ""}, // reading one never ends
		"a folder":        {map[string]string{"HEAD/x": a}, ""},
		"nothing":         {nil, ""},
	} {
		w := worker{t, t.TempDir() + "/a"}
		for file, text := range c.files {
			w.write(".git/"+file, text)
			if to, is := strings.CutPrefix(text, "->"); is {
				w.must(errors.Join(os.Remove(w.tree+"/.git/"+file), os.Symlink(to, w.tree+"/.git/"+file)))
			} else if text == "|" {
				w.must(errors.Join(os.Remove(w.tree+"/.git/"+file), unix.Mkfifo(w.tree+"/.git/"+file, 0o600)))
			}
		}
		if got := Head(w.tree); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// No repository that a .git in the tree leads to holds PriFly up.
func TestALookThatCouldWait(t *testing.T) {
	c, base, w := begin(t)
	k := Candidate{Base: base, Commit: w.commit("src/a.go", "a\n"), Paths: []string{"src/"}}
	_, err := c.Take(ctx, w.tree, k)
	w.must(err)
	defer func(was time.Duration) { others = was }(others)
	others = 2 * time.Second
	away := t.TempDir() + "/away"
	w.write("a/.git", "") // not the only one, and the first
	for _, pipe := range []string{"HEAD", "commondir", "packed-refs"} {
		w.must(os.RemoveAll(away))
		w.git("init", "-q", "--bare", away)
		_ = os.Remove(away + "/" + pipe)
		w.must(unix.Mkfifo(away+"/"+pipe, 0o600))
		for _, folder := range []string{"new: x\ny", "src/a.go"} { // the commit has the second one as a file
			w.must(os.RemoveAll(w.tree + "/" + folder))
			w.write(folder+"/.git", "gitdir: "+away+"\n")
			w.write(folder+"/b.go", "")
			start := time.Now()
			l, err := c.Look(ctx, w.tree, k)
			if took := time.Since(start); took > time.Minute || err == nil && len(l.Left) == 0 || errors.Is(err, ErrRefused) {
				t.Errorf("%s in %q: %v %v after %v", pipe, folder, l.Left, err, took)
			}
			if folder == "src/a.go" && (err != nil || !slices.Equal(l.Left, []string{folder})) {
				t.Errorf("%s: it isn't told that the file is a folder now: %v %v", pipe, l.Left, err)
			}
			w.must(os.RemoveAll(w.tree + "/" + folder))
		}
	}
	w.must(os.RemoveAll(w.tree + "/a"))
	w.write("src/a.go", "") // an honest tree, whose files take longer to read than their names
	w.must(os.Truncate(w.tree+"/src/a.go", 2<<30))
	start := time.Now()
	if l, err := c.Look(ctx, w.tree, k); err != nil || !slices.Equal(l.Left, []string{"src/a.go"}) {
		t.Error(l.Left, err)
	}
	if took := time.Since(start); took < others {
		t.Error("the files were read too quickly to prove anything:", took)
	}
}

// A Worker decides how many folders hold a .git. What Git is asked about them is put together once, and not once for each.
func TestManyFoldersWithAGit(t *testing.T) {
	gits := slices.Repeat([]string{"./" + strings.Repeat("a", 200) + "/.git"}, 2000)
	var was, is runtime.MemStats
	runtime.ReadMemStats(&was)
	all := holders("c", gits)
	runtime.ReadMemStats(&is)
	if took := is.TotalAlloc - was.TotalAlloc; len(names(all)) != len(gits) || took > uint64(20*len(all)) {
		t.Errorf("%d names, and %d bytes for a text of %d", len(names(all)), took, len(all))
	}
}

// Git goes into the folder of a submodule, and there by the settings of a repository that is the Worker's.
func TestAnAttemptLeftASubmodule(t *testing.T) {
	for _, what := range []string{"nothing", "a pipe", "core.fsmonitor", "filter.z.clean"} {
		c, _, w := begin(t)
		sub, away := worker{t, w.tree + "/src/sub"}, t.TempDir()
		w.must(os.MkdirAll(sub.tree, 0o755))
		sub.git("init", "-q")
		id := sub.commit("f", "a")
		w.git("update-index", "--add", "--cacheinfo", "160000,"+id+",src/sub")
		w.git("commit", "-q", "-m", "a submodule")
		at := w.git("rev-parse", "HEAD")
		w.must(os.WriteFile(away+"/run", []byte("#!/bin/sh\necho > "+away+"/ran\n"), 0o755))
		ran := func() bool { _, err := os.Stat(away + "/ran"); return err == nil }
		switch what {
		case "a pipe":
			w.must(errors.Join(os.Rename(sub.tree+"/.git", away+"/git"), os.Remove(away+"/git/config"), unix.Mkfifo(away+"/git/config", 0o600)))
			w.write("src/sub/.git", "gitdir: "+away+"/git\n")
		case "core.fsmonitor", "filter.z.clean": // each names a program
			sub.write(".git/info/attributes", "* filter=z\n")
			sub.write("f", "b")
			sub.git("config", what, away+"/run")
			sub.git("status")
			if !ran() && os.Getenv("CI") != "" {
				t.Error("Git doesn't run it in any case, so this proves nothing")
			}
			_ = os.Remove(away + "/ran") // some Git here may be one that runs none
		}
		start := time.Now()
		commit, more, err := c.Unsaved(ctx, w.tree)
		if took := time.Since(start); commit != at || !more || err != nil || ran() || took > time.Minute {
			t.Errorf("%s: %s %v %v after %v, and the program ran: %v", what, commit, more, err, took, ran())
		}
	}
}
