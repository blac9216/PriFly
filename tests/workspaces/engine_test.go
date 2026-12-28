//go:build linux && workspaces

// Package workspaces_test gives folders to attempts on a real engine. It must run as root. See test-real.sh.
package workspaces_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/launcher"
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

// TestInside is what runs in a container, and as other users: each word of DO is one step, and each step says how it went.
func TestInside(t *testing.T) {
	for _, step := range strings.Fields(os.Getenv("DO")) {
		what, path, _ := strings.Cut(step, ":")
		var err error
		switch what {
		case "work": // all that an attempt needs to do at the top of a folder
			err = os.Mkdir(path+"/d", 0o700)
			for _, one := range []error{os.WriteFile(path+"/f", nil, 0o600), os.Rename(path+"/f", path+"/d/g"), os.Rename(path+"/d", path+"/e"), os.RemoveAll(path + "/e")} {
				if err == nil {
					err = one
				}
			}
		case "write":
			err = os.WriteFile(path, []byte("by "+strconv.Itoa(os.Getuid())), 0o600)
		case "read":
			var data []byte
			data, err = os.ReadFile(path)
			what += "=" + string(data)
		case "list":
			var all []os.DirEntry
			all, err = os.ReadDir(path)
			for _, one := range all {
				what += "," + one.Name()
			}
		case "replace": // by a link to a folder with a socket
			if err = os.Rename(path, path+".old"); err == nil {
				err = os.Symlink(os.Getenv("SOCKET"), path)
			}
		case "connect":
			var c net.Conn
			if c, err = net.Dial("unix", path); err == nil {
				c.Close()
			}
		case "mounts": // as the launcher would, from inside its own container
			f := workspaces.Folders{Root: os.Getenv("ROOT"), Host: path, Trusted: []int{factory}}
			_, err = f.Mounts(workspaces.Work("i1"), "a2", first)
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
	engine *launcher.Client
	socket string // a folder with one that must stay out of reach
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
	l := must(net.Listen("unix", h.socket+"/s"))
	t.Cleanup(func() { l.Close() })
	must(0, os.Chmod(h.socket+"/s", 0o777))
	h.engine = must(launcher.New(os.Getenv("ENGINE"), launcher.Sockets{Engine: os.Getenv("ENGINE"), HerdR: "/none/h", Launcher: "/none/l"}))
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

// create makes a container with the place's mounts, and run starts it and returns what it says.
func (h *host) create(p workspaces.Place, user int, steps string) launcher.Container {
	h.Helper()
	mounts, err := h.Mounts(p, "a2", user)
	if err != nil {
		h.Fatal(err)
	}
	who := strconv.Itoa(user)
	got, err := h.engine.Create(context.Background(), launcher.Spec{Name: fmt.Sprintf("prifly-ws-%d", time.Now().UnixNano()), Labels: map[string]string{launcher.AttemptLabel: "ws"},
		Image: os.Getenv("IMAGE"), Argv: []string{"/t", "-test.run=^TestInside$"}, Env: []string{"HOME=/tmp", "DO=" + steps, "SOCKET=/none"}, User: who + ":" + who, Dir: "/", Mounts: mounts})
	if err != nil {
		h.Fatal(err)
	}
	return got
}

func (h *host) run(c launcher.Container) string {
	h.Helper()
	out, err := h.engine.Attach(context.Background(), c.ID)
	if err != nil {
		h.Fatal(err)
	}
	defer out.Close()
	if err := h.engine.Start(context.Background(), c.ID); err != nil {
		h.Fatal(err)
	}
	return strings.ReplaceAll(string(must(io.ReadAll(out))), "\r", "")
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
	c := h.create(item, second, "read:/work/tree/file work:/work/tree work:/work/cache read:/run/prifly/given/note write:/run/prifly/given/note connect:/work/tree/s")
	for _, user := range []int{first, second} { // an earlier attempt's, and this one's
		for path := source; path != "/"; path = filepath.Dir(path) {
			h.want(h.as(user, "replace:"+path), "replace:"+path+" no")
		}
	}
	h.want(h.run(c), "read=one:", "work:/work/tree yes", "work:/work/cache yes", "read=given:", "write:/run/prifly/given/note no", "connect:/work/tree/s no")

	// The limit: root can still swap the path, and the engine follows it.
	c = h.create(item, second, "connect:/work/tree/s")
	must(0, os.Rename(source, source+".old"))
	must(0, os.Symlink(h.socket, source))
	h.want(h.run(c), "connect:/work/tree/s yes")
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
	given := fmt.Sprintf("{%s/given/a2 /run/prifly/given true}", h.Root)
	if got := fmt.Sprint(must(h.For("", "", "a2", second))); got != "["+given+"]" {
		t.Errorf("without a Work Item or a view: %s", got)
	}
	h.make("/view/a2", second)
	if got := must(h.For("", "a2", "a2", second)); len(got) != 3 || got[1].Source != h.Root+"/view/a2/tree" {
		t.Errorf("a view: %v", got)
	}
	if _, err := h.For("i1", "a2", "a2", second); err == nil {
		t.Error("a Work Item and a view were accepted")
	}
	if _, err := h.Mounts(workspaces.View("a3"), "a2", second); err == nil || !strings.Contains(err.Error(), "is not for a2") {
		t.Errorf("another attempt's view: %v", err)
	}
	if got := fmt.Sprint(must(h.For("i1", "", "a2", second))); got != fmt.Sprintf("[%s {%s /work/tree false} {%s/work/i1/cache /work/cache false}]", given, source, h.Root) {
		t.Errorf("got %s", got)
	}
}

// Only a container that has the host's own "/" can check the folders above. It needs one capability, to look into them.
func TestRealLauncherSeesTheHost(t *testing.T) {
	h := setup(t)
	h.make("/work/i1", first)
	run := func(program string, args ...string) string {
		all := append([]string{"-H", "unix://" + os.Getenv("ENGINE"), "run", "--rm", "--user", "900:900", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "-e", "ROOT=" + h.Root}, args...)
		out, _ := exec.Command("docker", append(all, os.Getenv("IMAGE"), program, "-test.run=^TestInside$")...).CombinedOutput()
		return string(out)
	}
	must(0, os.Chmod(h.Root, 0o700)) // else anyone could look
	h.want(run("/c", "--cap-add", "DAC_READ_SEARCH", "-v", "/:/host:ro", "-e", "DO=mounts:/host"), "mounts:/host yes")
	h.want(run("/c", "--cap-add", "DAC_READ_SEARCH", "-v", h.Root+":"+h.Root, "-e", "DO=mounts:/ mounts:/host"), "mounts:/ no", "only a part", "mounts:/host no")
	h.want(run("/t", "-v", "/:/host:ro", "-e", "DO=mounts:/host"), "mounts:/host no", "permission denied")
}
