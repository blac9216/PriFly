// Estimate/v1: schemas.md "Packages, estimates and review history"; PF-PLAN-05.

package bundle

// span is a predicted range in the unit its field names.
var span = object(req("low", count), req("expected", count), req("high", count))

var estimate = []field{
	req("work_items", list(1, ref("wi"))),
	req("footprint", list(1, text)),
	req("route", text),
	req("comparables", list(0, text)),
	req("sample_size", count),
	req("active_minutes", span),
	req("review_minutes", span),
	req("setup_minutes", span),
	opt("tokens", span),
	req("token_basis", text),
	req("method", text),
	req("drivers", list(1, text)),
	req("assumptions", list(0, text)),
	req("exclusions", list(0, text)),
	req("confidence", text),
	req("limitations", list(1, text)),
	opt("predecessor", exact("est")),
}
