package bundle_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
)

// TestReadGivesTheBundle reads each example and a whole plan. An accepted one comes with every file as the
// manifest lists it, and a refused one with the findings of Inspect and no file.
func TestReadGivesTheBundle(t *testing.T) {
	dirs, err := filepath.Glob("../../tests/fixtures/bundles/*")
	plan, _ := bundletest.Plan(t).Put(t)
	damaged, _ := bundletest.Plan(t).Put(t)
	_ = os.WriteFile(filepath.Join(damaged, "wi1"), []byte("{}"), 0o600) // if this fails, the bundle is accepted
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
