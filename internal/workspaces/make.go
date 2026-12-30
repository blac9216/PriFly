//go:build linux

package workspaces

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Make makes a new place, with an empty cache and exactly the files of one commit. repo is PriFly's own copy of the
// repository, never a folder that an attempt could write to: Git runs what a repository's settings name.
// Everything belongs to this process's user. Give passes it on. A place that exists is refused, with fs.ErrExist. One
// that was cut short is never seen: it gets its name only once it is whole.
func (f Folders) Make(ctx context.Context, p Place, repo, commit string) (err error) {
	at, err := f.path(p)
	if err != nil {
		return err
	}
	if !commitID.MatchString(commit) {
		return fmt.Errorf("%q is not a full commit ID", commit)
	} else if !filepath.IsAbs(repo) {
		return fmt.Errorf("%q is not a repository of this host, written in full", repo)
	}
	if _, err := os.Lstat(at); err == nil {
		return fmt.Errorf("%s: %w", at, fs.ErrExist)
	}
	part := aside(at)
	if err := errors.Join(os.RemoveAll(part), os.MkdirAll(filepath.Dir(at), 0o755)); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(part))
		}
	}()
	tree := filepath.Join(part, "tree")
	for _, dir := range []string{part, tree, filepath.Join(part, "cache")} { // part is closed, so what an attempt opens to everybody stays inside
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--template="},
		{"fetch", "--quiet", "--no-write-fetch-head", "--", repo, commit}, // only what this commit needs
		{"checkout", "--quiet", "--detach", commit},
	} {
		git := exec.CommandContext(ctx, "git", append([]string{"-C", tree}, args...)...)
		git.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=/", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
		if out, err := git.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	return os.Rename(part, at)
}

// aside is the name of a place that is not whole. No Work Item or attempt can have it.
func aside(at string) string { return filepath.Join(filepath.Dir(at), "."+filepath.Base(at)) }

// Remove takes a place away, if there is one. It must belong to this process's user again: Give it back first.
func (f Folders) Remove(p Place) error {
	at, err := f.path(p)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(aside(at)); err != nil {
		return err
	}
	if err := os.Rename(at, aside(at)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(aside(at))
}
