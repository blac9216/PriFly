// External evaluation provenance: who produced and who reviewed a
// QualityEvaluation/v1 artifact, checked against an owner-attested trust
// profile, and the exact artifacts it evaluates and cites (C1 "exact review
// subject, producer/reviewer independence, named external reviewer identity";
// ADR-0029). The profile is data given to Inspect, never read from a bundle:
// a bundle cannot vouch for itself. Registering it through the owner control
// interface comes later; until then the CLI passes none, so every binding is
// untrusted. Field names are implementation allocations (RP-18).

package bundle

import "slices"

// Binding is one external producer and independent reviewer pair, each an
// exact name. Their form beyond a non-empty string is not fixed yet.
type Binding struct{ Producer, Reviewer string }

// Profile is the owner-attested trust profile: the pairs an imported
// evaluation may name. A nil Profile trusts no pair.
type Profile []Binding

// provenance checks the producer, reviewer and subject of the evaluation
// content m at cp and returns the subject's reference for closure. A producer
// cannot review its own work, and only a pair trusted names exactly, in that
// order, is trusted: no other field, label or comment grants trust.
func (c *checker) provenance(m map[string]any, cp string, trusted Profile) []identity {
	producer, reviewer := c.party(m, cp, "producer"), c.party(m, cp, "reviewer")
	if producer != "" && producer == reviewer {
		c.add(cp+".reviewer", "self-review", "reviewer %s is the producer; a producer cannot review its own work", Quote(reviewer))
	}
	if producer != "" && reviewer != "" && !slices.Contains(trusted, Binding{producer, reviewer}) {
		c.add(cp, "untrusted-binding", "producer %s and reviewer %s are not a pair the owner-attested trust profile names",
			Quote(producer), Quote(reviewer))
	}
	if _, present := m["subject"]; present {
		return c.ref(m["subject"], cp+".subject", "QualityEvaluation/v1", "")
	}
	return nil
}

// party returns the external identity named at cp.key, or "" when it is not a
// non-empty string or is shaped as a typed ID. An import cannot claim a Factory
// attempt identity (C1; schemas.md), and Factory's records, attempts among
// them, carry typed IDs; no attempt ID prefix is allocated yet, so a typed-ID
// shape of any prefix is refused.
func (c *checker) party(m map[string]any, cp, key string) string {
	s, ok := c.str(m, cp, key)
	if ok && s == "" {
		c.add(cp+"."+key, "unnamed-party", "evaluation names no external %s", key)
	} else if idRE.MatchString(s) {
		c.add(cp+"."+key, "fabricated-attempt", "%s is shaped as a typed ID; an imported evaluation cannot claim a Factory attempt identity", Quote(s))
		return ""
	}
	return s
}

// evidence checks the result o at rp, a closed object, for a non-empty
// criterion and an evidence reference, which it returns for closure.
func (c *checker) evidence(o map[string]any, rp string) []identity {
	c.closed(o, rp, "QualityEvaluation/v1", "criterion", "result", "applicability", "evidence")
	c.text(o, rp, "criterion", "missing-criterion", "result names no criterion")
	if _, present := o["evidence"]; !present {
		c.add(rp+".evidence", "missing-field", "required field is absent")
		return nil
	}
	return c.ref(o["evidence"], rp+".evidence", "QualityEvaluation/v1", "")
}
