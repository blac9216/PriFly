package store

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// runBy is Validation Run 1 of target revision 1 with one step more, which says what it has to.
func runBy(t *testing.T, was map[string]any, step string) map[string]any {
	t.Helper()
	target := exact("validation_target", tid("vt", 1), 1)
	rec := maps.Clone(was)
	if rec == nil {
		rec = fixtureRecord(t, "validation_run", 1, tid("vrn", 1), 0, map[string]any{"targets": []any{target}})
	}
	rec["revision"], rec["step"] = rec["revision"].(int64)+1, step
	delete(rec, "results") // without what only an end says, or the schema would refuse a step after it first
	delete(rec, "reason")
	switch {
	case step == "INTERRUPTED":
		rec["reason"] = "x"
	case step == "COMPLETED":
		rec["results"] = []any{map[string]any{"target": target, "outcome": "BLOCKED", "reason": "x"}}
		fallthrough
	case step == "RUNNING":
		rec["attempt"] = named("worker_attempt", tid("att", 1))
	}
	return rec
}

func TestAValidationRunsSteps(t *testing.T) {
	vt := func(n int, revision int64) Ref { return Ref{"validation_target", tid("vt", n), revision} }
	for way, may := range map[string]string{"QUEUED": "RUNNING INTERRUPTED", "QUEUED RUNNING": "COMPLETED INTERRUPTED", "QUEUED RUNNING COMPLETED": "", "QUEUED INTERRUPTED": "", "QUEUED RUNNING INTERRUPTED": ""} {
		for to := range runSteps {
			d, _ := opened(t)
			must(t, d, everyKind(t))
			var rec map[string]any
			for i, step := range strings.Fields(way) {
				rec = runBy(t, rec, step)
				must(t, d, change(2+i, rec))
			}
			at := filepath.Join(t.TempDir(), "copy")
			if err := d.Copy(ctx, at); err != nil {
				t.Fatal(err)
			}
			v, err := OpenView(ctx, at)
			if err != nil {
				t.Fatal(err)
			}
			run, err := v.Testing(ctx, vt(1, 1))
			later, e1 := v.Testing(ctx, vt(1, 2))
			other, e2 := v.Testing(ctx, vt(2, 1))
			if e := errors.Join(err, e1, e2, v.Discard()); e != nil || (run == tid("vrn", 1)) != (may != "") || run != "" && may == "" || later+other != "" {
				t.Errorf("after %s the target is tested by %q, its next revision by %q and another target by %q: %v", way, run, later, other, e)
			}
			before := dump(t, d.read)
			_, err = d.Write(ctx, change(9, runBy(t, rec, to)))
			ok := slices.Contains(strings.Fields(may), to)
			if ok && err != nil || !ok && (err == nil || dump(t, d.read) != before) || !ok && to != "QUEUED" && !errors.Is(err, ErrStep) {
				t.Errorf("%s after %s: %v", to, way, err)
			}
		}
	}
}

// What a run is of is fixed before it starts, and no step says what another one has to.
func TestAValidationRunKeepsWhatItIsOf(t *testing.T) {
	d, _ := opened(t)
	must(t, d, everyKind(t))
	of := func(what string, changed map[string]any) {
		t.Helper()
		if _, err := d.Write(ctx, change(9, changed)); !errors.Is(err, ErrBound) {
			t.Errorf("%s: %v", what, err)
		}
	}
	queued := runBy(t, nil, "QUEUED")
	unknown := maps.Clone(queued)
	unknown["targets"] = []any{exact("validation_target", tid("vt", 1), 2)}
	if _, err := d.Write(ctx, change(9, unknown)); !errors.Is(err, ErrReference) {
		t.Error("a target revision that isn't stored:", err)
	}
	must(t, d, change(2, queued))
	must(t, d, change(3, fixtureRecord(t, "validation_target", 0, tid("vt", 1), 2, nil)))
	other := fixtureRecord(t, "validation_run", 0, "", 0, map[string]any{"version_set": queued["version_set"].([]any)[:1], "targets": unknown["targets"],
		"configuration": queued["contract"], "contract": queued["configuration"]})
	for _, name := range []string{"targets", "version_set", "configuration", "contract"} {
		bad := runBy(t, queued, "RUNNING")
		bad[name] = other[name]
		of("another "+name, bad)
	}
	early := runBy(t, queued, "INTERRUPTED")
	early["attempt"] = named("worker_attempt", tid("att", 1))
	of("interrupted with an attempt that it never had", early)
	running := runBy(t, queued, "RUNNING")
	must(t, d, change(4, running))
	moved := runBy(t, running, "INTERRUPTED")
	moved["attempt"] = named("worker_attempt", tid("att", 2))
	of("another attempt", moved)
	must(t, d, change(5, runBy(t, running, "INTERRUPTED")))
	if got := short(each(t, d, "id, revision, project_id, step", "validation_run") + " " + each(t, d, "validation_run_id, target_id, target_revision", "validation_run_target")); got != "vrn1 3 prj1 INTERRUPTED vrn1 vt1 1" {
		t.Error(got)
	}
}
