// ReviewPackage/v1 and PhaseRelease/v1: schemas.md "Packages, estimates and
// review history". A PhaseRelease/v1 file records a release made elsewhere.
// Passing these checks grants nothing: whether its confirmation is genuine and
// the release matches its package is for admission to decide (ADR-0029).

package bundle

var phases = enum("ARCHITECTURE", "DELIVERY_PLANNING", "EXECUTION")

var reviewPackage = []field{
	req("package_kind", enum("FEATURE")),
	req("inputs", list(1, ref(""))),
	req("baseline_commits", list(1, object(req("repository", text), req("commit", commit)))),
	req("manifest", list(1, object(req("path", text), req("kind", text), req("form", enum("SOURCE", "RENDERED", "DIFF")), req("sha256", digest)))),
	req("required_reviews", list(1, text)),
	req("annotations", list(0, object(req("annotation", text), req("location", text), req("disposition", text)))),
	req("unresolved_questions", list(0, text)),
	req("proposed_release", phases),
	opt("change_size_limit", object(req("net_lines", positive), req("files", positive))),
	opt("correction", ref("ecr")),
	opt("split_rule", text), // how items marked to be divided are cut, and what covers the pieces
	opt("question", object(question...)),
}

// question holds the parts of the question to the owner that the package's
// author writes (PRD 8.7). What waits on the answer and the timing are Factory's,
// so neither is a field. The recommendation names an option, and so does
// confirms: the one option that confirming this package chooses.
var question = []field{
	req("needed", text),
	req("background", text),
	req("what_happened", object(req("facts", text), req("evidence", list(1, text)))),
	req("why_it_matters", text),
	req("options", list(1, object(req("option", text), req("consequence", text), req("cost", text), req("undo", text)))),
	req("recommendation", object(req("option", text), req("reason", text))),
	opt("confirms", text),
}

var phaseRelease = []field{
	req("package", ref("rpk")),
	req("planning_record", object(req("id", typedID("plr")), req("revision", positive))),
	req("authorized_phase", phases),
	req("scope", text),
	req("budget", object(req("attempts", positive), req("worker_minutes", positive))),
	req("limitations", list(0, text)),
	req("baselines", list(0, ref("bsl"))),
	req("confirmation", object(req("confirmed_by", text), req("confirmed_at", timestamp), req("locator", text))),
	opt("valid_until", timestamp),
	opt("supersedes", exact("rel")),
}
