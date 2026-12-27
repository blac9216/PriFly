// WorkItem/v1: C1 "Work Item required fields"; schemas.md "Work Item". The
// fields left to elsewhere are read by body (graph.go), which checks each item
// of dependencies and outcomes against its table here.

package bundle

var workItemFields = []field{
	req("project", typedID("prj")),
	req("initiative", typedID("ini")),
	req("epic", typedID("epc")),
	opt("kind", elsewhere),
	opt("justification", text), // body requires it of an ENABLER
	opt("consumers", elsewhere),
	req("goal", text),
	opt("outcomes", elsewhere),
	req("constraints", list(0, text)),
	req("requirements", list(1, text)),
	req("design", list(1, text)),
	opt("dependencies", elsewhere),
	req("repository", text),
	req("base", commit),
	req("target", text),
	req("implementation_envelope", list(1, text)),
	req("predicted_footprint", list(1, text)),
	req("collision_keys", list(0, text)),
	req("capabilities", list(1, object(req("job", text), req("route", text)))),
	req("evaluations", list(1, text)),
	req("probes", list(0, text)),
	opt("execution_envelope", elsewhere),
	// The Estimate names the Work Item by digest, so a digest here would be a cycle.
	req("estimate", typedID("est")),
	req("validation_targets", list(0, typedID("vt"))),
	req("validation_basis", text),
	req("projection", list(0, object(req("provider", text), req("subject", text)))),
}

var dependencyFields = []field{
	opt("work_item", elsewhere),
	opt("condition", elsewhere),
}

var outcomeFields = []field{
	opt("baseline", elsewhere),
	opt("obligation", elsewhere),
	req("statement", text),
	req("verification", text),
	req("evidence", text),
}
