//go:build linux

// Package workspaces decides which folders of the host an attempt gets. The files of a Work Item stay while its attempts
// come and go. A person with root on the host can change any path here: nothing in this package protects against that.
package workspaces

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"

	"github.com/blac9216/PriFly/internal/launcher"
)

// The places where an attempt finds its folders. They are on the launcher's list of places for a mount.
const (
	TreeAt  = "/work/tree"
	CacheAt = "/work/cache"
	GivenAt = "/run/prifly/given" // what PriFly gives one attempt to read, its secret among it
)

// Folders is where PriFly keeps the folders that attempts get. Below Root, work/ITEM/tree and work/ITEM/cache stay
// with a Work Item, and view/ATTEMPT/tree and view/ATTEMPT/cache end with one attempt. given/ATTEMPT is PriFly's own folder for it.
type Folders struct {
	Root    string // as the host's engine sees it
	Host    string // where this process sees the host's own "/", such as "/host". Only then are all folders above Root seen.
	Trusted []int  // the users, besides root, that may own a folder above an attempt's: PriFly's own
}

// Place is the two folders of one Work Item, or of one attempt that reviews.
type Place struct{ kind, name string }

var name = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`) // no dot, so no "..", and no slash

// Work is the place that a Work Item keeps, and View the clean one that a single attempt gets.
func Work(item string) Place    { return Place{"work", item} }
func View(attempt string) Place { return Place{"view", attempt} }

func (f Folders) path(p Place) (string, error) {
	if !name.MatchString(p.name) {
		return "", fmt.Errorf("%q can't name a folder", p.name)
	}
	if !filepath.IsAbs(f.Root) || filepath.Clean(f.Root) != f.Root || f.Root == "/" {
		return "", fmt.Errorf("%q is not a folder of its own, written in full", f.Root)
	}
	return filepath.Join(f.Root, p.kind, p.name), nil
}

// Mounts returns the only mounts of the host's folders that this attempt may get, after checking that no attempt can put
// something else at their paths. The engine follows a path when the container starts, so what counts is
// who could change it by then: every folder above belongs to root or to PriFly, and only its owner may write there.
// The place that names nothing gives only what is at GivenAt.
func (f Folders) Mounts(p Place, attempt string, user int) ([]launcher.Mount, error) {
	given, err := f.path(Place{"given", attempt})
	at := given
	if p != (Place{}) && err == nil {
		at, err = f.path(p)
	}
	if err != nil {
		return nil, err
	}
	if p.kind == "view" && p.name != attempt {
		return nil, fmt.Errorf("the view of attempt %s is not for %s", p.name, attempt)
	}
	if user <= 0 || slices.Contains(f.Trusted, user) {
		return nil, fmt.Errorf("%d is not an attempt's user", user)
	}
	if err := cmp.Or(f.above(at), f.above(given)); err != nil {
		return nil, err
	}
	mounts := []launcher.Mount{{Source: given, Target: GivenAt, ReadOnly: true}}
	if p == (Place{}) {
		return mounts, nil
	}
	for _, m := range [][2]string{{"tree", TreeAt}, {"cache", CacheAt}} {
		source := filepath.Join(at, m[0])
		owner, _, err := f.folder(source)
		if err != nil {
			return nil, err
		}
		if owner != user {
			return nil, fmt.Errorf("%s belongs to user %d, not to %d", source, owner, user)
		}
		mounts = append(mounts, launcher.Mount{Source: source, Target: m[1]})
	}
	return mounts, nil
}

// above checks path and every folder above it, from "/" down.
func (f Folders) above(path string) error {
	for i := range len(path) + 1 {
		if i > 0 && i < len(path) && path[i] != '/' {
			continue
		}
		one := path[:max(i, 1)]
		owner, mode, err := f.folder(one)
		if err != nil {
			return err
		}
		if owner != 0 && !slices.Contains(f.Trusted, owner) {
			return fmt.Errorf("%s belongs to user %d, who could replace what is below it", one, owner)
		}
		if mode&0o022 != 0 { // with an access list, the group's bits are the most that the list gives to anyone
			return fmt.Errorf("others than its owner may write to %s, and could replace what is below it", one)
		}
	}
	return nil
}

// folder looks at the host's own folder at path, without following a link there.
func (f Folders) folder(path string) (owner int, mode fs.FileMode, err error) {
	info, err := os.Lstat(filepath.Join(f.Host, path))
	if err != nil {
		return 0, 0, fmt.Errorf("a folder of the host can't be seen: %w", err)
	}
	if !info.IsDir() {
		return 0, 0, fmt.Errorf("%s is not a folder itself, but %s", path, info.Mode().Type())
	}
	return int(info.Sys().(*syscall.Stat_t).Uid), info.Mode().Perm(), nil
}
