package bundle

import "testing"

func TestPlanningGraphShape(t *testing.T) {
	checkShape(t, "PlanningGraph/v1", "pgr.json", []string{"nodes.responsible"}, []string{"edges"})
}

func TestValidationTargetShape(t *testing.T) {
	checkShape(t, "ValidationTarget/v1", "vt.json", nil, []string{"version_set", "blockers"})
}
