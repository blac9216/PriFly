package main

import (
	"strings"
	"testing"
)

// TestBaselineContent pins the lines printed for a Baseline with many faults, a
// field claiming acceptance among them, and for a complete one that only lacks its
// obligations and claims acceptance. A reference of the right form is not
// reported, though nothing in the bundle has its ID.
func TestBaselineContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of Baseline/v1"
	id := func(prefix string) string { return prefix + "_" + strings.Repeat("0", 32) }
	exact := func(prefix string) string {
		return `{"id": "` + id(prefix) + `", "revision": 1, "sha256": "` + strings.Repeat("0", 64) + `"}`
	}
	inspectContent(t, "bsl", "Baseline/v1", `{"baseline_kind": "caf\u00e9", "obligations": [{"key": "", "owner_release": true}], "members": [`+exact("wi")+`, `+exact("rpk")+`],
		"source_package": `+exact("rel")+`, "phase_release": `+exact("rpk")+`, "profiles": [], "evidence": [`+exact("evd")+`, `+exact("qev")+`],
		"thresholds": [{"name": "x", "value": 0, "unit": "y"}, {"value": "caf\u00e9"}], "predecessor": `+exact("wi")+`, "accepted": true}`,
		"unknown-field .accepted"+notPart, `invalid-value .baseline_kind: want one of PRODUCT, DESIGN, DELIVERY, got "caf\u00e9"`,
		"missing-field .changes"+absent, "missing-field .constraints"+absent,
		"empty-text .obligations[0].key: want a non-empty string", "unknown-field .obligations[0].owner_release"+notPart, "missing-field .obligations[0].statement"+absent,
		`invalid-id .phase_release.id: want rel_<32 lowercase hex>, got "`+id("rpk")+`"`, "missing-field .policies"+absent,
		`invalid-id .predecessor.id: want bsl_<32 lowercase hex>, got "`+id("wi")+`"`, "empty-list .profiles: want 1 or more items", "missing-field .scope"+absent,
		`invalid-id .source_package.id: want rpk_<32 lowercase hex>, got "`+id("rel")+`"`,
		"missing-field .thresholds[1].name"+absent, "missing-field .thresholds[1].unit"+absent, `invalid-count .thresholds[1].value: want integer >= 0, got "caf\u00e9"`)
	inspectContent(t, "bsl", "Baseline/v1", `{"baseline_kind": "PRODUCT", "scope": "x", "members": [`+exact("pgr")+`], "source_package": `+exact("rpk")+`, "phase_release": `+exact("rel")+`,
		"profiles": ["x"], "policies": [], "constraints": [], "changes": [], "thresholds": [], "evidence": [], "accepted": true}`,
		"unknown-field .accepted"+notPart, "missing-field .obligations"+absent)
}
