package bundle

import "testing"

func TestBaselineShape(t *testing.T) {
	checkShape(t, "Baseline/v1", "bsl.json", []string{"predecessor"}, []string{"policies", "constraints", "changes", "thresholds", "evidence"})
}
