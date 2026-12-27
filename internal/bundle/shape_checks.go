// ExecutionEnvelope/v1 and QualityEvaluation/v1: schemas.md "Minimum semantic
// field groups"; P9 and P9b. content.go and provenance.go check the fields marked
// elsewhere. An envelope holds no consumed or committed cost: Factory accounts
// for it.

package bundle

var executionEnvelope = []field{
	req("bounds", elsewhere),
	req("scope", text),
	req("reserves", object(req("attempts", count), req("worker_minutes", count))),
	req("usage", text), // the limit, or UNKNOWN and why; so too storage
	req("storage", text),
	req("exhaustion", text),
	req("extension_authority", text),
}

var qualityEvaluation = []field{
	req("subject", elsewhere),
	req("producer", elsewhere),
	req("reviewer", elsewhere),
	req("profile", text),
	req("phase", enum("INTAKE", "ARCHITECTURE", "DELIVERY_PLANNING")), // the evaluated artifact's, not the one a release would open
	req("method", text),
	req("results", list(0, object( // evaluation refuses an empty list
		opt("criterion", elsewhere), // evidence reports its absence
		req("result", elsewhere),
		opt("applicability", elsewhere),
		req("evidence", elsewhere),
		req("reason", text),
	))),
	req("limitations", list(0, text)),
}
