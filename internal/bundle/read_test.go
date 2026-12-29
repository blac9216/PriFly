package bundle_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
)

// change changes the manifest in dir. A test that uses it fails when nothing changes.
func change(dir, old, now string) {
	raw, _ := os.ReadFile(filepath.Join(dir, "bundle.json"))
	_ = os.WriteFile(filepath.Join(dir, "bundle.json"), bytes.Replace(raw, []byte(old), []byte(now), 1), 0o600)
}

// TestReadGivesTheBundle reads each example and a whole plan. An accepted one comes with every file as the
// manifest lists it, and a refused one with the findings of Inspect and no file.
func TestReadGivesTheBundle(t *testing.T) {
	dirs, err := filepath.Glob("../../tests/fixtures/bundles/*")
	plan, _ := bundletest.Plan(t).Put(t)
	damaged, _ := bundletest.Plan(t).Put(t)
	change(damaged, `"FEATURE"`, `"OTHER"`) // one finding, and no more
	trusted := bundle.Profile{{Producer: "planner", Reviewer: "reviewer"}, {Producer: "fixture producer session", Reviewer: "fixture reviewer session"}}
	accepted := []string{}
	for _, dir := range append(dirs, plan, damaged) {
		b, found, notices := bundle.Read(dir, trusted)
		if f, n, digest := bundle.Inspect(dir, trusted); !slices.Equal(found, f) || !slices.Equal(notices, n) || b.Digest != digest {
			t.Errorf("%s: Read finds %v, %v; Inspect %v, %v", dir, found, notices, f, n)
		}
		if len(found) > 0 {
			if b.Files != nil {
				t.Errorf("%s is refused, and gives %d files", dir, len(b.Files))
			}
			continue
		}
		accepted = append(accepted, filepath.Base(dir))
		raw, _ := os.ReadFile(filepath.Join(dir, "bundle.json"))
		var m struct {
			ID        string `json:"bundle_id"`
			Revision  int64
			Scope     struct{ Project string }
			Artifacts []struct {
				ID, Schema, Path, SHA256 string
				Revision                 int64
			}
		}
		if err := json.Unmarshal(raw, &m); err != nil || b.ID != m.ID || b.Revision != m.Revision || b.Project != m.Scope.Project || b.Digest != fmt.Sprintf("%x", sha256.Sum256(raw)) || len(b.Files) != len(m.Artifacts) {
			t.Fatalf("%s: %v; %s %d of %s, %s, %d files", dir, err, b.ID, b.Revision, b.Project, b.Digest, len(b.Files))
		}
		for i, a := range m.Artifacts {
			want := bundle.File{ID: a.ID, Type: a.Schema, Digest: a.SHA256, Revision: a.Revision}
			want.Raw, _ = os.ReadFile(filepath.Join(dir, a.Path))
			d := json.NewDecoder(bytes.NewReader(want.Raw))
			d.UseNumber()
			if err := d.Decode(&want.Content); err != nil || !reflect.DeepEqual(b.Files[i], want) {
				t.Errorf("%s: file %d is\n%+v\nwant\n%+v, %v", dir, i, b.Files[i], want, err)
			}
		}
	}
	if err != nil || !slices.Equal(accepted, []string{"all-schemas", "valid", filepath.Base(plan)}) {
		t.Errorf("accepted: %v, %v", accepted, err)
	}
}

// TestReadMemory reads a plan in which 100 more entries name one target of 300,000 values, at the highest
// revision. All that this allocates, and so all that it can hold at once, is within the 1 GiB of MaxValues.
func TestReadMemory(t *testing.T) {
	draft, more := bundletest.Plan(t), ""
	bundletest.Set("vt1", "scenarios", slices.Repeat([]any{"a"}, 300000))(draft)
	dir, digests := draft.Put(t)
	for i := range 100 {
		more += fmt.Sprintf(`{"id":"%s","revision":1,"schema":"ValidationTarget/v1","path":"vt1","sha256":"%s","refs":[]},`, bundletest.ID("vt", 100+i), digests["vt1"])
	}
	change(dir, `"revision":1,"schema":"Ext`, `"revision":9223372036854775807,"schema":"Ext`)
	change(dir, `{"artifacts":[`, `{"artifacts":[`+more)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	b, found, _ := bundle.Read(dir, bundle.Profile{{Producer: "planner", Reviewer: "reviewer"}})
	if runtime.ReadMemStats(&after); after.TotalAlloc-before.TotalAlloc > 1<<30 || len(b.Files) < 100 || b.Revision != math.MaxInt64 || slices.ContainsFunc(b.Files, func(f bundle.File) bool { return f.Content == nil }) {
		t.Errorf("%d bytes allocated for %d files of revision %d, or one without content; %v", after.TotalAlloc-before.TotalAlloc, len(b.Files), b.Revision, found)
	}
}
