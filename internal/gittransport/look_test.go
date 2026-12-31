//go:build linux

package gittransport

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
