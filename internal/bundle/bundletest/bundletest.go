// Package bundletest writes whole plans as bundles, for the tests of what reads them.
package bundletest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
)

// ID is the nth ID with a prefix.
func ID(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

// Draft is a plan by file name. "@name" stands for the exact reference to another file, "#name" for its ID.
type Draft map[string]object

type object = map[string]any

// T is the part of a running test that is used here, so that a command can stand in for one.
type T interface {
	Helper()
	TempDir() string
	Fatal(...any)
	Fatalf(string, ...any)
}

var types = map[string]string{"bsl": "Baseline/v1", "pgr": "PlanningGraph/v1", "rpk": "ReviewPackage/v1", "wi": "WorkItem/v1", "est": "Estimate/v1",
	"xen": "ExecutionEnvelope/v1", "vt": "ValidationTarget/v1", "qev": "QualityEvaluation/v1", "rel": "PhaseRelease/v1", "ecr": "EstimateCorrection/v1"}

// order is that in which the files are written: each names only earlier ones by digest.
var order = []string{"ecr1", "pgr1", "pgr2", "pgr3", "rpk1", "rel1", "rpk6", "rel3", "bsl1", "bsl2", "bsl3", "bsl4", "bsl5", "bsl6", "xen1", "xen2", "xen3", "xen4", "xen5", "vt1", "wi1", "wi2", "wi3", "wi4", "wi5", "est1", "rpk2", "rpk3", "rpk4", "rpk5", "rpk7", "qev1", "qev2", "qev3"}

// Name is the ID of a file of the plan.
func Name(name string) string { return ID(name[:len(name)-1], int(name[len(name)-1]-'0')) }

// parse reads a JSON object.
func parse(t T, s string) (m object) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("%v in %s", err, s)
	}
	return m
}

// Plan is a whole plan that Factory accepts: an earlier package with its release, a design and a delivery
// baseline from it, two Work Items, and the package that proposes them.
func Plan(t T) Draft {
	base := `"scope": "s", "obligations": [{"key": "OB1", "statement": "Nothing is lost"}], "members": ["@pgr1", "@ecr1"], "source_package": "@rpk1", "phase_release": "@rel1",
		"profiles": ["plan-quality/v1"], "policies": ["no paid API"], "constraints": ["C1", "one writer"], "changes": [], "thresholds": [{"name": "restore", "value": 900, "unit": "seconds"}], "evidence": []`
	pack := func(phase, inputs string) object {
		return parse(t, `{"package_kind": "FEATURE", "inputs": [`+inputs+`], "baseline_commits": [{"repository": "owner/name", "commit": "`+strings.Repeat("5", 40)+`"}],
		"manifest": [{"path": "plan.md", "kind": "plan", "form": "SOURCE", "sha256": "`+strings.Repeat("6", 64)+`"}], "required_reviews": ["plan-quality/v1"], "annotations": [], "unresolved_questions": [],
		"proposed_release": "`+phase+`", "correction": "@ecr1", "change_size_limit": {"net_lines": 400, "files": 15}, "question": {"needed": "n", "background": "b", "what_happened": {"facts": "f", "evidence": ["plan.md"]},
		"why_it_matters": "w", "options": [{"option": "go", "consequence": "c", "cost": "c", "undo": "u"}, {"option": "wait", "consequence": "c", "cost": "c", "undo": "u"}],
		"recommendation": {"option": "go", "reason": "r"}, "confirms": "go"}}`)
	}
	item := func(rest string) object {
		return parse(t, `{"dependencies": [], "outcomes": [{"baseline": "#bsl1", "obligation": "OB1", "statement": "It restores", "verification": "go test", "evidence": "its output"},
			{"baseline": "#bsl2", "obligation": "OB2", "statement": "It is as designed", "verification": "review", "evidence": "the review"}],
		"execution_envelope": "#xen1", "project": "`+ID("prj", 1)+`", "initiative": "`+ID("ini", 1)+`", "epic": "`+ID("epc", 1)+`", "goal": "g", "target": "main", "repository": "owner/name", "validation_basis": "H1",
		"base": "`+strings.Repeat("5", 40)+`", "requirements": ["R1", "plain words"], "implementation_envelope": ["internal/a/", "go.mod"], "predicted_footprint": ["internal/a/"],
		"predicted_size": {"net_lines": {"low": 1, "expected": 2, "high": 3}, "files": {"low": 1, "expected": 1, "high": 1}, "basis": {"code": [{"path": "a", "commit": "`+strings.Repeat("5", 40)+`"}]}},
		"design": ["C3"], "evaluations": ["implementation-quality/v1"], "constraints": ["one writer"], "collision_keys": ["store"], "probes": ["pull the plug"],
		"capabilities": [{"job": "implementer.implementation/v1", "route": "any"}], "estimate": "#est1", "validation_targets": ["#vt1"], "projection": [], `+rest+`}`)
	}
	span := `{"low": 1, "expected": 2, "high": 3}`
	envelope := `{"bounds": {"attempts": 8, "repairs_per_attempt": 2, "attempt_minutes": 90, "worker_minutes": 720}, "scope": "s", "exhaustion": "stop", "extension_authority": "the owner",
			"reserves": {"attempts": 1, "worker_minutes": 90}, "usage": "UNKNOWN: not reported", "storage": "1 GiB"}`
	const none = `{"results_used": 0, "middle": 0, "high": 0, "total": 0}` // no result is known, so the plan needs no forecast
	return Draft{
		"pgr1": parse(t, `{"planning_record": {"id": "`+ID("plr", 1)+`", "revision": 4}, "phase": "DELIVERY_PLANNING", "need": "n", "scope": "s", "nodes": [
			{"key": "R1", "kind": "REQUIREMENT", "statement": "A restore reaches the frontier", "applicability": "APPLICABLE", "provenance": "p"},
			{"key": "R2", "kind": "REQUIREMENT", "statement": "Two hosts agree", "applicability": "NOT_APPLICABLE", "provenance": "p"},
			{"key": "C1", "kind": "CONSTRAINT", "statement": "One host", "applicability": "APPLICABLE", "provenance": "p"}],
			"edges": [{"upstream": "R1", "downstream": "C1", "relation": "r"}], "concerns": [{"concern": "privacy", "applicability": "NOT_APPLICABLE", "disposition": "d"}]}`),
		"rpk1": pack("DELIVERY_PLANNING", `"@pgr1"`), "rpk2": pack("EXECUTION", `"@bsl1", "@bsl2", "@wi1", "@wi2"`),
		"rel1": parse(t, `{"package": "@rpk1", "planning_record": {"id": "`+ID("plr", 1)+`", "revision": 4}, "authorized_phase": "DELIVERY_PLANNING", "scope": "s", "budget": {"attempts": 8, "worker_minutes": 720},
			"limitations": [], "baselines": [], "valid_until": "2027-12-29T10:00:00Z", "supersedes": {"id": "`+ID("rel", 9)+`", "revision": 1, "sha256": "`+strings.Repeat("9", 64)+`"}, "confirmation": {"confirmed_by": "the owner", "confirmed_at": "2026-12-29T10:00:00Z", "locator": "issue 38"}}`),
		"bsl1": parse(t, `{"baseline_kind": "DELIVERY", `+base+`}`), "bsl2": parse(t, `{"baseline_kind": "DESIGN", `+strings.ReplaceAll(base, "OB1", "OB2")+`}`), "bsl3": parse(t, `{"baseline_kind": "PRODUCT", `+base+`}`),
		"ecr1": parse(t, `{"method": "estimate-correction/v1", "predictor": "EXTERNAL_PLANNER", "results": [], "limitations": ["l"], "ratios": {"TRIAL": `+none+`, "READ": `+none+`, "ASSUMED": `+none+`}}`),
		"xen1": parse(t, envelope), "xen2": parse(t, envelope),
		"vt1": parse(t, `{"capability": "restore", "intended_behavior": "b", "configuration": "one host", "requirements": ["R1", "R2"], "scenarios": ["a lost host"], "version_set": [], "blockers": []}`),
		"wi1": item(`"kind": "SLICE", "dependencies": [{"work_item": "#wi2", "condition": "PR integrated"}]`),
		"wi2": item(`"kind": "ENABLER", "justification": "j", "consumers": ["#wi1"], "requirements": ["OB1"], "execution_envelope": "#xen2", "collision_keys": []`),
		"est1": parse(t, `{"work_items": ["@wi1", "@wi2"], "footprint": ["internal/a/"], "drivers": ["d"], "limitations": ["l"], "comparables": [], "assumptions": [], "exclusions": [], "sample_size": 0,
			"active_minutes": `+span+`, "review_minutes": `+span+`, "setup_minutes": `+span+`, "route": "any", "token_basis": "t", "method": "m", "confidence": "low"}`),
		"qev1": Evaluation(t, "@rpk2", "planner"),
	}
}

// Evaluation is one of subject, by a trusted reviewer.
func Evaluation(t T, subject, producer string) object {
	return parse(t, `{"subject": "`+subject+`", "producer": "`+producer+`", "reviewer": "reviewer", "profile": "plan-quality/v1", "phase": "DELIVERY_PLANNING", "method": "m", "limitations": ["l"],
		"results": [{"criterion": "c", "result": "PASS", "reason": "r", "evidence": "@pgr1"}]}`)
}

// Revision is the member that gives a file another revision than 1. The file doesn't hold it.
const Revision = "~revision"

func (d Draft) revision(name string) int {
	r, _ := d[name][Revision].(int)
	return max(r, 1)
}

// Put writes d as a bundle and returns its folder. Its digests are by file name.
func (d Draft) Put(t T) (string, map[string]string) {
	t.Helper()
	dir, digests, entries := t.TempDir(), map[string]string{}, []any{}
	var fill func(any) any
	fill = func(v any) any {
		switch v := v.(type) {
		case string:
			if name, ok := strings.CutPrefix(v, "@"); ok {
				return object{"id": Name(name), "revision": d.revision(name), "sha256": digests[name]}
			} else if name, ok := strings.CutPrefix(v, "#"); ok {
				return Name(name)
			}
		case []any:
			out := []any{}
			for _, one := range v {
				out = append(out, fill(one))
			}
			return out
		case object:
			out := object{}
			for name, one := range v {
				out[name] = fill(one)
			}
			delete(out, Revision)
			return out
		}
		return v
	}
	for _, name := range order {
		if d[name] == nil {
			continue
		}
		b, _ := json.Marshal(fill(d[name]))
		digests[name] = fmt.Sprintf("%x", sha256.Sum256(b))
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, object{"id": Name(name), "revision": d.revision(name), "schema": types[name[:len(name)-1]], "path": name, "sha256": digests[name], "refs": []any{}})
	}
	parents := fill(object{"product": "@bsl3", "design": "@bsl2"})
	if d["bsl6"] != nil {
		parents = fill(object{"product": "@bsl6", "design": "@bsl5"})
	}
	b, _ := json.Marshal(object{"schema": bundle.Schema, "bundle_id": ID("bnd", 1), "revision": 1, "scope": object{"project": ID("prj", 1), "initiative": ID("ini", 1)}, "package_kind": "FEATURE", "parents": parents,
		"jobs": []string{"implementer.implementation/v1"}, "profiles": []string{"plan-quality/v1", "implementation-quality/v1"}, "artifacts": entries})
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, digests
}

// Set changes one member of a file of the plan, and removes it for nil.
func Set(name, member string, value any) func(Draft) {
	return func(d Draft) {
		if d[name][member] = value; value == nil {
			delete(d[name], member)
		}
	}
}

// Without leaves files out.
func Without(names ...string) func(Draft) {
	return func(d Draft) {
		maps.DeleteFunc(d, func(name string, _ object) bool { return slices.Contains(names, name) })
	}
}
