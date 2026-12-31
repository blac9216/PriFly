//go:build linux

package prepared

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/store"
)

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func is(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// begin makes a repository with files of the caller's.
func begin(t *testing.T) (dir, commit string) {
	dir = filepath.Join(t.TempDir(), "there.git")
	commit, err := Repository(dir, map[string][]byte{"a/b.txt": []byte("b\n"), "check.sh": First["check.sh"]})
	ok(t, err)
	return dir, commit
}

// imports lets PriFly import the plan in dir into a new database, which has the project and its repository.
func imports(t *testing.T, project, owner, name, dir string) admission.Answer {
	t.Helper()
	top, none, at := t.TempDir(), []any{}, object{"kind": "project", "id": project}
	ok(t, store.Create(t.Context(), top+"/factory.db", attempttest.ID("fac", 1), "v", time.Now))
	db, err := store.Open(t.Context(), top+"/factory.db")
	ok(t, err)
	w := store.Write{Command: attempttest.Command(1), Records: []map[string]any{
		attempttest.Fixture(t, "project", 0, project, object{"documentation_locations": none, "baseline_policy": object{"kind": "policy", "id": attempttest.ID("pol", 1), "revision": 1}}),
		attempttest.Fixture(t, "policy", 0, attempttest.ID("pol", 1), object{"project": at}),
		attempttest.Fixture(t, "repository", 0, attempttest.ID("repo", 1), object{"project": at, "capabilities": none, "protection_evidence": nil, "owner_name": owner, "repository_name": name})}}
	for i, r := range w.Records {
		w.Events = append(w.Events, store.Event{ID: attempttest.ID("evt", i), Type: "test.imported", TypeVersion: 1, Subject: store.Ref{Kind: r["kind"].(string), ID: r["id"].(string), Revision: 1}})
	}
	_, err = db.Write(t.Context(), w)
	ok(t, errors.Join(err, db.Copy(t.Context(), top+"/seed"), db.Close()))
	here := attempttest.Open(t, top, "seed", admission.Types())
	a, err := (&admission.Importer{Lane: here.Lane, Published: here.Published, Trusted: Trusted}).Import(t.Context(), attempttest.Command(2), dir)
	ok(t, err)
	return a
}

// PriFly's own check and import accept the plan for a project, a repository and a commit, also one that the caller changed.
func TestPriFlyAcceptsThePlan(t *testing.T) {
	_, commit := begin(t)
	project := bundletest.ID("prj", 0xabc)
	for goal, change := range map[string]func(Records){"Write story.txt": nil, "Write more": func(d Records) { d["wi3"]["goal"], d["wi3"][bundletest.Revision] = "Write more", 2 }} {
		dir, text := t.TempDir(), ""
		ok(t, Plan(dir, project, "some/where", commit, change))
		if wrong, _, _ := bundle.Inspect(dir, Trusted); len(wrong) > 0 {
			t.Error(wrong)
		}
		if a := imports(t, project, "some", "where", dir); a.Package == "" {
			t.Error(a.Findings, a.Rejection)
		}
		if a := imports(t, project, "some", "where else", dir); a.Package != "" {
			t.Error("it is imported for another repository too")
		}
		is(t, "whether Parting waits", fmt.Sprint(strings.Contains(read(dir+"/wi1"), `"dependencies":[]`)), "false")
		is(t, "whether Large waits", fmt.Sprint(strings.Contains(read(dir+"/wi3"), `"dependencies":[]`)), "true")
		is(t, "whether its revision is the changed one", fmt.Sprint(strings.Contains(read(dir+"/bundle.json"), `"id":"`+Large+`","path":"wi3","refs":[],"revision":2`)), fmt.Sprint(change != nil))
		all, _ := filepath.Glob(dir + "/*")
		for _, name := range all {
			text += read(name)
		}
		for want, there := range map[string]bool{commit: true, project: true, "some/where": true, `"` + goal + `"`: true, "owner/name": false, bundletest.ID("prj", 1): false} {
			if strings.Contains(text, want) != there {
				t.Errorf("the plan has %s: %v", want, !there)
			}
		}
	}
	if err := Plan(t.TempDir()+"/nowhere", project, "some/where", commit, nil); err == nil {
		t.Error("a folder that isn't there gave no error")
	}
}

func read(file string) string { b, _ := os.ReadFile(file); return string(b) }

func TestTheRepositoryHasTheCallersFiles(t *testing.T) {
	dir, commit := begin(t)
	out, err := git(dir, "log", "--format=%H %s", "--name-only", "main")
	is(t, "its history", fmt.Sprint(out, err), commit+" first\n\na/b.txt\ncheck.sh<nil>")
	tree := t.TempDir()
	if _, err = commits(tree, First, "x"); err == nil {
		t.Error("a folder without a repository gave no error")
	}
	ok(t, os.WriteFile(tree+"/check.sh", First["check.sh"], 0o600))
	for file, want := range map[string]string{"greeting.txt": "Good morning", "parting.txt": "Good night", "story.txt": "A long story"} {
		for text, code := range map[string]int{want: 0, "Good evening": 1} {
			ok(t, os.WriteFile(tree+"/"+file, []byte(text+"\n"), 0o600))
			c := exec.Command("sh", "check.sh", file)
			c.Dir = tree
			if _ = c.Run(); c.ProcessState.ExitCode() != code {
				t.Errorf("the check of %s with %q: %v", file, text, c.ProcessState)
			}
		}
	}
	t.Setenv("TMPDIR", t.TempDir())
	_, err = Repository(t.TempDir()+"/r.git", map[string][]byte{"../x": nil})
	if left, _ := os.ReadDir(os.TempDir()); err == nil || len(left) > 0 {
		t.Errorf("a file outside the repository: %v, %v", err, left)
	}
}

// A command can use it, and no program that is released links it.
func TestWhoUsesIt(t *testing.T) {
	dir := t.TempDir()
	out, err := exec.Command("go", "run", "testdata/program.go", dir+"/r.git", t.TempDir()).CombinedOutput()
	if commit, _ := git(dir+"/r.git", "rev-parse", "main"); err != nil || string(out) != commit+" <nil>\n" {
		t.Errorf("%s, %v", out, err)
	}
	if out, _ = exec.Command("go", "run", "testdata/program.go", dir+"/s.git", dir+"/nowhere").CombinedOutput(); !strings.Contains(string(out), "no such file") {
		t.Errorf("a folder that isn't there: %s", out)
	}
	for _, name := range []string{"priflyd", "prifly", "prifly-worker", "prifly-bootstrap"} {
		out, err := exec.Command("go", "list", "-deps", "github.com/blac9216/PriFly/cmd/"+name).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "PriFly/cmd/"+name) || strings.Contains(string(out), "delivery_loop") {
			t.Errorf("%s links it, or can't be read: %v", name, err)
		}
	}
}
