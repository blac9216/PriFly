package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/release"
	"github.com/blac9216/PriFly/internal/release/releasetest"
	"github.com/blac9216/PriFly/internal/store"
)

func TestMake(t *testing.T) {
	images, files := releasetest.Layouts(t)
	commit, dir := strings.Repeat("a", 40), filepath.Join(t.TempDir(), "new")
	do := func(args ...string) (string, error) {
		var out strings.Builder
		err := run(args, &out)
		return strings.TrimSpace(out.String()), err
	}
	digest, err := do("make", "-commit", commit, "-images", images, "-files", files, "-tool", "buildkit=1", "-tool", "syft=2", dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "release.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := release.Parse(b, digest)
	lineage, wrong := store.Lineage()
	if err != nil || wrong != nil {
		t.Fatal(err, wrong)
	} else if m.Commit != commit || m.Database != lineage[len(lineage)-1].ID || len(m.Tools) != 2 || m.Tools["syft"] != "2" {
		t.Errorf("the manifest says %+v", m)
	}
	fresh := filepath.Join(t.TempDir(), "new")
	good := []string{"make", "-commit", commit, "-images", images, "-files", files, "-tool", "a=1"}
	for _, args := range [][]string{{}, {"run", fresh}, good, slices.Concat(good, []string{fresh, fresh}), slices.Concat(good, []string{"-x", fresh}), slices.Concat(good, []string{"-tool", "syft", fresh}),
		slices.Concat(good, []string{"-tool", "syft=", fresh}), slices.Concat(good, []string{"-tool", "=1", fresh}), slices.Concat(good, []string{"-tool", "a=2", fresh}),
		append(slices.Delete(slices.Clone(good), 1, 3), fresh), append(slices.Delete(slices.Clone(good), 3, 5), fresh), append(slices.Delete(slices.Clone(good), 5, 7), fresh), append(good[:7:7], fresh)} {
		if _, err := do(args...); !errors.Is(err, errUsage) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if _, err := do(append(good, fresh)...); err != nil { // so each of them was refused for its own fault
		t.Error(err)
	}
	if out, err := do(append(good, fresh)...); !errors.Is(err, os.ErrExist) || out != "" {
		t.Errorf("a second time: %q, %v", out, err)
	}
}
