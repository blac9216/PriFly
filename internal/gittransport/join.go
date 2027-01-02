//go:build linux

package gittransport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Joined is what comes of joining the target branch, as it is now, to a candidate.
type Joined struct {
	Commit, Tree string   // the new candidate, or "" if there is none
	Conflicts    []string // the files that Git can't join by itself. A Worker has to
}

var (
	// ErrCurrent says that the candidate has everything that the target branch has.
	ErrCurrent = errors.New("the candidate is up to date")
	// ErrNothing says that the target branch has everything that the candidate would change.
	ErrNothing = errors.New("nothing is left to change")
	// ErrConflict says that only a Worker can join the two. Joined names the files.
	ErrConflict = errors.New("Git can't join it by itself")
)

// Join joins k.Base, the target branch's commit from Refresh, to the candidate k.Before. Git does it, and only if it finds
// no conflict. The new commit goes on from both, passes the same checks as a Worker's, and is in the copy then. The same two
// commits always give the same one. Nothing is sent.
func (c *Copy) Join(ctx context.Context, k Candidate) (j Joined, err error) {
	if !commitID.MatchString(k.Base) || !commitID.MatchString(k.Before) {
		return j, fmt.Errorf("not full commit IDs: %q", []string{k.Base, k.Before})
	}
	if ahead, err := ask(ctx, c.Dir, "rev-list", "--count", k.Base, "^"+k.Before); err != nil {
		return j, err
	} else if ahead == "0" {
		return j, ErrCurrent
	}
	if _, err = c.take(ctx, "", &k, func(to string) error { return c.join(ctx, to, &k, &j) }); err != nil {
		return Joined{Conflicts: j.Conflicts}, err
	}
	return j, nil
}

// join makes the new commit in a repository at to that reads what the copy has.
func (c *Copy) join(ctx context.Context, to string, k *Candidate, j *Joined) error {
	if err := errors.Join(empty(ctx, to), os.WriteFile(to+"/objects/info/alternates", []byte(c.Dir+"/objects\n"), 0o600)); err != nil {
		return err
	}
	from, err := ask(ctx, to, "merge-base", "--all", k.Before, k.Base)
	if err != nil {
		return err
	}
	// Git takes a folder that is missing here for an empty one, and would join that.
	if _, err := ask(ctx, to, append([]string{"rev-list", "--objects", "--quiet", "--no-walk", k.Before, k.Base}, strings.Fields(from)...)...); err != nil {
		return err
	}
	said, err := ask(ctx, to, "merge-tree", "--write-tree", "--no-messages", "--name-only", "-z", k.Before, k.Base)
	names := strings.Split(strings.TrimRight(said, "\x00"), "\x00") // the tree, and then each file with a conflict
	if end := (*exec.ExitError)(nil); errors.As(err, &end) && end.ExitCode() == 1 && len(names) > 1 {
		j.Conflicts = names[1:]
		return ErrConflict
	} else if err != nil {
		return err
	}
	about, err := ask(ctx, to, "show", "--no-patch", "--format=%T %ct", k.Base)
	if err != nil {
		return err
	}
	theirs, at, _ := strings.Cut(about, " ")
	if theirs == names[0] {
		return ErrNothing
	}
	var made strings.Builder
	var who []string
	for _, one := range []string{"GIT_AUTHOR_", "GIT_COMMITTER_"} {
		who = append(who, one+"NAME=PriFly", one+"EMAIL=prifly@localhost", one+"DATE=@"+at+" +0000")
	}
	err = run(ctx, to, nil, &made, who, "commit-tree", names[0], "-p", k.Before, "-p", k.Base, "-m", "Bring the branch up to date with "+k.Base)
	k.Commit = strings.TrimSpace(made.String())
	j.Commit, j.Tree = k.Commit, names[0]
	return err
}
