//go:build linux

package workspaces

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"golang.org/x/sys/unix"
)

// lists are the attributes in which an access list is kept. One could name a user who comes back as another attempt.
var lists = []string{"system.posix_acl_access", "system.posix_acl_default"}

// Give makes everything in the place's two folders belong to the user to, and to its group. Everything must belong to
// from, or already to to: so a call that was cut short can be repeated. It also removes every access list, and what the
// group and others may do, because from chose that. After it, nothing here is from's, so its number may be used again.
// No program of from may run any more, and none of to yet. A place that is not there holds nothing.
// The process needs CAP_CHOWN, CAP_DAC_READ_SEARCH and CAP_FOWNER.
func (f Folders) Give(p Place, from, to int) error {
	if to <= 0 || from <= 0 {
		return errors.New("root's files are not given, and root gets none")
	}
	return f.each(p, func(fd int, path string, s *unix.Stat_t) error {
		if !slices.Contains([]int{from, to}, int(s.Uid)) {
			return fmt.Errorf("%q belongs to user %d, not to %d", path, s.Uid, from)
		}
		if s.Mode&unix.S_IFMT != unix.S_IFLNK { // a link has no access list and no mode
			for _, list := range lists {
				if err := unix.Removexattr(self(fd), list); err != nil && err != unix.ENODATA && err != unix.EOPNOTSUPP {
					return fmt.Errorf("the access list of %q stays: %w", path, err)
				}
			}
			mode := s.Mode & 0o700
			if s.Mode&unix.S_IFMT == unix.S_IFDIR {
				mode = 0o700 // else the next one can't look into it, or delete it
			}
			if err := unix.Chmod(self(fd), mode); err != nil {
				return fmt.Errorf("%q stays open to others: %w", path, err)
			}
		}
		return unix.Fchownat(fd, "", to, to, unix.AT_EMPTY_PATH)
	})
}

func self(fd int) string { return "/proc/self/fd/" + strconv.Itoa(fd) }

// each calls do for everything in the place's two folders, those included. It follows no link and enters no other file
// system: an attempt chose the names, and the kinds, of everything here.
func (f Folders) each(p Place, do func(fd int, path string, s *unix.Stat_t) error) error {
	at, err := f.path(p)
	if err != nil {
		return err
	}
	var top unix.Stat_t
	if err := unix.Lstat(at, &top); err != nil {
		if _, above := os.Lstat(filepath.Dir(at)); above == nil && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%s: %w", at, err)
	}
	var walk func(dir int, name, path string) error
	walk = func(dir int, name, path string) error {
		fd, err := unix.Openat(dir, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("%q: %w", path, err)
		}
		defer unix.Close(fd)
		var s unix.Stat_t
		if _ = unix.Fstat(fd, &s); s.Dev != top.Dev {
			return fmt.Errorf("%q is on another file system", path)
		}
		if err := do(fd, path, &s); err != nil {
			return err
		}
		if s.Mode&unix.S_IFMT != unix.S_IFDIR {
			return nil
		}
		list, err := os.ReadDir(self(fd))
		if err != nil {
			return err
		}
		for _, one := range list {
			if err := walk(fd, one.Name(), path+"/"+one.Name()); err != nil {
				return err
			}
		}
		return nil
	}
	for _, name := range []string{"/tree", "/cache"} {
		if err := walk(unix.AT_FDCWD, at+name, at+name); err != nil {
			return err
		}
	}
	return nil
}
