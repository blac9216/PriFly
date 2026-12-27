package bundle

import "testing"

// TestPlanningGraphShape frees the goal's responsible, not the decision's, which agree.go requires.
func TestPlanningGraphShape(t *testing.T) {
	checkShape(t, "PlanningGraph/v1", "pgr.json", []string{".nodes[0].responsible"}, []string{"edges"})
}

func TestValidationTargetShape(t *testing.T) {
	checkShape(t, "ValidationTarget/v1", "vt.json", nil, []string{"version_set", "blockers"})
}
