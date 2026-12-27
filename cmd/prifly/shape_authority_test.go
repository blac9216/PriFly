package main

import (
	"strings"
	"testing"
)

// absentRef is a well-formed reference to an ID of type prefix that the valid bundle lacks.
func absentRef(prefix string) string {
	return `{"id": "` + prefix + "_" + strings.Repeat("9", 32) + `", "revision": 1, "sha256": "` + strings.Repeat("9", 64) + `"}`
}

// TestReviewPackageContent pins the lines printed for a Review Package with a
// wrong value wherever a looser rule would take it, and one claiming acceptance.
func TestReviewPackageContent(t *testing.T) {
	const notPart = ": field is not part of ReviewPackage/v1"
	inspectContent(t, "rpk", "ReviewPackage/v1", `{"package_kind": "PRODUCT", "inputs": [`+absentRef("pgr")+`],
		"baseline_commits": [{"repository": "r", "commit": "main"}], "manifest": [{"path": "p", "kind": "k", "form": "caf\u00e9", "sha256": "0"}],
		"annotations": [{"annotation": "a", "location": "l", "disposition": "d", "accepted_by_owner": true}], "unresolved_questions": [],
		"proposed_release": "MERGE", "accepted": true, "note": "n"}`,
		"unknown-field .accepted"+notPart, "unknown-field .annotations[0].accepted_by_owner"+notPart,
		`invalid-commit .baseline_commits[0].commit: want 40 or 64 lowercase hex, got "main"`,
		`unresolved-reference .inputs[0].id: no artifact in this bundle has ID "pgr_`+strings.Repeat("9", 32)+`"`,
		`invalid-value .manifest[0].form: want one of SOURCE, RENDERED, DIFF, got "caf\u00e9"`,
		`invalid-digest .manifest[0].sha256: want 64 lowercase hex SHA-256, got "0"`,
		"unknown-field .note"+notPart, `invalid-value .package_kind: want one of FEATURE, got "PRODUCT"`,
		`invalid-value .proposed_release: want one of ARCHITECTURE, DELIVERY_PLANNING, EXECUTION, got "MERGE"`,
		"missing-field .required_reviews: required field is absent")
}

// noQuestion is the line for a package that proposes a release and asks nothing.
const noQuestion = "missing-question .question: a package that proposes a phase release carries no question to the owner"

// ownerQuestion is a question that offers the option a and one named second,
// recommends the one named recommended, and ends with the members rest.
func ownerQuestion(second, recommended, rest string) string {
	return `{"needed": "n", "background": "b", "what_happened": {"facts": "f", "evidence": ["e"]}, "why_it_matters": "w", "options": [{"option": "a", "consequence": "c", "cost": "c", "undo": "u"},
		{"option": "` + second + `", "consequence": "c", "cost": "unknown", "undo": "u"}], "recommendation": {"option": "` + recommended + `", "reason": "r"}` + rest + `}`
}

// TestQuestionContent pins the lines printed for a Review Package's question: none
// in any phase, each part absent, Factory's parts present, and options that are
// repeated, next to each other or not, or not offered.
func TestQuestionContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of ReviewPackage/v1"
	inspect := func(phase, question string, want ...string) {
		t.Helper()
		inspectContent(t, "rpk", "ReviewPackage/v1", `{"package_kind": "FEATURE", "inputs": [{"id": "bsl_6e73c229223db574a3c8fa28dd5a1a5a", "revision": 1, "sha256": "`+bslSHA+`"}],
			"baseline_commits": [{"repository": "r", "commit": "5555555555555555555555555555555555555555"}], "manifest": [{"path": "p", "kind": "k", "form": "SOURCE", "sha256": "`+wiSHA+`"}],
			"required_reviews": ["r"], "annotations": [], "unresolved_questions": [], "proposed_release": "`+phase+`"`+question+`}`, want...)
	}
	inspect("ARCHITECTURE", "", noQuestion)
	inspect("DELIVERY_PLANNING", "", noQuestion)
	inspect("DELIVERY_PLANNING", `, "question": {"options": [{}], "recommendation": {}, "what_happened": {}, "timing": "t", "waiting_work": "w"}`,
		"missing-field .question.background"+absent, "missing-field .question.needed"+absent, "missing-field .question.options[0].consequence"+absent,
		"missing-field .question.options[0].cost"+absent, "missing-field .question.options[0].option"+absent, "missing-field .question.options[0].undo"+absent,
		"missing-field .question.recommendation.option"+absent, "missing-field .question.recommendation.reason"+absent, "unknown-field .question.timing"+notPart,
		"unknown-field .question.waiting_work"+notPart, "missing-field .question.what_happened.evidence"+absent, "missing-field .question.what_happened.facts"+absent,
		"missing-field .question.why_it_matters"+absent)
	inspect("ARCHITECTURE", `, "question": `+ownerQuestion("a", `caf\u00e9`, `, "confirms": "c"`),
		`unresolved-option .question.confirms: the question offers no option "c"`, `duplicate-option .question.options[1].option: option "a" is already offered at options[0]`,
		`unresolved-option .question.recommendation.option: the question offers no option "caf\u00e9"`)
	const thenA = `b", "consequence": "c", "cost": "c", "undo": "u"}, {"option": "a` // options a, b and a
	for _, pair := range [][2]string{{"b", "b"}, {"b", "a"}, {"a", "b"}} {           // any option may be recommended, and any confirmed
		inspect("ARCHITECTURE", `, "question": `+ownerQuestion(thenA, pair[0], `, "confirms": "`+pair[1]+`"`), `duplicate-option .question.options[2].option: option "a" is already offered at options[0]`)
	}
	inspect("ARCHITECTURE", `, "question": `+ownerQuestion(`b", "confirms": "PACKAGE`, "a", `, "confirms": ["a", "b"]`), // a second option to confirm, said twice
		"invalid-type .question.confirms: want string", "unknown-field .question.options[1].confirms"+notPart)
	inspect("ARCHITECTURE", `, "question": `+ownerQuestion("", "c", `, "confirms": "b"`), "empty-text .question.options[1].option: want a non-empty string")
}

// TestPhaseReleaseContent does so for a Phase Release, then for one that claims
// approval without a confirmation and supersedes a release outside the bundle.
func TestPhaseReleaseContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of PhaseRelease/v1"
	nines := strings.Repeat("9", 32) + `"`
	inspectContent(t, "rel", "PhaseRelease/v1", `{"package": `+absentRef("bsl")+`, "planning_record": {"id": "rpk_`+nines+`, "revision": 0},
		"authorized_phase": "MERGE", "budget": {"attempts": 0, "worker_minutes": 0}, "limitations": [], "baselines": [`+absentRef("wi")+`, `+absentRef("bsl")+`],
		"confirmation": {"confirmed_by": "o", "confirmed_at": "today", "locator": "l", "verified": true}, "valid_until": "2026-01-02", "supersedes": `+absentRef("rpk")+`, "note": "n"}`,
		`invalid-value .authorized_phase: want one of ARCHITECTURE, DELIVERY_PLANNING, EXECUTION, got "MERGE"`,
		`invalid-id .baselines[0].id: want bsl_<32 lowercase hex>, got "wi_`+nines, `unresolved-reference .baselines[1].id: no artifact in this bundle has ID "bsl_`+nines,
		"invalid-count .budget.attempts: want integer >= 1, got 0", "invalid-count .budget.worker_minutes: want integer >= 1, got 0",
		`invalid-timestamp .confirmation.confirmed_at: want a UTC time such as 2026-01-02T03:04:05Z, got "today"`, "unknown-field .confirmation.verified"+notPart,
		"unknown-field .note"+notPart, `invalid-id .package.id: want rpk_<32 lowercase hex>, got "bsl_`+nines,
		`invalid-id .planning_record.id: want plr_<32 lowercase hex>, got "rpk_`+nines, "invalid-count .planning_record.revision: want integer >= 1, got 0",
		"missing-field .scope"+absent, `invalid-id .supersedes.id: want rel_<32 lowercase hex>, got "rpk_`+nines,
		`invalid-timestamp .valid_until: want a UTC time such as 2026-01-02T03:04:05Z, got "2026-01-02"`)
	inspectContent(t, "rel", "PhaseRelease/v1", `{"package": `+absentRef("rpk")+`, "approved": true, "supersedes": `+absentRef("rel")+`}`,
		"unknown-field .approved"+notPart, "missing-field .authorized_phase"+absent, "missing-field .baselines"+absent, "missing-field .budget"+absent,
		"missing-field .confirmation"+absent, "missing-field .limitations"+absent, `unresolved-reference .package.id: no artifact in this bundle has ID "rpk_`+nines,
		"missing-field .planning_record"+absent, "missing-field .scope"+absent)
}
