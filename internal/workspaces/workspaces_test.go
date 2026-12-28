//go:build linux

package workspaces

import (
	"strings"
	"testing"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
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
