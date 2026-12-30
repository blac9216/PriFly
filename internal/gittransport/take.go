//go:build linux

// Package gittransport brings what a Worker committed to the provider. A Worker's tree is hostile: Git runs what a
// repository's settings name, and reads what its files name anywhere on the host. So Git never opens the Worker's repository,
// only its stored objects. A commit is taken into a copy that is PriFly's own, checked there, and sent from there (C4, C7).
package gittransport

import (
	"bytes"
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
	Dir     string // an absolute path. Nobody else puts anything there
	Scanner string // the absolute path of gitleaks
}

const limit = 128 << 20 // what the files of a commit, and what is new in it, may come to: C4

const many = 1 << 16 // how many files are linked for one commit. Each link can take 4 KiB of PriFly's disk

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
func git(ctx context.Context, dir string, in io.Reader, out io.Writer, args ...string) error {
	return run(ctx, dir, in, out, nil, args...)
}

// run is git with more of an environment. A setting that Git finds there is in nobody's list of programs.
func run(ctx context.Context, dir string, in io.Reader, out io.Writer, more []string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, slow)
	defer cancel()
	git := exec.CommandContext(ctx, "sh", append([]string{"-c", `ulimit -d 1048576 && exec git "$@"`, "sh", "--git-dir=" + dir, "-c", "maintenance.auto=false", "-c", "fetch.fsckObjects=true",
		"-c", "protocol.allow=never", "-c", "protocol.file.allow=always"}, args...)...)
	git.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1"}, more...)
	var said tail
	git.Stdin, git.Stdout, git.Stderr = in, out, &said
	git.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Git starts others, and all of them end with it
	git.Cancel = func() error { return syscall.Kill(-git.Process.Pid, syscall.SIGKILL) }
	git.WaitDelay = 10 * time.Second
	err := git.Run()
	if t, ok := out.(*text); ok && t.over {
		return refused("it names too many files: a list of them passes %d MiB", limit>>21)
	} else if err != nil {
		return failed("git "+args[0], errors.Join(err, ctx.Err()), said)
	}
	return nil
}

// failed says how a program ended that says nothing about the commit, or that it got no more memory.
func failed(what string, err error, said []byte) error {
	if memory.Match(said) {
		what += " reached PriFly's limit of 1 GiB of memory. The commit, or the text, may be the cause, but this isn't certain"
	}
	return fmt.Errorf("%s: %w: %.1000q", what, err, bytes.TrimSpace(said))
}

// memory is what a program says if it gets no more.
var memory = regexp.MustCompile(`(?i)out of memory|cannot allocate memory`)

// text keeps what a program says, if that isn't too much: a few small folders can name more files than fit into any memory.
type text struct {
	strings.Builder
	over bool
}

func (t *text) Write(b []byte) (int, error) {
	if t.over = t.Len()+len(b) > limit/2; t.over {
		return 0, io.ErrShortWrite // so Git ends
	}
	return t.Builder.Write(b)
}

// ask runs Git here and returns what it says.
func ask(ctx context.Context, dir string, args ...string) (string, error) {
	var out text
	err := git(ctx, dir, nil, &out, args...)
	return strings.TrimSuffix(out.String(), "\n"), err
}

// empty makes a repository that has no setting, hook or template of anybody's.
func empty(ctx context.Context, dir string) error {
	return git(ctx, dir, nil, io.Discard, "init", "--quiet", "--bare", "--template=", "--initial-branch=none")
}

// Candidate is what an attempt says it has finished, and what it may have changed.
type Candidate struct {
	Commit string
	Base   string   // the commit of the target branch that it is built on. The copy has it
	Before string   // what its own branch holds at the provider now, or "" if there is no such branch
	Paths  []string // the files that may differ from Base, and folders, which end in "/"

	Own bool      // Before is a checkpoint of the same attempt, so Commit may be that one
	At  time.Time // of a checkpoint: when the attempt's files were copied
}

// ErrRefused is what a Worker has to put right. Whatever else goes wrong says nothing about its work.
var ErrRefused = errors.New("refused")

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, args...)...)
}

// theirs is what Git says if the commit itself is why it can't be copied: it isn't in the tree, or something that it
// needs is missing or damaged. Anything else, also a tree that Git can't open, isn't called the Worker's fault.
var theirs = regexp.MustCompile(`not our ref|(unable to|Could not) read [0-9a-f]{40}|bad tree object|is corrupt|did not receive expected object|fsck error`)

// turn is held by the one check that PriFly makes at a time. With Git and the scanner beside it, it may need over 2 GiB.
var turn = make(chan struct{}, 1)

// Take brings a commit from a Worker's tree into the copy, with all that it needs, if it passes every check, and
// returns how many bytes a pack of what is new takes. It waits while another commit is checked. The tree must have been given back, so that nothing can write to it.
// If tree is "", the copy has taken or joined the commit before, and it is only checked again.
func (c *Copy) Take(ctx context.Context, tree string, k Candidate) (pack int64, err error) {
	if !commitID.MatchString(k.Commit) || !commitID.MatchString(k.Base) || k.Before != "" && !commitID.MatchString(k.Before) {
		return 0, fmt.Errorf("not full commit IDs: %q", []string{k.Commit, k.Base, k.Before})
	}
	if tree == "" {
		return c.take(ctx, "", &k, func(to string) error {
			if _, err := ask(ctx, c.Dir, "show-ref", "--verify", "refs/taken/"+k.Commit); err != nil {
				return fmt.Errorf("the copy hasn't taken %s: %w", k.Commit, err)
			}
			return empty(ctx, to) // the check reads the commit from the copy
		})
	}
	tree, err = filepath.Abs(tree) // the links to its files lead there from anywhere
	if err != nil {
		return 0, err
	}
	return c.take(ctx, tree, &k, func(to string) error { return objects(ctx, tree+"/.git", to) })
}

// take is Take for a commit that bring puts into a new repository of PriFly's own at to. tree is "" if no Worker made it.
func (c *Copy) take(ctx context.Context, tree string, k *Candidate, bring func(to string) error) (pack int64, err error) {
	select {
	case turn <- struct{}{}:
		defer func() { <-turn }()
	case <-ctx.Done():
		return 0, fmt.Errorf("another commit is being checked: %w", ctx.Err())
	}
	dir, err := os.MkdirTemp(filepath.Dir(c.Dir), ".taken-")
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	// dir becomes a repository that can read what the copy has. Nothing gets from there into the copy before the last check.
	if err := errors.Join(empty(ctx, dir), os.WriteFile(dir+"/objects/info/alternates", []byte(c.Dir+"/objects\n"), 0o600)); err != nil {
		return 0, err
	}
	within, stop := bounded(ctx, dir, 2*limit)
	defer stop()
	if err := bring(dir + "/theirs"); err != nil {
		return 0, err
	}
	err = git(within, dir, nil, io.Discard, "fetch", "--quiet", "--no-tags", "--update-shallow", "--no-write-fetch-head", "--", dir+"/theirs", k.Commit+":refs/taken/new")
	if large := context.Cause(within); err != nil && errors.Is(large, ErrRefused) {
		return 0, large
	} else if err != nil && tree != "" && theirs.MatchString(err.Error()) && !memory.MatchString(err.Error()) {
		if ours := c.readable(ctx, tree); ours != nil {
			return 0, errors.Join(ours, err)
		}
		return 0, refused("it can't be taken from the tree: %w", err)
	} else if err != nil {
		return 0, err
	}
	for _, check := range []func(context.Context, string, Candidate) error{c.history, size, scope, c.secrets} {
		if err := check(ctx, dir, *k); err != nil {
			return 0, err
		}
	}
	n := counter(0)
	if err := git(ctx, dir, strings.NewReader(k.Commit+"\n^"+k.Base+"\n"), &n, "pack-objects", "--quiet", "--revs", "--stdout"); err != nil {
		return 0, err
	}
	return int64(n), git(ctx, c.Dir, nil, io.Discard, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", dir, "refs/taken/new:refs/taken/"+k.Commit)
}

// stored is what a repository keeps in files that name no other file: objects, packs with their lists of what is where in
// them, and the IDs of the commits at which its history is cut off. Git has more kinds, and none of them is needed.
var stored = regexp.MustCompile(`^(/objects/([0-9a-f]{2}/[0-9a-f]{38}|pack/pack-[0-9a-f]{40}\.(pack|idx))|/shallow)$`)

// folders is where those files are.
var folders = regexp.MustCompile(`^/objects(/[0-9a-f]{2}|/pack)?$`)

// objects makes a repository of PriFly's own at to, and links each stored file of the Worker's repository into it. So whatever
// that repository says, Git reads nothing outside it and the copy.
func objects(ctx context.Context, repo, to string) error {
	if err := empty(ctx, to); err != nil {
		return err
	}
	links := 0
	return files(ctx, repo, func(name string) error {
		if links++; links > many {
			return refused("its repository keeps its objects in more than %d files. git gc --prune=now puts them into a few", many)
		}
		at := to + name[len(repo):]
		return errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.Symlink(name, at))
	})
}

// files calls do for each stored file of the Worker's repository. It goes through no link of the Worker's, opens no folder
// that has no such file, keeps few names at a time, because a Worker decides how many there are, and ends in time.
func files(ctx context.Context, repo string, do func(name string) error) error {
	ctx, cancel := context.WithTimeout(ctx, slow)
	defer cancel()
	var look func(in string) error
	look = func(in string) error {
		folder, err := os.Open(repo + in)
		if err != nil {
			return err
		}
		defer func() { _ = folder.Close() }()
		for {
			some, err := folder.ReadDir(1000)
			for _, at := range some {
				bad, name := ctx.Err(), in+"/"+at.Name()
				if bad == nil && at.Type().IsRegular() && stored.MatchString(name) {
					bad = do(repo + name)
				} else if bad == nil && at.IsDir() && folders.MatchString(name) {
					bad = look(name)
				}
				if bad != nil {
					return bad
				}
			}
			if err == io.EOF {
				return nil
			} else if err != nil {
				return err
			}
		}
	}
	if at, err := os.Lstat(repo); err != nil || !at.IsDir() {
		return err // what is no folder has no such file
	}
	return look("")
}

type counter int64

func (n *counter) Write(b []byte) (int, error) { *n += counter(len(b)); return len(b), nil }

// readable says whether the copy is sound, and the host lets PriFly read the tree. If not, the commit isn't to blame.
func (c *Copy) readable(ctx context.Context, tree string) error {
	err := files(ctx, tree+"/.git", func(name string) error { return syscall.Access(name, 4) }) // 4 is to read
	return errors.Join(err, git(ctx, c.Dir, nil, io.Discard, "fsck", "--no-dangling", "--no-progress"))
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
		} else if from == k.Commit && (from == k.Base || !k.Own) {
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
