//go:build linux && workspaces

// Package workspaces_test gives folders to attempts on a real engine. It must run as root. See test-real.sh.
package workspaces_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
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
	"golang.org/x/sys/unix"
)

const (
	factory = 70900 // PriFly's own user
	first   = 71001 // and three attempts'
	second  = 71002
	third   = 71003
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
		case "give":
			f := workspaces.Folders{Root: os.Getenv("ROOT")}
			err = f.Give(workspaces.Work("i1"), first, first)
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
	over   *workspaces.Handover // what the launcher does with them
	engine *launcher.Client
	repo   string
	commit string
	socket string // a folder with one that must stay out of reach
}

func setup(t *testing.T) *host {
	// right below "/", so that every folder above can be changed here. Below /tmp, the check would refuse all.
	dir := must(os.MkdirTemp("/", "prifly-test-"))
	t.Cleanup(func() { os.RemoveAll(dir) })
	h := &host{T: t, Folders: workspaces.Folders{Root: dir + "/pf", Host: "/", Trusted: []int{factory}}, repo: dir + "/repo", socket: dir + "/ctl"}
	h.over = &workspaces.Handover{Folders: h.Folders, Keeper: factory}
	must(0, os.Chmod(dir, 0o755))
	for _, d := range []string{h.Root, h.repo, h.socket} {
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
	must(0, os.WriteFile(h.repo+"/file", []byte("one"), 0o644))
	for _, args := range []string{"init --quiet", "add -A", "commit --quiet -m one"} {
		if out, err := exec.Command("git", append([]string{"-C", h.repo, "-c", "user.name=t", "-c", "user.email=t@example.com"}, strings.Fields(args)...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %s", args, out)
		}
	}
	h.commit = strings.TrimSpace(string(must(exec.Command("git", "-C", h.repo, "rev-parse", "HEAD").Output())))
	h.engine = must(launcher.New(os.Getenv("ENGINE"), launcher.Sockets{Engine: os.Getenv("ENGINE"), HerdR: "/none/h", Launcher: "/none/l"}))
	return h
}

// make makes the place at this path as PriFly would, and gives it to user.
func (h *host) make(at string, user int) {
	h.Helper()
	p := workspaces.Work(filepath.Base(at))
	if strings.HasPrefix(at, "/view/") {
		p = workspaces.View(filepath.Base(at))
	}
	if err := h.Make(context.Background(), p, h.repo, h.commit); err != nil {
		h.Fatal(err)
	}
	// This test runs as root, and PriFly doesn't.
	must(0, os.Chown(filepath.Dir(h.Root+at), factory, factory))
	if out, err := exec.Command("chown", "-R", strconv.Itoa(factory)+":"+strconv.Itoa(factory), h.Root+at).CombinedOutput(); err != nil {
		h.Fatalf("%s", out)
	}
	if err := h.Give(p, factory, user); err != nil {
		h.Fatal(err)
	}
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

// owned looks whether everything below path is user's and its group's, and has no access list.
func (h *host) owned(path string, user int) {
	h.Helper()
	must(0, filepath.WalkDir(path, func(at string, _ fs.DirEntry, err error) error {
		var s unix.Stat_t
		if err := errors.Join(err, unix.Lstat(at, &s)); err != nil {
			return err
		}
		_, list := unix.Lgetxattr(at, "system.posix_acl_access", nil)
		if int(s.Uid) != user || int(s.Gid) != user || s.Mode&unix.S_IFMT != unix.S_IFLNK && s.Mode&0o7077 != 0 || list == nil {
			h.Errorf("%q is %d:%d's, not %d's, with mode %o", at, s.Uid, s.Gid, user, s.Mode)
		}
		return nil
	}))
}

func (h *host) want(got string, lines ...string) {
	h.Helper()
	for _, line := range lines {
		if !strings.Contains(got, line) {
			h.Errorf("%q is missing in:\n%s", line, got)
		}
	}
}

func TestRealWorkStaysWhileAttemptsChange(t *testing.T) {
	h, item := setup(t), workspaces.Work("i1")
	h.make("/work/i1", first)
	h.make("/work/i2", third)
	h.want(h.run(h.create(item, first, "work:/work/tree work:/work/cache write:/work/tree/new write:/work/cache/c write:/tmp/chat read:/work/tree/file")),
		"work:/work/tree yes", "work:/work/cache yes", "new yes", "c yes", "chat yes", "read=one:")
	tree := h.Root + "/work/i1/tree"
	// what a worker may leave behind: a program that runs as its user, access for its number, a link out, odd kinds and names
	must(0, os.WriteFile(tree+"/suid", nil, 0o755))
	must(0, os.Chown(tree+"/suid", first, first))
	must(0, os.Chmod(tree+"/suid", 0o755|os.ModeSetuid|os.ModeSetgid))
	acl := []byte{2, 0, 0, 0, 1, 0, 7, 0, 255, 255, 255, 255, 2, 0, 7, 0, 0x59, 0x15, 1, 0, 4, 0, 0, 0, 255, 255, 255, 255, 16, 0, 7, 0, 255, 255, 255, 255, 32, 0, 0, 0, 255, 255, 255, 255} // user 71001 may do all
	must(0, errors.Join(unix.Setxattr(tree, "system.posix_acl_access", acl, 0), unix.Setxattr(tree, "system.posix_acl_default", acl, 0)))
	for i := range 250 { // more names than are read at once
		must(0, errors.Join(os.WriteFile(fmt.Sprint(tree, "/many", i), nil, 0o600), os.Chown(fmt.Sprint(tree, "/many", i), first, first)))
	}
	must(0, os.Symlink(h.socket, tree+"/out"))
	must(0, unix.Mkfifo(tree+"/pipe\n", 0o000))
	must(0, errors.Join(os.Lchown(tree+"/pipe\n", first, first), os.Lchown(tree+"/out", first, first)))

	open := func(user int) { // whoever has the folders may open them to everybody
		must(0, os.WriteFile(tree+"/open", []byte("open"), 0o666))
		must(0, errors.Join(os.MkdirAll(tree+"/all", 0o777), os.MkdirAll(tree+"/shut", 0o777)))
		for _, path := range []string{"", "/open", "/all", "/shut"} {
			must(0, errors.Join(os.Chown(tree+path, user, user), os.Chmod(tree+path, 0o777)))
		}
		must(0, os.Chmod(tree+"/shut", 0))
	}
	open(first)
	h.want(h.as(second, "read:"+tree+"/open write:"+tree+"/open"), tree+"/open no", "write:"+tree+"/open no")
	must(0, os.Chmod(filepath.Dir(tree), 0o755)) // from here on, only what Give does keeps them out

	for _, turn := range []struct{ from, to int }{{first, second}, {second, third}} { // corrected twice
		open(turn.from)
		must(0, h.over.Back("i1", "", "a1", turn.from))
		must(0, h.over.Back("i1", "", "a1", turn.from)) // again, as after a crash
		h.owned(tree, factory)
		h.want(h.as(factory, "work:"+tree+"/shut"), "shut yes") // even what was closed to its own user
		must(h.over.For("i1", "", "a2", turn.to))
		must(h.over.For("i1", "", "a2", turn.to))
		h.owned(tree, turn.to)
		if _, err := unix.Getxattr(tree, "system.posix_acl_default", nil); err != unix.ENODATA {
			t.Errorf("new files would still get an access list: %v", err)
		}
		h.want(h.run(h.create(item, turn.to, "read:/work/tree/new read:/work/cache/c list:/tmp work:/work/tree write:/work/tree/new write:/work/cache/c")),
			fmt.Sprintf("read=by %d:/work/tree/new yes", turn.from), "/work/cache/c yes", "list:/tmp yes", "work:/work/tree yes", "write:/work/tree/new yes")
		h.want(h.as(turn.from, "write:"+tree+"/new list:"+tree+" read:"+h.Root+"/work/i1/cache/c"), "write:"+tree+"/new no", "list:"+tree+" no", "/cache/c no")
		must(0, os.Chmod(tree, 0o755)) // the next one opens the top again
		h.want(h.as(turn.from, "read:"+tree+"/open write:"+tree+"/all/x"), tree+"/open no", "write:"+tree+"/all/x no")
		if _, err := h.Mounts(item, "a2", turn.from); err == nil {
			t.Error("the last attempt could still get the folders")
		}
	}
	if must(os.Stat(tree+"/suid")).Mode() != 0o700 || must(os.Stat(h.socket)).Sys().(*syscall.Stat_t).Uid != 0 {
		t.Error("a set-user-ID stayed, a program can't run any more, or a link was followed")
	}
	h.owned(h.Root+"/work/i2/tree", third)
	must(0, os.Chown(tree+"/new", third, first)) // by group only
	must(0, h.Give(item, third, third))
	h.owned(tree, third)
	must(0, os.WriteFile(tree+"/root", []byte("x"), 0o600)) // a file of another user
	for _, bad := range [][2]int{{0, third}, {third, 0}, {-1, third}, {third, first}} {
		if h.Give(item, bad[0], bad[1]) == nil {
			t.Errorf("gave from %d to %d", bad[0], bad[1])
		}
	}
	must(0, os.Remove(tree+"/root"))
	must(0, h.Give(item, third, first)) // what was given before the root's file stopped it, and the rest
	// What a container of the attempt's own makes the engine leave: places for a volume and for its working folder.
	out, err := exec.Command("docker", "-H", "unix://"+os.Getenv("ENGINE"), "run", "--rm", "--network=none", fmt.Sprintf("--user=%d:%d", first, first), "-v", tree+":/src", "-v", "/src/node_modules", "-v", "/src/not/there",
		"-w", "/src/new.d/er", "--label", launcher.AttemptLabel+"=ws", os.Getenv("IMAGE"), "/t", "-test.run=^TestInside$").CombinedOutput()
	if err != nil || must(os.Stat(tree+"/node_modules")).Sys().(*syscall.Stat_t).Uid != 0 || must(os.Stat(tree+"/new.d/er")).Sys().(*syscall.Stat_t).Uid != 0 {
		t.Fatalf("the engine leaves nothing of root's any more: %v: %s", err, out)
	}
	must(0, h.over.Back("i1", "", "a1", first))
	must(h.over.For("i1", "", "a2", first))
	h.owned(tree, first)
	must(0, os.Mkdir(tree+"/m", 0o700))
	must(0, unix.Mount("none", tree+"/m", "tmpfs", 0, ""))
	err = h.over.Back("i1", "", "a3", first)
	unix.Unmount(tree+"/m", 0)
	if err == nil || !strings.Contains(err.Error(), "another file system") {
		t.Errorf("another file system was entered: %v", err)
	}
}

func TestRealReviewerGetsACleanView(t *testing.T) {
	h, view := setup(t), workspaces.View("a2")
	h.make("/work/i1", first)
	h.run(h.create(workspaces.Work("i1"), first, "write:/work/tree/file write:/work/tree/new write:/work/cache/c"))
	h.make("/view/a2", second)
	got := h.run(h.create(view, second, "read:/work/tree/file list:/work/tree list:/work/cache list:/work work:/work/tree read:/run/prifly/given/note write:/run/prifly/given/note"))
	h.want(got, "read=one:/work/tree/file yes", "list,.git,file:/work/tree yes", "list:/work/cache yes", "list,cache,tree:/work yes", "work:/work/tree yes", "read=given:/run/prifly/given/note yes", "write:/run/prifly/given/note no")
	must(0, h.over.Back("", "a2", "a2", second))
	h.owned(h.Root+"/view/a2/tree", factory)
	must(0, h.Remove(view))
}

func TestRealPathStaysTheSame(t *testing.T) {
	h, item := setup(t), workspaces.Work("i1")
	h.make("/work/i1", second)
	source := h.Root + "/work/i1/tree"
	c := h.create(item, second, "read:/work/tree/file connect:/work/tree/s")
	for _, user := range []int{first, second} { // an earlier attempt's, and this one's
		for path := source; path != "/"; path = filepath.Dir(path) {
			h.want(h.as(user, "replace:"+path), "replace:"+path+" no")
		}
	}
	h.want(h.run(c), "read=one:", "connect:/work/tree/s no")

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

// Only a container that has the host's own "/" can check the folders above, and it needs three capabilities to give.
func TestRealLauncherSeesTheHost(t *testing.T) {
	h := setup(t)
	h.make("/work/i1", first)
	run := func(program string, args ...string) string {
		all := append([]string{"-H", "unix://" + os.Getenv("ENGINE"), "run", "--rm", "--user", "900:900", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "-e", "ROOT=" + h.Root}, args...)
		out, _ := exec.Command("docker", append(all, os.Getenv("IMAGE"), program, "-test.run=^TestInside$")...).CombinedOutput()
		return string(out)
	}
	must(0, os.Chmod(h.Root, 0o700)) // else anyone could look
	caps := []string{"--cap-add", "CHOWN", "--cap-add", "DAC_READ_SEARCH", "--cap-add", "FOWNER"}
	h.want(run("/c", append(caps, "-v", "/:/host:ro", "-v", h.Root+":"+h.Root, "-e", "DO=mounts:/host give:")...), "mounts:/host yes", "give: yes")
	h.want(run("/c", append(caps, "-v", h.Root+":"+h.Root, "-e", "DO=mounts:/ mounts:/host")...), "mounts:/ no", "only a part", "mounts:/host no")
	h.want(run("/t", "-v", "/:/host:ro", "-v", h.Root+":"+h.Root, "-e", "DO=mounts:/host give:"), "mounts:/host no", "permission denied", "give: no")
}
