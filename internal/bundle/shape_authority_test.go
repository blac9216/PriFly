package bundle

import "testing"

func TestReviewPackageShape(t *testing.T) {
	checkShape(t, "ReviewPackage/v1", "rpk.json", []string{"change_size_limit", "question.confirms", "correction", "split_rule", "forecast", "forecast.attempts", "forecast.attempts_high", "forecast.active_minutes", "forecast.active_minutes_high"}, []string{"annotations", "unresolved_questions"})
}

func TestPhaseReleaseShape(t *testing.T) {
	checkShape(t, "PhaseRelease/v1", "rel.json", []string{"valid_until", "supersedes"}, []string{"limitations", "baselines"})
}
