package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// inspectContent adds content to the valid bundle as its $.artifacts[5], and
// asserts exactly the diagnostics want, each below $.artifacts[5].content.
func inspectContent(t *testing.T, prefix, schema, content string, want ...string) {
	t.Helper()
	dir := bundleCopy(t, "valid")
	err := addArtifacts(dir, prefix, schema, content)
	if prefix == "xen" { // named by a Work Item, as an envelope must be
		err = errors.Join(err, addItems(dir, naming(fmt.Sprintf("xen_%032x", 0), slice())))
	}
	if err != nil {
		t.Fatal(err)
	}
	expected := ""
	for _, line := range want {
		expected += strings.Replace(line, " ", " $.artifacts[5].content", 1) + "\n"
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"bundle", "inspect", dir}, &stdout, &stderr)
	if expected += fmt.Sprintf("result: invalid diagnostics=%d (nothing staged or started)\n", len(want)); code != 1 || stdout.String() != expected || stderr.Len() > 0 {
		t.Errorf("exit=%d stdout:\n%s\nstderr: %q; want exit 1:\n%s", code, stdout.String(), stderr.String(), expected)
	}
}

// TestEstimateContent pins the lines printed for an Estimate with many faults, a
// field claiming acceptance among them, and for one that is not an object.
func TestEstimateContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of Estimate/v1"
	inspectContent(t, "est", "Estimate/v1", `{"work_items": [], "sample_size": 0, "active_minutes": {"low": "caf\u00e9", "expected": 0, "high": 0},
		"tokens": {"low": 0, "owner_release": true}, "predecessor": {"id": "wi_`+strings.Repeat("0", 32)+`", "revision": 1, "sha256": "`+strings.Repeat("0", 64)+`"}, "accepted": true, "caf\u00e9": 1}`,
		"unknown-field .accepted"+notPart, `invalid-count .active_minutes.low: want integer >= 0, got "caf\u00e9"`, "missing-field .assumptions"+absent, "missing-field .comparables"+absent,
		"missing-field .confidence"+absent, "missing-field .drivers"+absent, "missing-field .exclusions"+absent, "missing-field .footprint"+absent,
		"missing-field .limitations"+absent, "missing-field .method"+absent, `invalid-id .predecessor.id: want est_<32 lowercase hex>, got "wi_`+strings.Repeat("0", 32)+`"`,
		"missing-field .review_minutes"+absent, "missing-field .route"+absent,
		"missing-field .setup_minutes"+absent, "missing-field .token_basis"+absent,
		"missing-field .tokens.expected"+absent, "missing-field .tokens.high"+absent, "unknown-field .tokens.owner_release"+notPart, "empty-list .work_items: want 1 or more items",
		`unknown-field ["caf\u00e9"]`+notPart)
	inspectContent(t, "est", "Estimate/v1", `[]`, "invalid-content : want one JSON object with unique keys and exact strings")
}
