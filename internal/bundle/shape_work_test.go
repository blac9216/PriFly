package bundle

import "testing"

func TestWorkItemShape(t *testing.T) {
	checkShape(t, "WorkItem/v1", "wi.json", []string{"justification", "consumers", "predicted_size", "predicted_size.basis",
		"predicted_size.basis.code", "predicted_size.basis.planned", "predicted_size.exception",
		"divided_from", "to_divide", "predicted_size.basis.rests_on", "predicted_size.basis.code.draft", "predicted_size.basis.draft", "predicted_size.basis.draft.lacks"},
		[]string{"consumers", "dependencies", "constraints", "collision_keys", "probes", "validation_targets", "projection"})
}
