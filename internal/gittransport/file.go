//go:build linux

package gittransport

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const document = 256 << 10 // the longest file that a Worker is given to read

// File returns a file as a commit in PriFly's own copy has it, and whether it is there. A link, a folder and a submodule are
// no file.
func (c *Copy) File(ctx context.Context, commit, path string) (b []byte, found bool, err error) {
	if !commitID.MatchString(commit) {
		return nil, false, fmt.Errorf("%q names no commit", commit)
	}
	line, err := ask(ctx, c.Dir, "ls-tree", "-l", "-z", commit, "--", path)
	meta, name, _ := strings.Cut(line, "\t")
	f := strings.Fields(meta)                                                      // mode, type, object, size
	if err != nil || name != path+"\x00" || f[0] != "100644" && f[0] != "100755" { // "folder/" would show what is in it
		return nil, false, err
	}
	if n, err := strconv.Atoi(f[3]); err != nil || n > document {
		return nil, false, fmt.Errorf("%s has %s bytes, and a Worker is given at most %d", path, f[3], document)
	}
	var out strings.Builder
	err = git(ctx, c.Dir, nil, &out, "cat-file", "blob", f[2])
	return []byte(out.String()), err == nil, err
}
