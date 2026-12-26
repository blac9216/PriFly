package bundle

import "testing"

func TestWorkItemShape(t *testing.T) {
	checkShape(t, "WorkItem/v1", "wi.json", []string{"justification", "consumers"},
		[]string{"consumers", "dependencies", "constraints", "collision_keys", "probes", "validation_targets", "projection"})
}
