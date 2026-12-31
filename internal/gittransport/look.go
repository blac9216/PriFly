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
	// and a socket aren't seen: Git can't hold any of them. Nor is a change that the commit's own attributes undo.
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
	here("", "read-tree", k.Commit)
	l.Left = append(l.Left, names(here("", "diff", "--name-only", "-z"))...)
	// The commit's rules get a name in the index that no file of the tree has, so a rule that lies only in the tree hides nothing.
	rules := filepath.Base(dir)
	here(strings.ReplaceAll(here("", "ls-files", "-s", "-z", "--", ":(top,glob)**/.gitignore"), ".gitignore\x00", rules+"\x00"), "update-index", "-z", "--index-info")
	here(here("", "ls-files", "-z", "--", ":(top,glob)**/"+rules), "update-index", "-z", "--skip-worktree", "--stdin")
	others := func(more string) []string {
		return names(here("", "ls-files", "-z", "--others", "--directory", "--exclude-per-directory="+rules, more))
	}
	l.Left = append(l.Left, others("--no-empty-directory")...)
	if err != nil {
		return l, err
	}
	known := map[string]bool{} // folders that are named by now, or that the commit ignores
	for _, name := range append(others("--ignored"), l.Left...) {
		known[filepath.Join(tree, name)] = strings.HasSuffix(name, "/")
	}
	// Git passes over the tree's own repository, and in silence over any other .git that isn't a whole one.
	return l, errors.Join(err, filepath.WalkDir(tree, func(at string, d fs.DirEntry, err error) error {
		if err = errors.Join(err, ctx.Err()); err != nil {
			return err
		} else if known[at] {
			return fs.SkipDir
		} else if d.Name() != ".git" {
			return nil
		} else if at != filepath.Join(tree, ".git") {
			l.Left = append(l.Left, strings.TrimPrefix(at, tree+"/"))
		}
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	}))
}

func names(list string) []string {
	return strings.FieldsFunc(list, func(r rune) bool { return r == 0 })
}
