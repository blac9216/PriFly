//go:build linux

package candidate

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/results"
)

// evidence is the submission as Verification Evidence. Its artifact is the result itself, which the database holds.
func (s Submission) evidence(from said, body results.Body) (map[string]any, error) {
	plan, baselines := any(nil), []any{}
	inputs, _ := from.attempt["inputs"].([]any)
	for _, ref := range inputs {
		switch ref.(map[string]any)["kind"] {
		case "verification_plan":
			plan = ref
		case "design_baseline", "delivery_baseline":
			baselines = append(baselines, ref)
		}
	}
	if plan == nil || len(baselines) == 0 {
		return nil, fmt.Errorf("%s: %w: a verification plan and a baseline", ID(from.attempt), ErrInputs)
	}
	commands, skipped, observed, outcomes, checks, ran := []any{}, []any{}, []any{}, []any{}, []any{}, [][4]any{}
	for _, c := range s.Checks {
		if run := [4]any{c.Command, c.StartedAt, c.EndedAt, c.ExitCode}; !slices.Contains(ran, run) { // one run can show more than one thing
			ran = append(ran, run)
			commands = append(commands, map[string]any{"command": c.Command, "started_at": c.StartedAt, "ended_at": c.EndedAt, "exit_code": c.ExitCode})
		}
		compared := "It was never seen to fail."
		if c.Control != nil {
			compared = fmt.Sprintf("Where it had to fail, it ended with %d: %s: %s", c.Control.ExitCode, c.Control.How, c.Control.Observed)
		}
		checks = append(checks, c.Evidence)
		observed = append(observed, map[string]any{"check": c.Evidence, "expected": c.Expected, "observed": c.Observed, "comparison": compared, "uncertainty": "Nobody but the Implementer ran it."})
	}
	for _, k := range s.Skipped {
		skipped = append(skipped, map[string]any{"check": k.Check, "reason": k.Reason})
	}
	for _, o := range s.Outcomes {
		outcomes = append(outcomes, o.Key)
	}
	digest, item, manifest := hash(from.raw), from.item, from.attempt["manifest"]
	return map[string]any{"kind": "verification_evidence", "schema_version": 1, "id": NewID("evd"), "revision": json.Number("0"), "project": item["project"], "origin": "IMPLEMENTER",
		"subject": map[string]any{"work_item": map[string]any{"kind": "work_item", "id": ID(item), "revision": item["revision"]}, "verification_plan": plan, "baselines": baselines,
			"repository": item["repository"], "base": s.Candidate.Base, "commit": s.Candidate.Commit, "tree": s.Candidate.Tree},
		"producer":     map[string]any{"worker_attempt": map[string]any{"kind": "worker_attempt", "id": ID(from.attempt)}, "manifest": manifest},
		"scope":        map[string]any{"requirements": item["requirements"], "outcomes": outcomes, "checks": checks},
		"execution":    map[string]any{"commands": commands, "skipped": skipped},
		"environment":  map[string]any{"platform": s.Platform, "configuration": manifest, "test_data": []any{}, "services": []any{}, "external_conditions": []any{}},
		"observations": observed, "test_changes": list(s.TestChanges), "limitations": list(s.limits(body.Limitations)),
		"artifact": map[string]any{"digest": digest, "size": len(from.raw), "media_type": "application/json", "location": "sqlite:artifact_blob/" + digest,
			"access": "Factory", "requirement": "REQUIRED", "retention": "with the attempt's binding"}}, nil
}
