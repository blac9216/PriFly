//go:build linux

package gittransport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/providerops"
)

// drift gives a copy with a candidate that changed src/a.go, and a target branch with what theirs did since.
func drift(t *testing.T, ours, theirs func(w worker)) (c *Copy, k Candidate, w worker) {
	t.Helper()
	c, first, w := begin(t)
	ours(w)
	candidate := w.say("ours")
	w.git("checkout", "-q", "-b", "theirs", first)
	theirs(w)
	w.git("add", "-A")
	w.git("commit", "-q", "--date=2001-02-03T04:05:06Z", "-m", "theirs")
	target := w.git("rev-parse", "HEAD")
	w.must(git(ctx, c.Dir, nil, io.Discard, "fetch", "-q", w.tree, candidate+":refs/taken/"+candidate, target+":refs/provider/main"))
	return c, Candidate{Base: target, Before: candidate, Paths: []string{"src/"}}, w
}

// writes gives a side that writes these files.
func writes(files ...string) func(w worker) {
	return func(w worker) {
		for i := 0; i < len(files); i += 2 {
			w.write(files[i], files[i+1])
		}
	}
}

func (w worker) nothingLeft(refs string) {
	w.Helper()
	left, err := filepath.Glob(filepath.Dir(w.tree) + "/.*")
	if err != nil || len(left) != 0 {
		w.Error("something is left:", left, err)
	}
	if got, err := ask(ctx, filepath.Dir(w.tree)+"/copy.git", "for-each-ref", "--format=%(refname)"); err != nil || strings.TrimSpace(strings.ReplaceAll(got, "\n", " ")) != refs {
		w.Errorf("the copy has %q, not %q: %v", got, refs, err)
	}
}

func TestJoin(t *testing.T) {
	c, k, w := drift(t, writes("src/a.go", "ours\n"), writes("docs/a.md", "theirs\n"))
	j, err := c.Join(ctx, k)
	w.must(err)
	for file, want := range map[string]string{"src/a.go": "ours", "docs/a.md": "theirs"} {
		if got, err := ask(ctx, c.Dir, "show", j.Commit+":"+file); got != want {
			t.Errorf("%s: %q, %v", file, got, err)
		}
	}
	at := w.git("show", "--no-patch", "--format=%ct", k.Base)
	if got, err := ask(ctx, c.Dir, "show", "--no-patch", "--format=%P %T %an %ae %at %cn %ce %ct", "refs/taken/"+j.Commit); got != k.Before+" "+k.Base+" "+j.Tree+strings.Repeat(" PriFly prifly@localhost "+at, 2) {
		t.Error(got, err)
	}
	if again, err := c.Join(ctx, k); err != nil || again.Commit != j.Commit {
		t.Error("the same two gave", again, err)
	}
	refs := []string{"refs/taken/" + j.Commit, "refs/taken/" + k.Before}
	slices.Sort(refs)
	w.nothingLeft("refs/provider/main " + strings.Join(refs, " "))
	if _, err := c.take(ctx, "", &Candidate{Commit: other}, func(to string) error { return empty(ctx, to) }); err == nil || errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "/.git") {
		t.Error("a Worker is to blame for what PriFly made:", err)
	}
	k.Before = j.Commit
	if j, err := c.Join(ctx, k); !errors.Is(err, ErrCurrent) || j.Commit != "" {
		t.Error("it has everything already:", j, err)
	}
}

// missing takes something of a commit away from the copy.
func missing(what string) func(w worker, c *Copy, k *Candidate) {
	return func(w worker, c *Copy, k *Candidate) {
		id, err := ask(ctx, c.Dir, "rev-parse", strings.NewReplacer("ours", k.Before, "theirs", k.Base, "first", k.Base+"^").Replace(what))
		packs, _ := filepath.Glob(c.Dir + "/objects/pack/*.pack")
		for _, pack := range packs {
			raw, _ := os.ReadFile(pack)
			err = errors.Join(err, os.Remove(pack), git(ctx, c.Dir, bytes.NewReader(raw), io.Discard, "unpack-objects", "-q"))
		}
		w.must(errors.Join(err, os.Remove(c.Dir+"/objects/"+id[:2]+"/"+id[2:])))
	}
}

func TestWhatPriFlyDoesNotJoin(t *testing.T) {
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for name, x := range map[string]struct {
		ours, theirs func(worker)
		change       func(w worker, c *Copy, k *Candidate)
		ctx          context.Context
		want         error // or nil for one that says nothing about the work
		says         string
		conflicts    []string
	}{
		"a conflict":          {ours: writes("src/a.go", "ours\n", "src/b c.go", "ours\n"), theirs: writes("src/a.go", "theirs\n", "src/b c.go", "theirs\n"), want: ErrConflict, conflicts: []string{"src/a.go", "src/b c.go"}},
		"the same change":     {theirs: writes("src/a.go", "ours\n", "docs/a.md", "theirs\n"), want: ErrNothing},
		"out of scope":        {change: func(_ worker, _ *Copy, k *Candidate) { k.Paths = []string{"docs/"} }, want: ErrRefused, says: "src/a.go"},
		"a secret":            {ours: writes("src/a.go", secret+"\n"), want: ErrRefused, says: "secret"},
		"an unknown target":   {change: func(_ worker, _ *Copy, k *Candidate) { k.Base = other }, says: "rev-list"},
		"a name":              {change: func(_ worker, _ *Copy, k *Candidate) { k.Base = "refs/provider/main" }, says: "not full"},
		"another name":        {change: func(_ worker, _ *Copy, k *Candidate) { k.Before = "refs/taken/x" }, says: "not full"},
		"nobody waits":        {ctx: gone, says: "context canceled"},
		"no scanner":          {change: func(_ worker, c *Copy, _ *Candidate) { c.Scanner = "/nowhere" }, says: "nowhere"},
		"a file is missing":   {change: missing("ours:src/a.go"), says: "missing"},
		"a folder is missing": {change: missing("ours^{tree}"), says: "bad tree"},
		"nor in the target":   {change: missing("theirs:docs"), says: "bad tree"},
		"nor in the first":    {ours: writes("docs/b", "ours\n"), theirs: writes("docs/c", "theirs\n"), change: missing("first:docs"), says: "bad tree"},
		"Git fails": {change: func(w worker, _ *Copy, _ *Candidate) {
			w.write("../bin/git", "#!/bin/sh\ncase \"$*\" in *merge-tree*) exit 1; esac\nPATH=${PATH#*:}\nexec git \"$@\"\n")
			w.Setenv("PATH", filepath.Dir(w.tree)+"/bin:"+os.Getenv("PATH"))
		}, says: "git merge-tree"},
	} {
		t.Run(name, func(t *testing.T) {
			if x.ours == nil {
				x.ours = writes("src/a.go", "ours\n")
			}
			if x.theirs == nil {
				x.theirs = writes("docs/a.md", "theirs\n")
			}
			c, k, w := drift(t, x.ours, x.theirs)
			refs := "refs/provider/main refs/taken/" + k.Before
			if x.change != nil {
				x.change(w, c, &k)
			}
			if x.ctx == nil {
				x.ctx = ctx
			}
			j, err := c.Join(x.ctx, k)
			if err == nil || j.Commit != "" || !slices.Equal(j.Conflicts, x.conflicts) || !strings.Contains(err.Error(), x.says) {
				t.Errorf("%+v %v", j, err)
			}
			for _, is := range []error{ErrCurrent, ErrNothing, ErrConflict, ErrRefused} {
				if errors.Is(err, is) != (is == x.want) {
					t.Errorf("is it %q: %v", is, err)
				}
			}
			w.nothingLeft(refs)
		})
	}
}

// A Worker corrects what PriFly joined. Beside the target branch's commit it changed only its own files, but beside the
// commit that the attempt before it began on, it seems to have changed the target branch's too.
func TestACorrectionOfAJoinedCandidate(t *testing.T) {
	c, k, w := drift(t, writes("src/a.go", "ours\n"), writes("docs/a.md", "theirs\n"))
	j, err := c.Join(ctx, k)
	w.must(err)
	first := w.git("merge-base", k.Before, k.Base)
	w.git("fetch", "-q", c.Dir, "refs/taken/"+j.Commit)
	w.git("checkout", "-q", j.Commit)
	k.Before, k.Commit = j.Commit, w.commit("src/a.go", "corrected\n")
	if _, err := c.Take(ctx, w.tree, k); err != nil {
		t.Error(err)
	}
	k.Base = first
	if _, err := c.Take(ctx, w.tree, k); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "docs/a.md") {
		t.Error("the old base is as good as the new one, so nothing here shows which one was used:", err)
	}
}

// A Rebaser's commit goes on from both. One that rewrote the branch is refused.
func TestARebasersCommit(t *testing.T) {
	c, k, w := drift(t, writes("src/a.go", "ours\n"), writes("src/a.go", "theirs\n"))
	w.git("checkout", "-q", k.Before)
	w.git("merge", "-q", "-s", "ours", "--no-commit", k.Base)
	k.Commit = w.commit("src/a.go", "both\n")
	if _, err := c.Take(ctx, w.tree, k); err != nil {
		t.Error(err)
	}
	w.git("checkout", "-q", k.Base)
	k.Commit = w.commit("src/a.go", "both\n")
	if _, err := c.Take(ctx, w.tree, k); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "go on from "+k.Before) {
		t.Error("rewritten:", err)
	}
}

// What PriFly joined has no Worker's tree. It is checked again all the same, and published as the next commit of its branch.
func TestAJoinedCandidateIsPublished(t *testing.T) {
	k := onDesk(t)
	id, one := k.work("")
	k.must(k.b.Send(ctx, id))
	k.git("checkout", "-q", k.base)
	target := k.commit("docs/a.md", "theirs\n")
	k.git("push", "-q", k.dir, target+":refs/heads/main")
	base, err := k.c.Refresh(ctx, "main")
	k.must(err)
	j, err := k.c.Join(ctx, Candidate{Base: base, Before: one, Paths: []string{"src/"}})
	k.must(err)
	k.git("checkout", "-q", one)
	worker{t, k.c.Dir}.git("fetch", "-q", k.tree, k.commit("src/a.go", "seen\n")+":refs/provider/seen")
	k.base, k.tree = base, ""
	seen, err := ask(ctx, k.c.Dir, "rev-parse", "refs/provider/seen")
	k.must(err)
	for want, c := range map[string][3]string{"src/a.go": {j.Commit, one, "docs/"}, "go on from " + base: {one, one, "src/"}, "hasn't taken " + seen: {seen, one, "src/"}} {
		if _, err := k.prepare(item, c[0], c[1], c[2]); err == nil || !strings.Contains(err.Error(), want) || errors.Is(err, ErrRefused) == (c[0] == seen) {
			t.Errorf("not %q: %v", want, err)
		}
	}
	id, err = k.prepare(item, j.Commit, one, "src/")
	k.must(err)
	k.must(k.b.Send(ctx, id))
	k.want(id, j.Commit, providerops.Succeeded, 2)
}
