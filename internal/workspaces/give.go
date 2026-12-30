//go:build linux

package workspaces

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"golang.org/x/sys/unix"
)

// lists are the attributes in which an access list is kept. One could name a user who comes back as another attempt.
var lists = []string{"system.posix_acl_access", "system.posix_acl_default"}

const deepest = 100 // levels of folders. An attempt chooses how deep it nests them, and each level keeps two files open here.

// Give makes everything in the place's two folders belong to the user to, and to its group. Everything must belong to
// from, or already to to: so a call that was cut short can be repeated. Only what an engine leaves of root's is taken
// over too, see leftover. It also removes every access list, and what the
// group and others may do, because from chose that. After it, nothing here is from's, so its number may be used again.
// No program of from may run any more, and none of to yet. A place that is not there holds nothing.
// It follows no link, and refuses another file system and folders nested too deep: an attempt chose the names, and the
// kinds, of everything here. The process needs CAP_CHOWN, CAP_DAC_READ_SEARCH and CAP_FOWNER.
func (f Folders) Give(p Place, from, to int) error {
	if to <= 0 || from <= 0 {
		return errors.New("root's files are not given, and root gets none")
	}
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
	var walk func(dir int, name, path string, level int) error
	walk = func(dir int, name, path string, level int) error {
		if level > deepest {
			return fmt.Errorf("%s has folders nested deeper than %d levels", at, deepest)
		}
		fd, err := unix.Openat(dir, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("%q: %w", path, err)
		}
		defer unix.Close(fd)
		var s unix.Stat_t
		if _ = unix.Fstat(fd, &s); s.Dev != top.Dev {
			return fmt.Errorf("%q is on another file system", path)
		}
		if err := give(fd, path, s, from, to); err != nil || s.Mode&unix.S_IFMT != unix.S_IFDIR {
			return err
		}
		d, err := os.Open(self(fd))
		if err != nil {
			return err
		}
		defer d.Close()
		for {
			some, err := d.ReadDir(100) // an attempt also chooses how many there are
			for _, one := range some {
				if err := walk(fd, one.Name(), path+"/"+one.Name(), level+1); err != nil {
					return err
				}
			}
			if err != nil {
				return map[bool]error{false: err}[err == io.EOF]
			}
		}
	}
	return errors.Join(walk(unix.AT_FDCWD, at+"/tree", at+"/tree", 0), walk(unix.AT_FDCWD, at+"/cache", at+"/cache", 0))
}

// leftover says that the engine made this for a mount or a working folder that a container of the Worker's asked for: a
// folder or an empty file of root's, which stays when the container is gone. An empty file with a second name may be one
// of the machine's.
func leftover(s unix.Stat_t) bool {
	kind := s.Mode & unix.S_IFMT
	return s.Uid == 0 && (kind == unix.S_IFDIR || kind == unix.S_IFREG && s.Size == 0 && s.Nlink == 1)
}

func give(fd int, path string, s unix.Stat_t, from, to int) error {
	if !slices.Contains([]int{from, to}, int(s.Uid)) && !leftover(s) {
		return fmt.Errorf("%q belongs to user %d, not to %d", path, s.Uid, from)
	}
	if s.Mode&unix.S_IFMT != unix.S_IFLNK { // a link has no access list and no mode
		for _, list := range lists {
			if err := unix.Removexattr(self(fd), list); err != nil && err != unix.ENODATA && err != unix.EOPNOTSUPP {
				return fmt.Errorf("the access list of %q stays: %w", path, err)
			}
		}
		if s.Mode&unix.S_IFMT == unix.S_IFDIR {
			s.Mode = 0o700 // else the next one can't look into it, or delete it
		}
		if err := unix.Chmod(self(fd), s.Mode&0o700); err != nil {
			return fmt.Errorf("%q stays open to others: %w", path, err)
		}
	}
	return chown(fd, "", to, to, unix.AT_EMPTY_PATH)
}

// A test lets what uses these fail.
var self, chown = func(fd int) string { return "/proc/self/fd/" + strconv.Itoa(fd) }, unix.Fchownat
