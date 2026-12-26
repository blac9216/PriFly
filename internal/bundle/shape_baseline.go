// Baseline/v1: schemas.md "Planning and execution contracts", Baseline row.

package bundle

var baseline = []field{
	req("baseline_kind", enum("PRODUCT", "DESIGN", "DELIVERY")),
	req("scope", text),
	req("obligations", list(1, object(req("key", text), req("statement", text)))),
	req("members", list(1, exact(""))),
	req("source_package", exact("rpk")),
	req("phase_release", exact("rel")),
	req("profiles", list(1, text)),
	req("policies", list(0, text)),
	req("constraints", list(0, text)),
	req("changes", list(0, text)),
	req("thresholds", list(0, object(req("name", text), req("value", count), req("unit", text)))),
	req("evidence", list(0, exact(""))),
	opt("predecessor", exact("bsl")),
}
