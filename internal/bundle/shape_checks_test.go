package bundle

import "testing"

func TestExecutionEnvelopeShape(t *testing.T) {
	checkShape(t, "ExecutionEnvelope/v1", "xen.json", nil, nil)
}

// TestQualityEvaluationShape frees no field: the fixture states applicability only
// where its result, NOT_APPLICABLE, needs it.
func TestQualityEvaluationShape(t *testing.T) {
	checkShape(t, "QualityEvaluation/v1", "qev.json", nil, []string{"limitations"})
}
