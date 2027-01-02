//go:build linux

package gittransport

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// others is how long the list of a tree's new files may take. Only a test changes it.
var others = 30 * time.Second

// Look is what Git shows of a commit that was taken, and of the tree that it came from.
type Look struct {
	Tree  string   // the commit's
	Paths []string // each file that differs from the base
	// Left is what the tree holds that isn't in the commit, but for what the commit says to ignore. An empty folder, a pipe
	// and a socket aren't seen: Git can't hold any of them. Nor is a change that the commit's own attributes undo. If a pipe is
	// called HEAD, only such pipes are named, and else only folders with a .git of their own where the commit has a file.
	Left []string
}

// Look compares a commit that Take brought here with the Worker's tree, which must have been given back. It reads the tree's
// files from a repository of PriFly's own, so nothing that the tree's Git folder names is run or counts. What to ignore, and
// the attributes, come from the commit alone.
func (c *Copy) Look(ctx context.Context, tree string, k Candidate) (l Look, err error) {
	tree, err = filepath.Abs(tree)
	if err != nil {
		return l, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(c.Dir), ".look-")
	if err != nil {
		return l, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := errors.Join(empty(ctx, dir), os.WriteFile(dir+"/objects/info/alternates", []byte(c.Dir+"/objects\n"), 0o600)); err != nil {
		return l, err
	}
	is, err := ask(ctx, dir, "rev-parse", "--verify", k.Commit+"^{tree}")
	if err != nil {
		return l, err
	}
	paths, err := ask(ctx, dir, "diff-tree", "-r", "-z", "--name-only", k.Base, k.Commit)
	if err != nil {
		return l, err
	}
	l.Tree, l.Paths = is, names(paths)
	l.Left, err = left(ctx, dir, tree, k.Commit)
	return l, err
}

// Unsaved is the commit that the tree of an ended attempt is at, and whether the tree holds more than that. Nobody checked
// the commit, so nothing of it gets into the copy. One with a submodule counts as more, whatever lies there: Git would go into
// that folder, and follow the settings of the Worker's repository there. Those can name programs to run, or hold Git up.
func (c *Copy) Unsaved(ctx context.Context, tree string) (commit string, more bool, err error) {
	if commit = Head(tree); commit == "" {
		return "", false, errors.New("its Git folder names no commit")
	}
	tree, err = filepath.Abs(tree)
	if err != nil {
		return "", false, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(c.Dir), ".look-")
	if err != nil {
		return "", false, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := objects(ctx, tree+"/.git", dir); err != nil {
		return "", false, err
	}
	within, stop := bounded(ctx, dir, 2*limit) // a few small folders can name a file very often
	defer stop()
	kinds, err := ask(within, dir, "ls-tree", "-r", "--format=%(objecttype)", commit)
	if err == nil && strings.Contains(kinds, "commit") {
		return commit, true, nil
	}
	var has []string
	if err == nil {
		has, err = left(within, dir, tree, commit)
	}
	if err != nil {
		return "", false, errors.Join(context.Cause(within), err)
	}
	return commit, len(has) > 0, nil
}

// Head is the commit that a tree's Git folder names, or "". A Worker wrote all of it: Git doesn't run here, and no link is
// followed.
func Head(tree string) string {
	root, err := os.OpenRoot(tree)
	if err != nil {
		return ""
	}
	defer root.Close()
	read := func(name string) string {
		if path.Clean(name) != name { // a ".." after a link leads elsewhere than it seems. Git gives no branch such a name
			return ""
		}
		for at := name; at != "."; at = path.Dir(at) {
			if s, err := root.Lstat(at); err != nil || s.IsDir() == (at == name) || !s.IsDir() && !s.Mode().IsRegular() || !s.IsDir() && s.Size() > 1<<20 {
				return ""
			}
		}
		b, _ := root.ReadFile(name)
		return strings.TrimSpace(string(b))
	}
	now := read(".git/HEAD")
	if ref, is := strings.CutPrefix(now, "ref: "); is {
		if now = read(".git/" + ref); now == "" {
			for line := range strings.Lines(read(".git/packed-refs")) {
				if id, name, _ := strings.Cut(strings.TrimSpace(line), " "); name == ref {
					now = id
				}
			}
		}
	}
	return commitID.FindString(now)
}

// holders asks cat-file what the commit has in place of each folder that holds one of gits. A Worker decides how many there are.
func holders(commit string, gits []string) string {
	var ask strings.Builder
	for _, name := range gits {
		ask.WriteString(commit + ":" + path.Dir(name[2:]) + "\x00")
	}
	return ask.String()
}

// left is what a tree holds that isn't in the commit. dir is a repository of PriFly's own that can read the commit, which has
// no submodule.
func left(ctx context.Context, dir, tree, commit string) (all []string, err error) {
	here := func(in string, args ...string) string {
		var out text
		if err == nil {
			err = git(ctx, dir, strings.NewReader(in), &out, append([]string{"--work-tree=" + tree, "--attr-source=" + commit}, args...)...)
		}
		return out.String()
	}
	// Git passes over the tree's own repository, and in silence over any other .git that isn't a whole one. For each it reads
	// HEAD, and would wait on a pipe.
	var gits []string
	err = errors.Join(err, filepath.WalkDir(tree, func(at string, d fs.DirEntry, err error) error {
		name := strings.TrimPrefix(at, tree+"/")
		if err = errors.Join(err, ctx.Err()); err != nil {
			return err
		} else if d.Name() == "HEAD" && d.Type() == fs.ModeNamedPipe {
			all = append(all, name)
		} else if d.Name() == ".git" && !strings.HasPrefix(name+"/", ".git/") {
			gits = append(gits, "./"+name) // so that no name in it means anything to Git
		}
		return nil
	}))
	if err != nil || len(all) > 0 {
		return all, err
	}
	// Where the commit has a file, and the tree a folder with a .git, diff opens the repository that this .git leads to, which can
	// hold a pipe in place of any file. Such a folder is a difference already, so Git isn't asked about this tree.
	for i, is := range names(here(holders(commit, gits), "cat-file", "--batch-check=%(objecttype)", "-Z")) {
		if is == "blob" {
			all = append(all, path.Dir(gits[i][2:]))
		}
	}
	if err != nil || len(all) > 0 {
		return all, err
	}
	here("", "read-tree", commit)
	all = append(all, names(here("", "diff", "--name-only", "-z"))...)
	// The commit's rules get a name in the index that no file of the tree has, so a rule that lies only in the tree hides nothing.
	// Whether they hide a .git, Git says only where nothing but the rules is. It fails if nothing is hidden, so one name always is.
	rules := filepath.Base(dir)
	err = errors.Join(err, os.MkdirAll(dir+"/info", 0o700), os.WriteFile(dir+"/info/exclude", []byte("/"+rules), 0o600), os.Mkdir(dir+"/rules", 0o700))
	here(here("", "ls-files", "-z", "--", ":(top,glob)**/.gitignore"), "-c", "core.symlinks=false", "--work-tree="+dir+"/rules", "checkout-index", "-z", "--stdin")
	here(strings.ReplaceAll(here("", "ls-files", "-s", "-z", "--", ":(top,glob)**/.gitignore"), ".gitignore\x00", rules+"\x00"), "update-index", "-z", "--index-info")
	here(here("", "ls-files", "-z", "--", ":(top,glob)**/"+rules), "update-index", "-z", "--skip-worktree", "--stdin")
	// In a folder that the commit doesn't have, this opens what a .git there leads to. It reads names only, so it is quick.
	whole := ctx
	ctx, stop := context.WithTimeout(whole, others)
	all = append(all, names(here("", "ls-files", "-z", "--others", "--directory", "--no-empty-directory", "--exclude-per-directory="+rules))...)
	stop()
	ctx = whole
	ignored := names(here(strings.Join(append(gits, rules), "\x00"), "--work-tree="+dir+"/rules", "check-ignore", "-z", "--stdin", "--no-index"))
	for _, name := range gits { // both in the same order
		if len(ignored) > 0 && ignored[0] == name {
			ignored = ignored[1:]
		} else {
			all = append(all, name[2:])
		}
	}
	return all, err
}

func names(list string) []string {
	return strings.FieldsFunc(list, func(r rune) bool { return r == 0 })
}
