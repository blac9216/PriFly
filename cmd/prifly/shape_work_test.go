package main

import (
	"strings"
	"testing"
)

// TestWorkItemContent pins the lines printed for a Work Item with a wrong value
// for each rule the shared walker cannot tell from a looser one, and with fields
// claiming approval and attempts; for consumers that are not Work Item IDs on a
// SLICE; and for an ENABLER with no justification.
func TestWorkItemContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of WorkItem/v1"
	inspectContent(t, "wi", "WorkItem/v1", `{"kind": "EPIC", "project": "`+wiN(-1)+`", "initiative": "`+wiN(-1)+`", "epic": "`+wiN(-1)+`", "estimate": "`+wiN(-1)+`", "validation_targets": ["`+wiN(-1)+`"],
		"base": "main\u00e9", "goal": "", "requirements": [], "design": ["d", 7], "capabilities": [{"job": "j", "granted": true}], "projection": [{"provider": "p", "synced": true}], "approved": true, "attempts": [], "caf\u00e9": 1,
		"dependencies": [{"condition": "c", "met": true}], "outcomes": [{"baseline": "bsl_6e73c229223db574a3c8fa28dd5a1a5a", "obligation": "AT-08", "evidence": "e", "passed": true}], `+named+`}`,
		"unknown-field .approved"+notPart, "unknown-field .attempts"+notPart, `invalid-commit .base: want 40 or 64 lowercase hex, got "main\u00e9"`,
		"unknown-field .capabilities[0].granted"+notPart, `undeclared-job .capabilities[0].job: the manifest declares no job "j"`, "missing-field .capabilities[0].route"+absent, "missing-field .collision_keys"+absent, "missing-field .constraints"+absent,
		"unknown-field .dependencies[0].met"+notPart, "missing-field .dependencies[0].work_item"+absent, "invalid-type .design[1]: want string",
		`invalid-id .epic: want epc_<32 lowercase hex>, got "`+wiN(-1)+`"`, `invalid-id .estimate: want est_<32 lowercase hex>, got "`+wiN(-1)+`"`, "missing-field .evaluations"+absent,
		"empty-text .goal: want a non-empty string", "missing-field .implementation_envelope"+absent, `invalid-id .initiative: want ini_<32 lowercase hex>, got "`+wiN(-1)+`"`,
		`invalid-kind .kind: want "SLICE" or "ENABLER", got "EPIC"`, "unknown-field .outcomes[0].passed"+notPart, "missing-field .outcomes[0].statement"+absent, "missing-field .outcomes[0].verification"+absent,
		"missing-field .predicted_footprint"+absent, "missing-field .probes"+absent, `invalid-id .project: want prj_<32 lowercase hex>, got "`+wiN(-1)+`"`,
		"missing-field .projection[0].subject"+absent, "unknown-field .projection[0].synced"+notPart, "missing-field .repository"+absent, "empty-list .requirements: want 1 or more items", "missing-field .target"+absent,
		"missing-field .validation_basis"+absent, `invalid-id .validation_targets[0]: want vt_<32 lowercase hex>, got "`+wiN(-1)+`"`, `unknown-field ["caf\u00e9"]`+notPart)
	with := func(old, new string) string { return strings.Replace(slice(), old, new, 1) }
	inspectContent(t, "wi", "WorkItem/v1", with(`"SLICE"`, `"SLICE", "consumers": "`+wiN(-1)+`"`), "invalid-type .consumers: want array")
	// A SLICE's consumers are checked as IDs and not resolved.
	inspectContent(t, "wi", "WorkItem/v1", with(`"SLICE"`, `"SLICE", "consumers": ["`+xenID+`", 7, "`+wiN(99)+`"]`),
		`invalid-id .consumers[0]: want wi_<32 lowercase hex>, got "`+xenID+`"`, "invalid-type .consumers[1]: want string")
	inspectContent(t, "wi", "WorkItem/v1", strings.Replace(with(`"SLICE"`, `"ENABLER", "consumers": ["`+wiN(-1)+`"]`), `"justification": "fixture justification", `, "", 1), "missing-field .justification"+absent)
}
