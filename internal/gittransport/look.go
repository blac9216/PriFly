//go:build linux

package gittransport

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Look is what Git shows of a commit that was taken, and of the tree that it came from.
type Look struct {
	Tree  string   // the commit's
	Paths []string // each file that differs from the base
	// Left is what the tree holds that isn't in the commit, but for what the commit says to ignore. An empty folder, a pipe
	// and a socket aren't seen: Git can't hold any of them. Nor is a change that the commit's own attributes undo. If a pipe is
	// called HEAD, only such pipes are named.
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
	here := func(in string, args ...string) string {
		var out text
		if err == nil {
			err = git(ctx, dir, strings.NewReader(in), &out, append([]string{"--work-tree=" + tree, "--attr-source=" + k.Commit}, args...)...)
		}
		return out.String()
	}
	l.Tree = strings.TrimSpace(here("", "rev-parse", "--verify", k.Commit+"^{tree}"))
	l.Paths = names(here("", "diff-tree", "-r", "-z", "--name-only", k.Base, k.Commit))
	// Git passes over the tree's own repository, and in silence over any other .git that isn't a whole one. For each it reads
	// HEAD, and would wait on a pipe.
	var gits []string
	err = errors.Join(err, filepath.WalkDir(tree, func(at string, d fs.DirEntry, err error) error {
		name := strings.TrimPrefix(at, tree+"/")
		if err = errors.Join(err, ctx.Err()); err != nil {
			return err
		} else if d.Name() == "HEAD" && d.Type() == fs.ModeNamedPipe {
			l.Left = append(l.Left, name)
		} else if d.Name() == ".git" && !strings.HasPrefix(name+"/", ".git/") {
			gits = append(gits, "./"+name) // so that no name in it means anything to Git
		}
		return nil
	}))
	if err != nil || len(l.Left) > 0 {
		return l, err
	}
	here("", "read-tree", k.Commit)
	l.Left = append(l.Left, names(here("", "diff", "--name-only", "-z"))...)
	// The commit's rules get a name in the index that no file of the tree has, so a rule that lies only in the tree hides nothing.
	// Whether they hide a .git, Git says only where nothing but the rules is. It fails if nothing is hidden, so one name always is.
	rules := filepath.Base(dir)
	err = errors.Join(err, os.MkdirAll(dir+"/info", 0o700), os.WriteFile(dir+"/info/exclude", []byte("/"+rules), 0o600), os.Mkdir(dir+"/rules", 0o700))
	here(here("", "ls-files", "-z", "--", ":(top,glob)**/.gitignore"), "-c", "core.symlinks=false", "--work-tree="+dir+"/rules", "checkout-index", "-z", "--stdin")
	here(strings.ReplaceAll(here("", "ls-files", "-s", "-z", "--", ":(top,glob)**/.gitignore"), ".gitignore\x00", rules+"\x00"), "update-index", "-z", "--index-info")
	here(here("", "ls-files", "-z", "--", ":(top,glob)**/"+rules), "update-index", "-z", "--skip-worktree", "--stdin")
	l.Left = append(l.Left, names(here("", "ls-files", "-z", "--others", "--directory", "--no-empty-directory", "--exclude-per-directory="+rules))...)
	ignored := names(here(strings.Join(append(gits, rules), "\x00"), "--work-tree="+dir+"/rules", "check-ignore", "-z", "--stdin", "--no-index"))
	for _, name := range gits { // both in the same order
		if len(ignored) > 0 && ignored[0] == name {
			ignored = ignored[1:]
		} else {
			l.Left = append(l.Left, name[2:])
		}
	}
	return l, err
}

func names(list string) []string {
	return strings.FieldsFunc(list, func(r rune) bool { return r == 0 })
}
