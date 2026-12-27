package main

import (
	"strings"
	"testing"
)

// TestPlanningGraphContent pins the lines printed for a graph with a wrong value
// in each field that takes more than text, and a field claiming a release.
func TestPlanningGraphContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of PlanningGraph/v1"
	const applicability = "want one of APPLICABLE, NOT_APPLICABLE, UNKNOWN, got "
	inspectContent(t, "pgr", "PlanningGraph/v1", `{"planning_record": {"id": "wi_`+strings.Repeat("0", 32)+`", "revision": 0}, "phase": "RELEASED", "scope": "",
		"nodes": [{"key": "G1", "kind": "TASK", "applicability": "MAYBE", "provenance": "p", "approved": true}], "edges": [{"upstream": "G1", "relation": "r"}],
		"concerns": [{"concern": "c", "applicability": "applicable"}], "owner_release": true, "caf\u00e9": 1}`,
		"invalid-value .concerns[0].applicability: "+applicability+`"applicable"`, "missing-field .concerns[0].disposition"+absent,
		"missing-field .edges[0].downstream"+absent, "missing-field .need"+absent,
		"invalid-value .nodes[0].applicability: "+applicability+`"MAYBE"`, "unknown-field .nodes[0].approved"+notPart,
		`invalid-value .nodes[0].kind: want one of GOAL, REQUIREMENT, CONSTRAINT, QUESTION, CLAIM, OPTION, DECISION, RISK, got "TASK"`,
		"missing-field .nodes[0].statement"+absent, "unknown-field .owner_release"+notPart,
		`invalid-value .phase: want one of INTAKE, ARCHITECTURE, DELIVERY_PLANNING, EXECUTION_RELEASED, CLOSED, CANCELLED, got "RELEASED"`,
		`invalid-id .planning_record.id: want plr_<32 lowercase hex>, got "wi_`+strings.Repeat("0", 32)+`"`,
		`invalid-count .planning_record.revision: want integer >= 1, got 0`,
		"empty-text .scope: want a non-empty string", `unknown-field ["caf\u00e9"]`+notPart)
}

// TestValidationTargetContent pins the lines printed for a target that states its
// own proof, and for one with only that fault.
func TestValidationTargetContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of ValidationTarget/v1"
	inspectContent(t, "vt", "ValidationTarget/v1", `{"intended_behavior": "b", "configuration": "c", "requirements": [], "scenarios": ["s"],
		"version_set": [{"repository": "r", "commit": "main", "proven": true}], "state": "PROVEN", "caf\u00e9": 1}`,
		"missing-field .blockers"+absent, "missing-field .capability"+absent, "empty-list .requirements: want 1 or more items",
		"unknown-field .state"+notPart, `invalid-commit .version_set[0].commit: want 40 or 64 lowercase hex, got "main"`,
		"unknown-field .version_set[0].proven"+notPart, `unknown-field ["caf\u00e9"]`+notPart)
	inspectContent(t, "vt", "ValidationTarget/v1", `{"capability": "c", "intended_behavior": "b", "configuration": "c", "requirements": ["r"], "scenarios": ["s"],
		"version_set": [], "blockers": [], "state": "PROVEN"}`, "unknown-field .state"+notPart)
}
