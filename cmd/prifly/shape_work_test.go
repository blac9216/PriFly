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

// TestSizeContent does so for a Work Item's predicted size and for a Review
// Package's limit on it, each stated with values a looser rule would take.
func TestSizeContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of "
	inspectContent(t, "wi", "WorkItem/v1", strings.Replace(slice(), `"SLICE"`, `"SLICE", "predicted_size": {"net_lines": {"low": -1, "expected": 0, "high": 1.5}, "files": {"low": 0, "expected": 0},
		"basis": {"code": [{"path": "", "commit": "main"}, {"commit": "`+strings.Repeat("5", 40)+`", "read": true}], "planned": ["`+xenID+`"], "note": "n"}, "exception": "", "approved": true}`, 1),
		"unknown-field .predicted_size.approved"+notPart+"WorkItem/v1", `invalid-commit .predicted_size.basis.code[0].commit: want 40 or 64 lowercase hex, got "main"`,
		"empty-text .predicted_size.basis.code[0].path: want a non-empty string", "missing-field .predicted_size.basis.code[1].path"+absent,
		"unknown-field .predicted_size.basis.code[1].read"+notPart+"WorkItem/v1", "unknown-field .predicted_size.basis.note"+notPart+"WorkItem/v1",
		`invalid-id .predicted_size.basis.planned[0]: want wi_<32 lowercase hex>, got "`+xenID+`"`, "empty-text .predicted_size.exception: want a non-empty string",
		"missing-field .predicted_size.files.high"+absent, "invalid-count .predicted_size.net_lines.high: want integer >= 0, got 1.5", "invalid-count .predicted_size.net_lines.low: want integer >= 0, got -1")
	// What a size rests on, and the item a piece was cut from.
	inspectContent(t, "wi", "WorkItem/v1", strings.Replace(slice(), `"SLICE"`, `"SLICE", "divided_from": "`+xenID+`", "predicted_size": {"net_lines": {"low": 0, "expected": 0, "high": 0}, "files": {"low": 0, "expected": 0, "high": 0},
		"basis": {"rests_on": "GUESS", "code": [{"path": "p", "commit": "`+strings.Repeat("5", 40)+`", "draft": "main"}], "draft": {"sha256": "5", "commit": "main", "lines_added": -1, "lines_removed": "3", "files": 1.5, "lacks": "", "tests": true}}}`, 1),
		`invalid-id .divided_from: want wi_<32 lowercase hex>, got "`+xenID+`"`, `invalid-digest .predicted_size.basis.code[0].draft: want 64 lowercase hex SHA-256, got "main"`,
		`invalid-commit .predicted_size.basis.draft.commit: want 40 or 64 lowercase hex, got "main"`,
		"invalid-count .predicted_size.basis.draft.files: want integer >= 0, got 1.5", "empty-text .predicted_size.basis.draft.lacks: want a non-empty string",
		"invalid-count .predicted_size.basis.draft.lines_added: want integer >= 0, got -1", `invalid-count .predicted_size.basis.draft.lines_removed: want integer >= 0, got "3"`, `invalid-digest .predicted_size.basis.draft.sha256: want 64 lowercase hex SHA-256, got "5"`,
		"unknown-field .predicted_size.basis.draft.tests"+notPart+"WorkItem/v1", `invalid-value .predicted_size.basis.rests_on: want one of TRIAL, READ, ASSUMED, got "GUESS"`)
	inspectContent(t, "rpk", "ReviewPackage/v1", `{"package_kind": "FEATURE", "inputs": [], "baseline_commits": [], "manifest": [], "required_reviews": [], "annotations": [], "unresolved_questions": [],
		"proposed_release": "DELIVERY_PLANNING", "change_size_limit": {"net_lines": 0, "files": 0, "tokens": 1}}`,
		"empty-list .baseline_commits: want 1 or more items", "invalid-count .change_size_limit.files: want integer >= 1, got 0", "invalid-count .change_size_limit.net_lines: want integer >= 1, got 0",
		"unknown-field .change_size_limit.tokens"+notPart+"ReviewPackage/v1", "empty-list .inputs: want 1 or more items", "empty-list .manifest: want 1 or more items", noQuestion, "empty-list .required_reviews: want 1 or more items")
}
