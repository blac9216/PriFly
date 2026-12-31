//go:build linux

// Package workspaces decides which folders of the host an attempt gets. The files of a Work Item stay while its attempts
// come and go. A person with root on the host can change any path here: nothing in this package protects against that.
//
// What an attempt left is this process's own once it was given back, and Git then runs what its settings name. So run no
// Git command in such a folder, or below it. Fetch from it into a repository of PriFly's own.
package workspaces

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

	table string // for tests: a list of mounts to read instead of this process's own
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

// For is Mounts for a request to the launcher, which names a Work Item, a view or neither.
func (f Folders) For(item, view, attempt string, user int) ([]launcher.Mount, error) {
	p, err := f.named(item, view, attempt)
	if err != nil {
		return nil, err
	}
	return f.Mounts(p, attempt, user)
}

// named is the place that a request names, if this attempt may have it.
func (f Folders) named(item, view, attempt string) (p Place, err error) {
	switch {
	case item != "" && view != "":
		return p, errors.New("an attempt can't get a Work Item's folders and a view")
	case item != "":
		p = Work(item)
	case view != "":
		p = View(view)
	}
	_, err = f.List(p, attempt)
	return p, err
}

// Mounts returns the only mounts of the host's folders that this attempt may get, after checking that no attempt can put
// something else at their paths. The engine follows a path when the container starts, so what counts is
// who could change it by then: every folder above belongs to root or to PriFly, and only its owner may write there.
// The place that names nothing gives only what is at GivenAt.
func (f Folders) Mounts(p Place, attempt string, user int) ([]launcher.Mount, error) {
	mounts, err := f.List(p, attempt)
	if err != nil {
		return nil, err
	}
	if user <= 0 || slices.Contains(f.Trusted, user) {
		return nil, fmt.Errorf("%d is not an attempt's user", user)
	}
	if err := f.above(mounts[0].Source); err != nil {
		return nil, err
	}
	for _, m := range mounts[1:] {
		if err := f.above(filepath.Dir(m.Source)); err != nil {
			return nil, err
		}
		owner, _, err := f.folder(m.Source)
		if err != nil {
			return nil, err
		}
		if owner != user {
			return nil, fmt.Errorf("%s belongs to user %d, not to %d", m.Source, owner, user)
		}
	}
	return mounts, nil
}

// List is what Mounts returns if it refuses nothing. It looks at no folder: the controller, which can't see the host's,
// recognises the attempt's container by it.
func (f Folders) List(p Place, attempt string) ([]launcher.Mount, error) {
	given, err := f.path(Place{"given", attempt})
	mounts := []launcher.Mount{{Source: given, Target: GivenAt, ReadOnly: true}}
	if p == (Place{}) || err != nil {
		return mounts, err
	}
	if p.kind == "view" && p.name != attempt {
		return nil, fmt.Errorf("the view of attempt %s is not for %s", p.name, attempt)
	}
	at, err := f.path(p)
	return append(mounts, launcher.Mount{Source: filepath.Join(at, "tree"), Target: TreeAt}, launcher.Mount{Source: filepath.Join(at, "cache"), Target: CacheAt}), err
}

// above checks path and every folder above it, from "/" down.
func (f Folders) above(path string) error {
	if err := f.seen(path); err != nil {
		return err
	}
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

// seen refuses a view of the host in which a folder above path isn't the host's own. In a container that got only path
// itself, the engine made the folders above it: they are root's, and say nothing about the host's.
func (f Folders) seen(path string) error {
	data, err := os.ReadFile(cmp.Or(f.table, "/proc/self/mountinfo"))
	if err != nil {
		return err
	}
	full, found := filepath.Join(f.Host, path), false
	for line := range strings.Lines(string(data)) {
		field := strings.Fields(line)
		if len(field) < 5 {
			return errors.New("the list of mounts can't be read")
		}
		root, at := field[3], unescape.Replace(field[4])
		if at == filepath.Join("/", f.Host) {
			found = true
		}
		if at != "/" && full != at && !strings.HasPrefix(full, at+"/") {
			continue
		}
		if root != "/" && len(at) >= len(filepath.Join("/", f.Host)) {
			return fmt.Errorf("%s is only a part of a file system here, so the folders above it are not the host's", at)
		}
	}
	if !found {
		return fmt.Errorf("the host's \"/\" is not mounted at %q", f.Host)
	}
	return nil
}

var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
