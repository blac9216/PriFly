package main

import (
	"strings"
	"testing"
)

// TestExecutionEnvelopeContent pins the lines printed for an envelope that is
// valid but for saying it is unbounded, and for one with many faults, costs only
// Factory can account for among them.
func TestExecutionEnvelopeContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of ExecutionEnvelope/v1"
	inspectContent(t, "xen", "ExecutionEnvelope/v1", strings.Replace(envelope, "{", `{"unbounded": true, `, 1), "unknown-field .unbounded"+notPart)
	inspectContent(t, "xen", "ExecutionEnvelope/v1", `{"committed": {"attempts": 0}, "consumed": {"attempts": 0}, "scope": "", "storage": 5, "caf\u00e9": 1,
		"reserves": {"attempts": -1, "worker_minutes": "caf\u00e9", "consumed": 0}}`,
		"missing-field .bounds"+absent, "unknown-field .committed"+notPart, "unknown-field .consumed"+notPart, "missing-field .exhaustion"+absent,
		"missing-field .extension_authority"+absent, "invalid-count .reserves.attempts: want integer >= 0, got -1", "unknown-field .reserves.consumed"+notPart,
		`invalid-count .reserves.worker_minutes: want integer >= 0, got "caf\u00e9"`, "empty-text .scope: want a non-empty string",
		"invalid-type .storage: want string", "missing-field .usage"+absent, `unknown-field ["caf\u00e9"]`+notPart)
}

// TestQualityEvaluationContent pins the lines printed for an evaluation with many
// faults, a release it cannot grant among them. Its phase is one a release can
// open and no evaluated artifact belongs to.
func TestQualityEvaluationContent(t *testing.T) {
	const absent, notPart = ": required field is absent", ": field is not part of QualityEvaluation/v1"
	inspectContent(t, "qev", "QualityEvaluation/v1", `{"subject": `+bslRef+`, "producer": "a", "reviewer": "b", "profile": "", "phase": "EXECUTION_RELEASED",
		"limitations": [""], "owner_release": true, "caf\u00e9": 1, "results": [{`+cited+`, "result": "PASS", "waived": true}, {"evidence": `+bslRef+`, "result": "PASS", "reason": ""}, 7]}`,
		`untrusted-binding : producer "a" and reviewer "b" are not a pair the owner-attested trust profile names`,
		"empty-text .limitations[0]: want a non-empty string", "missing-field .method"+absent, "unknown-field .owner_release"+notPart,
		`invalid-value .phase: want one of INTAKE, ARCHITECTURE, DELIVERY_PLANNING, got "EXECUTION_RELEASED"`, "empty-text .profile: want a non-empty string",
		"unknown-field .results[0].waived"+notPart, "missing-criterion .results[1].criterion: result names no criterion",
		"empty-text .results[1].reason: want a non-empty string", "invalid-type .results[2]: want object", `unknown-field ["caf\u00e9"]`+notPart)
	inspectContent(t, "qev", "QualityEvaluation/v1", `{"subject": `+bslRef+`, "producer": "a", "reviewer": "a", "results": {}}`,
		`untrusted-binding : producer "a" and reviewer "a" are not a pair the owner-attested trust profile names`,
		"missing-field .limitations"+absent, "missing-field .method"+absent, "missing-field .phase"+absent, "missing-field .profile"+absent,
		"invalid-type .results: want array", `self-review .reviewer: reviewer "a" is the producer; a producer cannot review its own work`)
}
