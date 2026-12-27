// Baseline/v1: schemas.md "Planning and execution contracts", Baseline row.

package bundle

var baselineKinds = []string{"PRODUCT", "DESIGN", "DELIVERY"}

var baseline = []field{
	req("baseline_kind", enum(baselineKinds...)),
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

// declaredKeys returns the obligation keys the Baseline/v1 content m declares, or
// nil when they are not known: m has no list of them, or an item of it states no
// valid key and so may be the one an outcome names. shapes reports both faults.
func declaredKeys(m map[string]any) map[string]bool {
	l, isList := m["obligations"].([]any)
	if !isList {
		return nil
	}
	keys := map[string]bool{}
	for _, o := range l {
		om, _ := o.(map[string]any)
		key, _ := om["key"].(string)
		if key == "" {
			return nil
		}
		keys[key] = true
	}
	return keys
}
