//go:build linux

package workspaces

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/launcher"

	"golang.org/x/sys/unix"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestOnlyTheHostsOwnFoldersAreRead(t *testing.T) {
	table := filepath.Join(t.TempDir(), "mounts")
	const overlay = "97 66 0:43 / / rw - overlay overlay rw\n"
	for _, c := range []struct{ host, mounts, why string }{
		{"/", "1 0 254:0 / / rw - ext4 /dev/vda rw\n", ""},
		{"", "1 0 254:0 / / rw - ext4 /dev/vda rw\n", ""},
		{"/", "1 0 254:0 / / rw - ext4 a rw\n2 1 254:1 / /srv rw - ext4 b rw\n3 1 254:2 /x /srv/pf/wo rw - ext4 c rw\n", ""},
		{"/host", overlay + "98 97 254:0 / /host ro - ext4 a rw\n99 97 254:0 /srv/pf /srv/pf rw - ext4 a rw\n", ""},
		{"/a b", overlay + "98 97 254:0 / /a\\040b ro - ext4 a rw\n", ""},
		{"/", overlay + "99 97 254:0 /srv/pf /srv/pf rw - ext4 a rw\n", "only a part"},
		{"/", overlay + "99 97 254:0 /srv/pf/work /srv/pf/work rw - ext4 a rw\n", "only a part"},
		{"/host", overlay + "98 97 254:0 /srv /host/srv ro - ext4 a rw\n", "only a part"},
		{"/host", overlay + "98 97 254:0 /other /host ro - ext4 a rw\n", "only a part"},
		{"/host", overlay, "is not mounted"},
		{"/host", overlay + "98 97 254:0 / /host2 ro - ext4 a rw\n", "is not mounted"},
		{"/", "1 0 254:0\n", "can't be read"},
	} {
		must(0, os.WriteFile(table, []byte(c.mounts), 0o600))
		err := Folders{Root: "/srv/pf", Host: c.host, table: table}.seen("/srv/pf/work/i1")
		if (err == nil) != (c.why == "") || err != nil && !strings.Contains(err.Error(), c.why) {
			t.Errorf("%q with\n%s: got %v", c.host, c.mounts, err)
		}
	}
	if err := (Folders{Host: "/", table: table + "x"}).seen("/srv"); err == nil {
		t.Error("a list that can't be read was accepted")
	}
}

func TestNamesStayBelowTheRoot(t *testing.T) {
	f := Folders{Root: "/srv/pf", Host: "/"}
	for _, bad := range []Place{Work(""), Work(".."), Work("a/b"), Work("."), Work("a\n"), Work("-a"), View(strings.Repeat("a", 64))} {
		if at, err := f.path(bad); err == nil {
			t.Errorf("%+v became %s", bad, at)
		}
	}
	for _, root := range []string{"", "/", "srv", "/srv/", "/srv/../x"} {
		if at, err := (Folders{Root: root}).path(Work("i1")); err == nil {
			t.Errorf("below %q: %s", root, at)
		}
	}
	if w, v := must(f.path(Work("i1"))), must(f.path(View("i1"))); w != "/srv/pf/work/i1" || v != "/srv/pf/view/i1" {
		t.Errorf("got %s and %s", w, v)
	}
}

// The controller can't see the host's folders, and still knows what an attempt gets.
func TestListLooksAtNoFolder(t *testing.T) {
	f := Folders{Root: "/srv/pf"}
	for at, p := range map[string]Place{"": {}, "work/i1": Work("i1"), "view/a1": View("a1")} {
		want := []launcher.Mount{{Source: "/srv/pf/given/a1", Target: "/run/prifly/given", ReadOnly: true}}
		if at != "" {
			want = append(want, launcher.Mount{Source: "/srv/pf/" + at + "/tree", Target: "/work/tree"}, launcher.Mount{Source: "/srv/pf/" + at + "/cache", Target: "/work/cache"})
		}
		if got, err := f.List(p, "a1"); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %+v %v", at, got, err)
		}
	}
	for _, c := range []struct {
		p       Place
		attempt string
	}{{Place{}, "a/b"}, {Work("a/b"), "a1"}, {View("a2"), "a1"}} {
		if got, err := f.List(c.p, c.attempt); err == nil {
			t.Errorf("%+v for %q: %+v", c.p, c.attempt, got)
		}
	}
}

func TestAfterBackNothingIsGiven(t *testing.T) {
	me := os.Getuid() + 1 // the test need not be root: what is given stays its own
	h := &Handover{Folders: Folders{Root: t.TempDir()}, Keeper: me}
	if err := h.Back("i1", "", "a1", me); err == nil {
		t.Error("PriFly's folders can't be seen, and nothing is held")
	}
	must(0, errors.Join(os.MkdirAll(h.Root+"/work/i2/tree", 0o700), os.WriteFile(h.Root+"/work/i2/tree/f", []byte("x"), 0o600))) // root's empty folder alone would be taken over
	if err := h.Back("i1", "", "a1", me); err != nil {
		t.Error("a place that was never made:", err)
	}
	if _, err := h.For("i1", "", "a1", me); err == nil || !strings.Contains(err.Error(), "gave its folders back") {
		t.Error("a request that waited:", err)
	}
	for _, c := range [][3]string{{"i2", "", "belongs to user"}, {"", "a3", "is not for a2"}, {"i2", "a2", "a Work Item's folders and a view"}, {"../i2", "", "can't name a folder"}} {
		_, err := h.For(c[0], c[1], "a2", me)
		back := h.Back(c[0], c[1], "a2", me)
		_, after := h.For(c[0], c[1], "a2", me)
		if err == nil || !strings.Contains(err.Error(), c[2]) || back == nil || back.Error() != err.Error() || after == nil || !strings.Contains(after.Error(), "gave its folders back") {
			t.Errorf("%v: %v, and back: %v, and after it: %v", c, err, back, after)
		}
		h.back = nil
	}
	for _, pass := range []func(){func() { h.For("", "", "a2", me) }, func() { h.Back("", "", "a2", me) }} { // one after the other
		h.mu.Lock()
		passed := make(chan bool, 1)
		go func() { pass(); passed <- true }()
		if time.Sleep(50 * time.Millisecond); len(passed) > 0 {
			t.Error("folders are passed on while others are")
		}
		h.mu.Unlock()
		<-passed
	}
}

// An attempt can't have anything of it skipped, or use up the launcher's memory and open files.
func TestGiveStopsAtTheFirstTrouble(t *testing.T) {
	f, me, calls, fails := Folders{Root: t.TempDir()}, max(os.Getuid(), 1), 0, 0
	at, was, owns := f.Root+"/view/a1", self, chown
	defer func() { self, chown = was, owns }()
	self = func(fd int) string {
		if calls++; calls == 5 && fails == 5 { // one of the two in the tree is given, and the other one can't be opened then
			_ = errors.Join(os.Rename(at+"/tree/d", at+"/d"), os.Rename(at+"/tree/e", at+"/e"))
		} else if calls == fails { // a call for the tree: its two access lists, its mode, its names
			return at + "/none"
		}
		return was(fd)
	}
	left := func(depth, n int) *Handover {
		must(0, errors.Join(os.MkdirAll(at+"/cache", 0o700), os.MkdirAll(at+"/tree/e", 0o700), os.MkdirAll(at+"/tree"+strings.Repeat("/d", depth), 0o700),
			filepath.WalkDir(at, func(path string, _ fs.DirEntry, _ error) error { return os.Lchown(path, me, -1) })))
		calls, fails, chown = 0, n, func(int, string, int, int, int) error { return map[bool]error{true: fs.ErrPermission}[n == 6] }
		return &Handover{Folders: f, Keeper: me}
	}
	for n, want := range []error{nil, fs.ErrNotExist, fs.ErrNotExist, fs.ErrNotExist, fs.ErrNotExist, fs.ErrNotExist, fs.ErrPermission} {
		if err := left(deepest, n).Back("", "a1", "a1", me); !errors.Is(err, want) {
			t.Error(n, err)
		}
	}
	if _, err := left(deepest+1, 0).For("", "a1", "a1", me); err == nil || !strings.HasPrefix(err.Error(), at+" has folders nested deeper") {
		t.Error("nested too deep:", err)
	}
}

// What a Worker's Docker leaves of root's goes on with the place. Nothing else of root's, or of another attempt's, does.
func TestOnlyWhatAnEngineLeavesIsTakenOver(t *testing.T) {
	is := func(uid, mode uint32, size int64, names uint64) (s unix.Stat_t) {
		s.Uid, s.Mode, s.Size, s.Nlink = uid, mode, size, names
		return s
	}
	was := chown
	defer func() { chown = was }()
	file := must(os.Create(t.TempDir() + "/f"))
	defer file.Close()
	for _, c := range []struct {
		unix.Stat_t
		given bool
	}{
		{is(0, unix.S_IFDIR|0o755, 4096, 3), true}, {is(0, unix.S_IFREG|0o755, 0, 1), true}, {is(20001, unix.S_IFREG, 9, 2), true},
		{is(0, unix.S_IFREG, 1, 1), false}, {is(0, unix.S_IFREG, 0, 2), false}, {is(0, unix.S_IFLNK, 0, 1), false}, {is(0, unix.S_IFIFO, 0, 1), false},
		{is(0, unix.S_IFSOCK, 0, 1), false}, {is(0, unix.S_IFCHR, 0, 1), false}, {is(20003, unix.S_IFDIR, 0, 2), false}, {is(20003, unix.S_IFREG, 0, 1), false},
	} {
		given := 0
		chown = func(_ int, _ string, uid, gid, _ int) error { given = min(uid, gid); return nil }
		if err := give(int(file.Fd()), "f", c.Stat_t, 20001, 20002); (err == nil) != c.given || (given == 20002) != c.given {
			t.Errorf("%o of %d, %d bytes, %d names: %v, given to %d", c.Mode, c.Uid, c.Size, c.Nlink, err, given)
		}
	}
}

// repo returns a repository with two commits on one branch and one on another, and settings that would run a program.
func repo(t *testing.T) (dir string, commits []string) {
	dir = t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet", "--initial-branch=main")
	for i, text := range []string{"one", "two", "other"} {
		if i == 2 {
			git("checkout", "--quiet", "-b", "other", commits[0])
		}
		must(0, os.WriteFile(dir+"/file", []byte(text), 0o644))
		must(0, os.WriteFile(dir+"/"+text, nil, 0o755))
		git("add", "-A")
		git("commit", "--quiet", "-m", text)
		git("tag", text)
		commits = append(commits, git("rev-parse", "HEAD"))
	}
	must(0, os.WriteFile(dir+"/file", []byte("not committed"), 0o644))
	must(0, os.WriteFile(dir+"/.git/trap", []byte("#!/bin/sh\ntouch "+dir+"/.git/ran\n"), 0o755))
	git("config", "uploadpack.packObjectsHook", dir+"/.git/trap")
	git("config", "core.fsmonitor", dir+"/.git/trap")
	return dir, commits
}

func TestMakeGivesExactlyOneCommit(t *testing.T) {
	from, commits := repo(t)
	f, ctx := Folders{Root: t.TempDir()}, context.Background()
	trap := filepath.Join(t.TempDir(), "gitconfig")
	must(0, os.WriteFile(trap, []byte("[core]\n\thooksPath = "+filepath.Dir(trap)+"\n"), 0o600))
	must(0, os.WriteFile(filepath.Dir(trap)+"/post-checkout", []byte("#!/bin/sh\ntouch "+trap+".ran\n"), 0o755))
	t.Setenv("GIT_CONFIG_GLOBAL", trap)
	t.Setenv("GIT_DIR", "/none")
	if err := f.Make(ctx, View("a1"), from, commits[1]); err != nil {
		t.Fatal(err)
	}
	tree := f.Root + "/view/a1/tree"
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", tree}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	if text := must(os.ReadFile(tree + "/file")); string(text) != "two" || git("status", "--porcelain") != "" || git("rev-parse", "HEAD") != commits[1] {
		t.Errorf("got %q, %q, %s", text, git("status", "--porcelain"), git("rev-parse", "HEAD"))
	}
	if git("cat-file", "-t", commits[0]) != "commit" || git("cat-file", "-t", commits[2]) == "commit" || git("for-each-ref") != "" || strings.Contains(string(must(os.ReadFile(tree+"/.git/config"))), from) {
		t.Error("not only this commit and what came before it")
	}
	for _, one := range []string{"hooks", "FETCH_HEAD"} { // the second would name repo
		if _, err := os.Lstat(tree + "/.git/" + one); err == nil {
			t.Errorf("%s is there", one)
		}
	}
	if mode := must(os.Stat(filepath.Dir(tree))).Mode().Perm(); mode != 0o700 {
		t.Errorf("others may enter the place: %v", mode)
	}
	if left := must(os.ReadDir(f.Root + "/view/a1/cache")); len(left) != 0 {
		t.Errorf("the cache holds %v", left)
	}
	if _, err := os.Stat(trap + ".ran"); err == nil {
		t.Error("a hook ran")
	}
	_, before := os.Stat(from + "/.git/ran") // the fetch runs nothing that is named there. Another command does
	_ = exec.Command("git", "-C", from, "--git-dir=.git", "add", "file").Run()
	if _, after := os.Stat(from + "/.git/ran"); before == nil || after != nil {
		t.Error("a program of the other side's settings:", before, after)
	}
	must(0, os.WriteFile(tree+"/mine", nil, 0o600))
	if err := f.Make(ctx, View("a1"), f.Root+"/none", commits[1]); err == nil || !errors.Is(err, fs.ErrExist) || len(must(os.ReadDir(tree))) != 5 {
		t.Errorf("a place that exists was used again, or changed: %v", err)
	}
	if err := f.Make(ctx, Work("i1"), "../../../"+filepath.Base(from), commits[1]); err == nil || !strings.Contains(err.Error(), "not a repository of this host") {
		t.Errorf("another transport, or a path from here: %v", err)
	}
	for _, commit := range []string{"main", commits[1][:12], strings.Repeat("0", 40), ""} {
		if err := f.Make(ctx, Work("i1"), from, commit); err == nil || len(commit) != 40 && !strings.Contains(err.Error(), "not a full commit ID") {
			t.Errorf("%q: got %v", commit, err)
		}
	}
	if left := must(os.ReadDir(f.Root + "/work")); len(left) != 0 {
		t.Errorf("a failed place was left behind: %v", left)
	}
	// One that was cut short, while it was made or deleted, is not taken for a whole one.
	must(0, os.MkdirAll(f.Root+"/work/.i1/tree/old", 0o700))
	if err := f.Make(ctx, Work("i1"), from, commits[0]); err != nil || len(must(os.ReadDir(f.Root+"/work/i1/tree"))) != 3 || len(must(os.ReadDir(f.Root+"/work"))) != 1 {
		t.Errorf("after one that was cut short: %v", err)
	}
	must(0, os.MkdirAll(f.Root+"/view/.a1/tree", 0o700))
	if err := f.Remove(View("a1")); err != nil || len(must(os.ReadDir(f.Root+"/view"))) != 0 {
		t.Errorf("not removed: %v", err)
	}
	if err := f.Remove(View("a1")); err != nil {
		t.Errorf("one that is gone: %v", err)
	}
	if made, removed := f.Make(ctx, Work("../i2"), from, commits[0]), f.Remove(View("../i2")); made == nil || removed == nil {
		t.Errorf("a name that leads elsewhere: %v, %v", made, removed)
	}
}
