//go:build linux

package workspaces

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/launcher"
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
	must(0, os.MkdirAll(h.Root+"/work/i2/tree", 0o700))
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
