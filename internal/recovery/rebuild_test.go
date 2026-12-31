package recovery

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/store"
)

// V10c (D4), the part that needs no real storage. Position 6 holds the whole database, and 13 was never published.
func TestTheRecordedStateOrNone(t *testing.T) {
	const stock, first = "the stock restore", "every file from the first"
	damage := func(f *factory, name string) {
		b := bytes.Clone(f.s3.Objects["db/1/"+name])
		b[len(b)-1]++
		f.s3.Objects["db/1/"+name] = b
	}
	refuse := func(f *factory, name string) {
		f.s3.Answer = func(r *http.Request) int { return map[bool]int{true: 403}[strings.HasSuffix(r.URL.Path, name)] }
	}
	for name, c := range map[string]struct {
		damage func(f *factory)
		how    string
		err    error
		says   []string
	}{
		"sound":                   {func(f *factory) {}, stock, nil, nil},
		"a file that nobody uses": {func(f *factory) { damage(f, replicatest.Name(2)) }, stock, nil, nil},
		"the snapshot":            {func(f *factory) { damage(f, snap(4)) }, first, nil, nil},
		"a file of both ways":     {func(f *factory) { damage(f, replicatest.Name(10)) }, "", ErrNoMatch, []string{stock, first, "exit status 1", "position 10"}},
		"a file of each way": {func(f *factory) { damage(f, snap(4)); delete(f.s3.Objects, "db/1/"+replicatest.Name(2)) }, "", ErrNoMatch,
			[]string{snap(4), "position 2:"}},
		"the tool lies":                           {func(f *factory) { f.lies = true }, first, nil, nil},
		"it lies, and a file is gone":             {func(f *factory) { f.lies = true; delete(f.s3.Objects, "db/1/"+replicatest.Name(2)) }, "", ErrNoMatch, []string{"position 12 has the digest", "position 2:"}},
		"the tool fails":                          {func(f *factory) { f.fails = true }, first, nil, nil},
		"it fails, and a file is damaged":         {func(f *factory) { f.fails = true; damage(f, replicatest.Name(2)) }, "", ErrUnsettled, []string{"exit status 2", "position 2:"}},
		"no files lead there, and one is damaged": {func(f *factory) { f.fails, f.plan = true, replica.ErrMismatch; damage(f, replicatest.Name(2)) }, "", ErrNoMatch, []string{"exit status 2", "position 2:"}},
		"it has no plan, and a file is damaged":   {func(f *factory) { f.fails, f.plan = true, errors.New("no plan"); damage(f, replicatest.Name(2)) }, "", ErrUnsettled, []string{"no plan", "position 2:"}},
		"no answer, then damage":                  {func(f *factory) { refuse(f, snap(4)); damage(f, replicatest.Name(2)) }, "", ErrUnsettled, []string{"403", "position 2:"}},
		"damage, then no answer":                  {func(f *factory) { damage(f, snap(4)); refuse(f, replicatest.Name(2)) }, "", ErrUnsettled, []string{"403"}},
		"another record":                          {func(f *factory) {}, "", ErrNoMatch, []string{digest([]byte("x"))}},
		"no room is left":                         {func(f *factory) { f.grant.Reserve(r2transport.Room{Requests: 24576 - 3}, 0) }, "", ErrUnsettled, []string{"reservation"}},
	} {
		f := begin(t)
		for i := range 13 {
			f.commit(t, store.Write{})
			if f.copy(t, i == 5); i == 3 {
				f.snapshot()
			}
		}
		right, recorded := f.was[12], digest(f.was[12])
		if name == "another record" {
			recorded = digest([]byte("x"))
		}
		c.damage(f)
		im := &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}
		must(t, os.WriteFile(im.Path, []byte("what was there before"), 0o600))
		before := len(f.s3.Objects)
		how, err := f.rebuild().To(t.Context(), im, 12, recorded)
		if how != c.how || !errors.Is(err, c.err) || errors.Is(err, ErrNoMatch) && errors.Is(err, ErrUnsettled) || len(f.s3.Objects) != before {
			t.Errorf("%s: %q, %v", name, how, err)
		}
		for _, says := range c.says {
			if !strings.Contains(fmt.Sprint(err), says) {
				t.Errorf("%s: %v doesn't say %q", name, err, says)
			}
		}
		b, _ := os.ReadFile(im.Path)
		if left, _ := filepath.Glob(im.Path + "*"); c.err == nil && (!bytes.Equal(b, right) || im.At != 12 || im.SHA256 != digest(b)) || c.err != nil && (len(left) != 0 || im.At != 0) {
			t.Errorf("%s: an image of %d bytes at %d, and %q", name, len(b), im.At, left)
		}
		for _, k := range f.s3.Seen {
			if !strings.HasPrefix(k, "GET") {
				t.Errorf("%s: %s", name, k)
			}
		}
		if want := map[string]int{"sound": 1 + 12 - 4, "the tool lies": 1 + 12 - 4 + 12}[name]; want > 0 && len(f.s3.Seen) != want {
			t.Errorf("%s took %q", name, f.s3.Seen)
		}
	}
}

// A failure of this machine is no proof of damage.
func TestALocalFailureSettlesNothing(t *testing.T) {
	f := begin(t)
	for range 4 {
		f.commit(t, store.Write{})
		f.copy(t, false)
	}
	f.lies = true
	im := &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}
	f.s3.Answer = func(r *http.Request) int {
		if strings.HasSuffix(r.URL.Path, replicatest.Name(3)) && os.Remove(im.Path) == nil { // the image can't be written after it
			must(t, os.Mkdir(im.Path, 0o700))
		}
		return 0
	}
	if how, err := f.rebuild().To(t.Context(), im, 3, digest(f.was[3])); !errors.Is(err, ErrUnsettled) || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("%q, %v", how, err)
	}
}
