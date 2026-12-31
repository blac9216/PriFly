//go:build linux

// Package prepared is made-up work for whole runs of PriFly: a repository, an approved plan for it, and a GitHub that merges.
package prepared

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
)

type object = map[string]any

// The plan's Work Items. Each writes one line into a file of its own.
var (
	Greeting = bundletest.ID("wi", 2)
	Parting  = bundletest.ID("wi", 1) // it begins once Greeting is merged
	Large    = bundletest.ID("wi", 3) // it needs nothing, and is for a Worker that says that it is too large
)

// Trusted is who may have made and reviewed the plan.
var Trusted = bundle.Profile{{Producer: "planner", Reviewer: "reviewer"}}

// Initiative is the plan's.
var Initiative = bundletest.ID("ini", 1)

// Phase is the one that the plan asks to release.
const Phase = "EXECUTION"

// First is what the plan's repository begins with: a check that a file has the one line that its name stands for.
var First = map[string][]byte{"AGENTS.md": []byte("Run check.sh for each file that you write.\n"), "check.sh": []byte(`#!/bin/sh
# sh check.sh FILE
case "$1" in greeting.txt) want="Good morning";; parting.txt) want="Good night";; *) want="A long story";; esac
if [ "$(cat "$1" 2>/dev/null)" = "$want" ]; then echo "$1 is right"; else echo "$1 is wrong"; exit 1; fi
`)}

// Repository makes a bare repository in dir, the full path of a folder that isn't there yet, and returns its first commit on main, which has
// the files first.
func Repository(dir string, first map[string][]byte) (commit string, err error) {
	tree, err := os.MkdirTemp("", "prepared")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tree)
	if _, err := git(tree, "init", "-q", "-b", "main"); err != nil {
		return "", err
	}
	if _, err := commits(tree, first, "first"); err != nil {
		return "", err
	}
	if _, err := git(tree, "clone", "-q", "--bare", ".", dir); err != nil {
		return "", err
	}
	return git(dir, "rev-parse", "main")
}

// commits writes the files, with their whole contents, and commits them. Other files stay as they are.
func commits(tree string, files map[string][]byte, message string) (commit string, err error) {
	for name, text := range files {
		if !filepath.IsLocal(name) {
			return "", fmt.Errorf("%s is outside the repository", name)
		}
		path := filepath.Join(tree, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, text, 0o600)); err != nil {
			return "", err
		} else if _, err := git(tree, "add", "--", name); err != nil {
			return "", err
		}
	}
	if _, err := git(tree, "commit", "-qm", message); err != nil {
		return "", err
	}
	return git(tree, "rev-parse", "HEAD")
}

// git runs Git in dir. It gets none of the caller's environment, where GIT_DIR could name another repository.
func git(dir string, args ...string) (string, error) {
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=worker", "-c", "user.email=worker@example.invalid", "-c", "safe.directory=*"}, args...)...)
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := c.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// Records are the plan's records by their names, before their links are written out.
type Records = bundletest.Draft

// writes stands in for a running test in bundletest: it has a folder, and Plan makes an error of what ends a test.
type writes struct{ dir string }

func (writes) Helper()                       {}
func (w writes) TempDir() string             { return w.dir }
func (writes) Fatal(why ...any)              { panic(fmt.Sprint(why...)) }
func (writes) Fatalf(how string, why ...any) { panic(fmt.Sprintf(how, why...)) }

// Plan writes the plan for a project as a bundle into the folder dir, which is there and empty. change may change it first.
func Plan(dir, project, repository, commit string, change func(Records)) (err error) {
	defer func() {
		if why := recover(); why != nil {
			err = fmt.Errorf("the plan: %v", why)
		}
	}()
	t := writes{dir}
	d := bundletest.Plan(t)
	own := bundletest.Plan(t) // so that the third Work Item shares nothing with another
	d["wi3"], d["xen3"] = own["wi1"], own["xen2"]
	d["wi3"]["dependencies"] = []any{}
	for name, file := range map[string]string{"wi1": "parting.txt", "wi2": "greeting.txt", "wi3": "story.txt"} {
		maps.Copy(d[name], object{"goal": "Write " + file, "implementation_envelope": []any{file}, "predicted_footprint": []any{file}, "collision_keys": []any{}, "execution_envelope": "#xen" + name[2:]})
	}
	d["rpk2"]["inputs"] = append(d["rpk2"]["inputs"].([]any), "@wi3")
	d["est1"]["work_items"] = append(d["est1"]["work_items"].([]any), "@wi3")
	d["vt1"]["configuration"] = "one host\nCostly: no" // without that line, PriFly refuses to validate it
	if change != nil {
		change(d)
	}
	raw, err := json.Marshal(d) // the project and the rest stand in many places
	real := strings.NewReplacer(bundletest.ID("prj", 1), project, "owner/name", repository, strings.Repeat("5", 40), commit)
	d = nil
	if err = errors.Join(err, json.Unmarshal([]byte(real.Replace(string(raw))), &d)); err != nil {
		return err
	}
	for _, file := range d {
		if r, ok := file[bundletest.Revision].(float64); ok { // JSON made it one
			file[bundletest.Revision] = int(r)
		}
	}
	d.Put(t)
	file := filepath.Join(dir, "bundle.json")
	if raw, err = os.ReadFile(file); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(real.Replace(string(raw))), 0o600)
}
