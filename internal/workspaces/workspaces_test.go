//go:build linux

package workspaces

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
