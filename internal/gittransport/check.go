//go:build linux

package gittransport

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

// size says whether the commit's files, and everything that is new, stay within the limit. Nothing is read before that.
func size(ctx context.Context, dir string, k Candidate) error {
	var names, sizes text
	err := git(ctx, dir, nil, &names, "rev-list", "--objects", "--no-object-names", k.Commit, "^"+k.Base)
	if err == nil {
		err = git(ctx, dir, strings.NewReader(names.String()), &sizes, "cat-file", "--batch-check=%(objectsize)")
	}
	if err != nil {
		return err
	}
	files, err := ask(ctx, dir, "ls-tree", "-r", "-z", "--format=%(objecttype) %(objectsize)", k.Commit)
	if err != nil {
		return err
	}
	if strings.Contains(files, "commit ") {
		return refused("it has a submodule, whose files would be missing")
	}
	for what, all := range map[string]string{"what is new in it": sizes.String(), "its files": strings.ReplaceAll(strings.ReplaceAll(files, "blob ", ""), "\x00", "\n")} {
		sum := int64(0)
		for one := range strings.Lines(all) {
			n, err := strconv.ParseInt(strings.TrimSpace(one), 10, 64)
			if err != nil {
				return err
			}
			if sum += n; sum > limit {
				return refused("%s: more than %d MiB", what, limit>>20)
			}
		}
	}
	return nil
}

// scope says whether only allowed files differ: from the base at the end, and in every commit on the way.
func scope(ctx context.Context, dir string, k Candidate) error {
	if len(k.Paths) == 0 {
		return errors.New("no file or folder is in the scope")
	}
	for _, p := range k.Paths {
		if clean := strings.TrimSuffix(p, "/"); clean == "" || path.Clean("/"+clean) != "/"+clean {
			return fmt.Errorf("%q names no file or folder", p)
		}
	}
	end, err := ask(ctx, dir, "diff-tree", "-r", "-z", "--name-only", "--no-renames", k.Base, k.Commit)
	if err != nil {
		return err
	}
	way, err := ask(ctx, dir, "log", "-z", "-c", "--name-only", "--no-renames", "--format=", k.Commit, "^"+k.Base)
	if err != nil {
		return err
	}
	for name := range strings.FieldsFuncSeq(end+"\x00"+way, func(r rune) bool { return r == 0 }) {
		if !slices.ContainsFunc(k.Paths, func(p string) bool { return p == name || strings.HasSuffix(p, "/") && strings.HasPrefix(name, p) }) {
			return refused("it changes %.300q, which is not in its scope", name)
		}
	}
	return nil
}
