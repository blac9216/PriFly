//go:build linux

package gittransport

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestAFileOfACommit(t *testing.T) {
	top := t.TempDir()
	c, w := &Copy{Dir: top + "/copy.git"}, worker{t, top + "/tree"}
	w.must(os.Mkdir(w.tree, 0o755))
	w.git("init", "-q", "-b", "main")
	big := strings.Repeat("x", document)
	files := map[string]string{"AGENTS.md": "one\n\n", "big": big, "folder/a": "a", "[a]*": "odd", "empty": ""}
	for name, text := range files {
		w.write(name, text)
	}
	w.write("bigger", big+"x")
	w.must(os.Chmod(w.tree+"/AGENTS.md", 0o644)) // the others are programs
	w.must(os.Symlink("AGENTS.md", w.tree+"/link"))
	first := w.commit("last", "")
	w.git("update-index", "--add", "--cacheinfo", "160000,"+first+",module")
	w.git("commit", "-q", "-m", "a submodule")
	commit := w.git("rev-parse", "HEAD")
	w.must(empty(ctx, c.Dir))
	w.must(git(ctx, c.Dir, nil, io.Discard, "fetch", "-q", w.tree, "main:refs/provider/main"))
	w.write("AGENTS.md", "later")
	for name, want := range files {
		if b, found, err := c.File(ctx, commit, name); err != nil || !found || string(b) != want {
			t.Errorf("%s: %v %.20q %v", name, found, b, err)
		}
	}
	for _, name := range []string{"none", "folder", "folder/", "link", "module", "[A]GENTS.md", ":/AGENTS.md", ":(top)AGENTS.md", "../x", "", "--name-only"} {
		if b, found, _ := c.File(ctx, commit, name); found || len(b) > 0 {
			t.Errorf("%q is a file: %.20q", name, b)
		}
	}
	for _, name := range []string{"none", "folder", "link", "module"} { // that it isn't there is an answer, and no fault
		if _, _, err := c.File(ctx, commit, name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, wrong := range []string{"", "HEAD", "refs/provider/main", "--help", strings.Repeat("0", 40)} {
		if _, found, err := c.File(ctx, wrong, "AGENTS.md"); err == nil || found {
			t.Error(wrong, found, err)
		}
	}
	if _, found, err := c.File(ctx, commit, "bigger"); err == nil || found {
		t.Error("a file that is too long is given")
	}
}
