// PlanningGraph/v1 and ValidationTarget/v1: schemas.md "Planning Graph" and
// "Validation Target/Run"; planning.md; validation.md; phases from state-machines.md.

package bundle

var applicability = enum("APPLICABLE", "NOT_APPLICABLE", "UNKNOWN")

var planningGraph = []field{
	req("planning_record", object(req("id", typedID("plr")), req("revision", positive))),
	req("phase", enum("INTAKE", "ARCHITECTURE", "DELIVERY_PLANNING", "EXECUTION_RELEASED", "CLOSED", "CANCELLED")),
	req("need", text),
	req("scope", text),
	req("nodes", list(1, object(
		req("key", text),
		req("kind", enum("GOAL", "REQUIREMENT", "CONSTRAINT", "QUESTION", "CLAIM", "OPTION", "DECISION", "RISK")),
		req("statement", text),
		req("applicability", applicability),
		req("provenance", text),
		opt("responsible", text),
	))),
	req("edges", list(0, object(
		req("upstream", text),
		req("downstream", text),
		req("relation", text),
	))),
	req("concerns", list(1, object(
		req("concern", text),
		req("applicability", applicability),
		req("disposition", text),
		opt("responsible", text), // agree.go requires it of an UNKNOWN concern
	))),
}

// validationTarget has no state: Factory records whether a target is proven.
var validationTarget = []field{
	req("capability", text),
	req("intended_behavior", text),
	req("configuration", text),
	req("requirements", list(1, text)),
	req("scenarios", list(1, text)),
	req("version_set", list(0, object(
		req("repository", text),
		req("commit", commit),
	))),
	req("blockers", list(0, text)),
}
