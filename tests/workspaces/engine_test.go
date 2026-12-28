//go:build linux && workspaces

// Package workspaces_test shows on this host who can change the path of a mount. It must run as root. See test-real.sh.
package workspaces_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/blac9216/PriFly/internal/workspaces"
)

const (
	factory = 70900 // PriFly's own user
	first   = 71001 // and two attempts'
	second  = 71002
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// TestInside is what runs as other users: each word of DO is one step, and each step says how it went.
func TestInside(t *testing.T) {
	for _, step := range strings.Fields(os.Getenv("DO")) {
		what, path, _ := strings.Cut(step, ":")
		var err error
		switch what {
		case "replace": // by a link to a folder with a socket
			if err = os.Rename(path, path+".old"); err == nil {
				err = os.Symlink(os.Getenv("SOCKET"), path)
			}
		}
		if err != nil {
			fmt.Printf("%s:%s no (%v)\n", what, path, err)
		} else {
			fmt.Printf("%s:%s yes\n", what, path)
		}
	}
}

type host struct {
	*testing.T
	workspaces.Folders
	socket string // a folder that must stay out of reach
}

func setup(t *testing.T) *host {
	// right below "/", so that every folder above can be changed here. Below /tmp, the check would refuse all.
	dir := must(os.MkdirTemp("/", "prifly-test-"))
	t.Cleanup(func() { os.RemoveAll(dir) })
	h := &host{T: t, Folders: workspaces.Folders{Root: dir + "/pf", Host: "/", Trusted: []int{factory}}, socket: dir + "/ctl"}
	must(0, os.Chmod(dir, 0o755))
	for _, d := range []string{h.Root, h.socket} {
		must(0, os.Mkdir(d, 0o755))
	}
	for _, d := range []string{"", "/given", "/given/a2"} {
		must(0, os.MkdirAll(h.Root+d, 0o755))
		must(0, os.Chown(h.Root+d, factory, factory))
	}
	must(0, os.WriteFile(h.Root+"/given/a2/note", []byte("given"), 0o644))
	return h
}

// make makes a place that belongs to user, with one file.
func (h *host) make(at string, user int) {
	for _, d := range []string{"/tree", "/cache"} {
		must(0, os.MkdirAll(h.Root+at+d, 0o755))
		must(0, os.Chmod(h.Root+at+d, 0o700))
		must(0, os.WriteFile(h.Root+at+d+"/file", []byte("one"), 0o644))
		must(0, os.Chown(h.Root+at+d, user, user))
		must(0, os.Chown(h.Root+at+d+"/file", user, user))
	}
	must(0, os.Chown(h.Root+at, factory, factory))
}

// as runs steps on the host as user, outside any container.
func (h *host) as(user int, steps string) string {
	cmd := exec.Command("/proc/self/exe", "-test.run=^TestInside$")
	cmd.Env = []string{"DO=" + steps, "SOCKET=" + h.socket}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(user), Gid: uint32(user)}}
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func (h *host) want(got string, lines ...string) {
	h.Helper()
	for _, line := range lines {
		if !strings.Contains(got, line) {
			h.Errorf("%q is missing in:\n%s", line, got)
		}
	}
}

func TestRealPathStaysTheSame(t *testing.T) {
	h, item := setup(t), workspaces.Work("i1")
	h.make("/work/i1", second)
	source := h.Root + "/work/i1/tree"
	for _, user := range []int{first, second} { // an earlier attempt's, and this one's
		for path := source; path != "/"; path = filepath.Dir(path) {
			h.want(h.as(user, "replace:"+path), "replace:"+path+" no")
		}
	}
	must(0, os.Rename(source, source+".old"))
	must(0, os.Symlink(h.socket, source))
	if _, err := h.Mounts(item, "a2", second); err == nil {
		t.Error("a link was accepted")
	}
	must(0, os.Remove(source))
	must(0, os.Rename(source+".old", source))

	refused := func(why string) {
		t.Helper()
		if _, err := h.Mounts(item, "a2", second); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("want %q, got %v", why, err)
		}
	}
	for _, dir := range []string{h.Root + "/given/a2", h.Root + "/given", h.Root + "/work/i1", h.Root + "/work", h.Root, filepath.Dir(h.Root)} {
		was := must(os.Stat(dir)).Sys().(*syscall.Stat_t)
		must(0, os.Chown(dir, first, 0))
		refused(dir + " belongs to user 71001")
		must(0, os.Chown(dir, int(was.Uid), int(was.Gid)))
		for _, mode := range []os.FileMode{0o775, 0o757, 0o777 | os.ModeSticky} {
			must(0, os.Chmod(dir, mode))
			refused("others than its owner may write to " + dir + ",")
		}
		must(0, os.Chmod(dir, 0o755))
		must(0, os.Rename(dir, dir+".old"))
		refused("can't be seen: lstat " + dir + ":")
		must(0, os.Symlink(dir+".old", dir))
		refused(dir + " is not a folder itself")
		must(0, os.Remove(dir))
		must(0, os.Rename(dir+".old", dir))
	}
	for _, dir := range []string{source, h.Root + "/work/i1/cache"} {
		must(0, os.Chown(dir, first, first))
		refused(dir + " belongs to user 71001, not to 71002")
		must(0, os.Chown(dir, second, second))
	}
	for _, bad := range []string{"", ".", "..", "../work/i1", "a2/..", "a2/", "a.2"} { // it becomes a part of a path too
		for _, p := range []workspaces.Place{{}, item} {
			if got, err := h.Mounts(p, bad, second); err == nil || !strings.Contains(err.Error(), "can't name a folder") {
				t.Errorf("attempt %q got %v, %v", bad, got, err)
			}
		}
	}
	for user, why := range map[int]string{0: "is not an attempt's user", -1: "is not an attempt's user", factory: "is not an attempt's user", first: "not to 71001"} {
		if _, err := h.Mounts(item, "a2", user); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("user %d: want %q, got %v", user, why, err)
		}
	}
	if _, err := h.Mounts(workspaces.View("a3"), "a2", second); err == nil || !strings.Contains(err.Error(), "is not for a2") {
		t.Errorf("another attempt's view: %v", err)
	}
	given := fmt.Sprintf("{%s/given/a2 /run/prifly/given true}", h.Root)
	if got := fmt.Sprint(must(h.Mounts(workspaces.Place{}, "a2", second))); got != "["+given+"]" {
		t.Errorf("without a Work Item or a view: %s", got)
	}
	h.make("/view/a2", second)
	if got := must(h.Mounts(workspaces.View("a2"), "a2", second)); len(got) != 3 || got[1].Source != h.Root+"/view/a2/tree" {
		t.Errorf("a view: %v", got)
	}
	if got := fmt.Sprint(must(h.Mounts(item, "a2", second))); got != fmt.Sprintf("[%s {%s /work/tree false} {%s/work/i1/cache /work/cache false}]", given, source, h.Root) {
		t.Errorf("got %s", got)
	}
}
