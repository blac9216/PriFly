// Contents that are each well formed and still contradict themselves or the
// manifest: a Planning Graph's nodes, concerns and edges, an Estimate's ranges,
// and the Project, Initiative, profiles and jobs a Work Item or an evaluation
// names (schemas.md "cross-record consistency"). A value that is absent or
// invalid is reported by its shape and not compared. Time and memory are linear
// in the contents.

package bundle

import (
	"fmt"
	"strings"
)

// header is what bundle.json declares of the whole bundle: a component is ""
// or nil when it is absent, invalid or, for jobs and profiles, empty, and then
// nothing is compared with it.
type header struct {
	project, initiative string
	jobs, profiles      map[string]bool
}

// typed returns v when it is a valid ID of type prefix, else "".
func typed(v any, prefix string) string {
	if s, _ := v.(string); idRE.MatchString(s) && strings.HasPrefix(s, prefix+"_") {
		return s
	}
	return ""
}

// planning rejects, in the PlanningGraph/v1 content m at p, a node repeating an
// earlier node's key, a question, a decision, or a node or a concern of UNKNOWN
// applicability that names nobody responsible, and an edge naming no node. While
// a node states no valid key, any edge may name it, so no edge is reported.
func (c *checker) planning(p string, m map[string]any) {
	np := p + ".content.nodes"
	nodes, known := m["nodes"].([]any)
	first := map[string]int{}
	for i, n := range nodes {
		o, _ := n.(map[string]any)
		key, _ := o["key"].(string)
		if j, seen := first[key]; key == "" {
			known = false
		} else if seen {
			c.add(fmt.Sprintf("%s[%d].key", np, i), "duplicate-node", "node key %s is already declared at %s[%d].key", Quote(key), np, j)
		} else {
			first[key] = i
		}
		if _, present := o["responsible"]; !present && (o["kind"] == "QUESTION" || o["kind"] == "DECISION" || o["applicability"] == "UNKNOWN") {
			c.add(fmt.Sprintf("%s[%d].responsible", np, i), "unowned", "a question, a decision or an unknown names nobody responsible")
		}
	}
	concerns, _ := m["concerns"].([]any)
	for i, v := range concerns {
		o, _ := v.(map[string]any)
		if _, present := o["responsible"]; !present && o["applicability"] == "UNKNOWN" {
			c.add(fmt.Sprintf("%s.content.concerns[%d].responsible", p, i), "unowned", "an unknown names nobody responsible")
		}
	}
	edges, _ := m["edges"].([]any)
	for i, e := range edges {
		o, _ := e.(map[string]any)
		for _, end := range []string{"upstream", "downstream"} {
			key, _ := o[end].(string)
			if _, found := first[key]; known && key != "" && !found {
				c.add(fmt.Sprintf("%s.content.edges[%d].%s", p, i, end), "unresolved-node", "no node of this graph has key %s", Quote(key))
			}
		}
	}
}

// ranges rejects each range of the Estimate/v1 content m at p whose low, expected
// and high are counts out of order.
func (c *checker) ranges(p string, m map[string]any) {
	for _, name := range []string{"active_minutes", "review_minutes", "setup_minutes", "tokens"} {
		o, _ := m[name].(map[string]any)
		low, expected, high := numberText(o["low"]), numberText(o["expected"]), numberText(o["high"])
		if countRE.MatchString(low) && countRE.MatchString(expected) && countRE.MatchString(high) && (less(expected, low) || less(high, expected)) {
			c.add(p+".content."+name, "unordered-range", "want low <= expected <= high, got %s, %s and %s", Quote(o["low"]), Quote(o["expected"]), Quote(o["high"]))
		}
	}
}

// less compares two counts of any length: countRE admits no leading zero.
func less(a, b string) bool { return len(a) < len(b) || len(a) == len(b) && a < b }

// inScope rejects a Work Item content m at p whose Project or Initiative is not
// the manifest's, or whose evaluations or capabilities name a profile or a job it
// does not declare.
func (c *checker) inScope(p string, m map[string]any, top header) {
	for _, f := range [][3]string{{"project", "prj", top.project}, {"initiative", "ini", top.initiative}} {
		if id := typed(m[f[0]], f[1]); id != "" && f[2] != "" && id != f[2] {
			c.add(p+".content."+f[0], "scope-mismatch", "Work Item names %s, the manifest declares %s", Quote(id), Quote(f[2]))
		}
	}
	evaluations, _ := m["evaluations"].([]any)
	for i, v := range evaluations {
		c.undeclared("profile", v, fmt.Sprintf("%s.content.evaluations[%d]", p, i), top.profiles)
	}
	capabilities, _ := m["capabilities"].([]any)
	for i, v := range capabilities {
		o, _ := v.(map[string]any)
		c.undeclared("job", o["job"], fmt.Sprintf("%s.content.capabilities[%d].job", p, i), top.jobs)
	}
}

// undeclared rejects the profile or job, as noun says, that v names at path when
// declared, the manifest's set of them, is known and does not hold it.
func (c *checker) undeclared(noun string, v any, path string, declared map[string]bool) {
	if s, _ := v.(string); s != "" && declared != nil && !declared[s] {
		c.add(path, "undeclared-"+noun, "the manifest declares no %s %s", noun, Quote(s))
	}
}
