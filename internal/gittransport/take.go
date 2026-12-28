//go:build linux

// Package gittransport brings what a Worker committed to the provider. A Worker's tree is hostile: Git runs what a
// repository's settings name. So nothing runs in it but what a fetch starts to read it, which is made for a hostile tree.
// Its commit is taken into a copy that is PriFly's own, checked there, and sent from there (C4, C7).
//
// Nothing may use this package yet: Take doesn't look at size, scope or secrets before #637 is closed.
package gittransport

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Copy is PriFly's own copy of one repository at the provider. No attempt can write to it.
type Copy struct {
	Dir string // an absolute path. Nobody else puts anything there
}

const limit = 128 << 20 // what the files of a commit, and what is new in it, may come to: C4

var (
	slow     = 5 * time.Minute // for one Git command. Only a test changes it
	commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// tail keeps the end of what Git says. A Worker decides how much that is.
type tail []byte

func (t *tail) Write(b []byte) (int, error) {
	*t = append(*t, b...)
	*t = (*t)[max(0, len(*t)-1000):]
	return len(b), nil
}

// git runs Git in a repository of PriFly's own, with nothing from PriFly's environment. It reaches no other host. No
// process of it gets more than 1 GiB of memory: some files of a tree are read whole. A file of 128 MiB needs less than half.
func git(ctx context.Context, dir string, out io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, slow)
	defer cancel()
	git := exec.CommandContext(ctx, "sh", append([]string{"-c", `ulimit -d 1048576 && exec git "$@"`, "sh", "--git-dir=" + dir, "-c", "maintenance.auto=false", "-c", "fetch.fsckObjects=true",
		"-c", "protocol.allow=never", "-c", "protocol.file.allow=always"}, args...)...)
	git.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1"}
	var said tail
	git.Stdout, git.Stderr = out, &said
	git.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Git starts others, and all of them end with it
	git.Cancel = func() error { return syscall.Kill(-git.Process.Pid, syscall.SIGKILL) }
	git.WaitDelay = 10 * time.Second
	if err := git.Run(); err != nil {
		return fmt.Errorf("git %s: %w: %q", args[0], errors.Join(err, ctx.Err()), strings.TrimSpace(string(said)))
	}
	return nil
}

// ask runs Git here and returns what it says.
func ask(ctx context.Context, dir string, args ...string) (string, error) {
	var out strings.Builder
	err := git(ctx, dir, &out, args...)
	return strings.TrimSuffix(out.String(), "\n"), err
}

// empty makes a repository that has no setting, hook or template of anybody's.
func empty(ctx context.Context, dir string) error {
	return git(ctx, dir, io.Discard, "init", "--quiet", "--bare", "--template=", "--initial-branch=none")
}

// Candidate is what an attempt says it has finished.
type Candidate struct {
	Commit string
	Base   string // the commit of the target branch that it is built on. The copy has it
	Before string // what its own branch holds at the provider now, or "" if there is no such branch
}

// ErrRefused is what a Worker has to put right. Whatever else goes wrong says nothing about its work.
var ErrRefused = errors.New("the commit is refused")

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, args...)...)
}

// theirs is what Git says if the commit itself is why it can't be copied: it isn't in the tree, or something that it
// needs is missing or damaged. Anything else, also a tree that Git can't open, isn't called the Worker's fault.
var theirs = regexp.MustCompile(`not our ref|(unable to|Could not) read [0-9a-f]{40}|bad tree object|is corrupt|did not receive expected object|fsck error`)

// Take brings a commit from a Worker's tree into the copy, with all that it needs, if it passes every check. The tree must
// have been given back, so that nothing can write to it.
func (c *Copy) Take(ctx context.Context, tree string, k Candidate) (err error) {
	if !commitID.MatchString(k.Commit) || !commitID.MatchString(k.Base) || k.Before != "" && !commitID.MatchString(k.Before) {
		return fmt.Errorf("not full commit IDs: %q", []string{k.Commit, k.Base, k.Before})
	}
	dir, err := os.MkdirTemp(filepath.Dir(c.Dir), ".taken-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	// dir becomes a repository that can read what the copy has. Nothing gets from there into the copy before the last check.
	if err := errors.Join(empty(ctx, dir), os.WriteFile(dir+"/objects/info/alternates", []byte(c.Dir+"/objects\n"), 0o600)); err != nil {
		return err
	}
	within, stop := bounded(ctx, dir, 2*limit)
	defer stop()
	err = git(within, dir, io.Discard, "fetch", "--quiet", "--no-tags", "--update-shallow", "--no-write-fetch-head", "--", tree, k.Commit+":refs/taken/new")
	if large := context.Cause(within); err != nil && errors.Is(large, ErrRefused) {
		return large
	} else if err != nil && theirs.MatchString(err.Error()) {
		if ours := c.readable(ctx, tree); ours != nil {
			return errors.Join(ours, err)
		}
		return refused("it can't be taken from the tree: %w", err)
	} else if err != nil {
		return err
	}
	if err := c.history(ctx, dir, k); err != nil {
		return err
	}
	return git(ctx, c.Dir, io.Discard, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", dir, "refs/taken/new:refs/taken/"+k.Commit)
}

// readable says whether the copy is sound, and the host lets PriFly read the tree. If not, the commit isn't to blame.
func (c *Copy) readable(ctx context.Context, tree string) error {
	err := filepath.WalkDir(tree+"/.git/.", func(name string, _ os.DirEntry, err error) error { return cmp.Or(err, syscall.Access(name, 4)) }) // 4 is to read
	return errors.Join(err, git(ctx, c.Dir, io.Discard, "fsck", "--no-dangling", "--no-progress"))
}

// bounded gives a context that ends soon after the files in dir take more than most, so that a Worker can't fill the disk.
func bounded(ctx context.Context, dir string, most int64) (context.Context, func()) {
	ctx, end := context.WithCancelCause(ctx)
	go func() {
		for tick := time.Tick(20 * time.Millisecond); ctx.Err() == nil; <-tick {
			sum := int64(0)
			_ = filepath.WalkDir(dir, func(name string, _ os.DirEntry, _ error) error {
				if about, err := os.Lstat(name); err == nil { // it may be gone meanwhile
					sum += about.Size()
				}
				return nil
			})
			if sum > most {
				end(refused("more than %d MiB arrived", most>>20))
			}
		}
	}()
	return ctx, func() { end(nil) }
}

// history says whether the commit goes on from the base, and from what its branch holds already, with nothing beside.
func (c *Copy) history(ctx context.Context, dir string, k Candidate) error {
	if kind, err := ask(ctx, dir, "cat-file", "-t", k.Commit); err != nil || kind != "commit" {
		return cmp.Or(err, refused("it is no commit"))
	}
	for _, from := range []string{k.Base, cmp.Or(k.Before, k.Base)} {
		if _, err := ask(ctx, c.Dir, "cat-file", "-e", from+"^{commit}"); err != nil {
			return fmt.Errorf("the copy doesn't have %s: %w", from, err)
		} else if from == k.Commit {
			return refused("there is nothing new in it")
		} else if behind, err := ask(ctx, dir, "rev-list", "--count", from, "^"+k.Commit); err != nil {
			return err
		} else if behind != "0" {
			return refused("it doesn't go on from %s", from)
		}
	}
	if roots, err := ask(ctx, dir, "rev-list", "--max-parents=0", k.Commit, "^"+k.Base); err != nil {
		return err
	} else if roots != "" {
		return refused("it brings a history of its own")
	}
	return nil
}
