// Contents that are each well formed and still contradict themselves or the
// manifest: a Planning Graph's nodes, concerns and edges, an Estimate's ranges,
// the Project, Initiative, profiles and jobs a Work Item or an evaluation names, a
// Work Item its Estimate does not name, a Work Item with no supported size within
// the change size limit, and a parent Baseline of another kind
// (schemas.md "cross-record consistency"). A value that is absent or invalid is
// reported by its shape and not compared. Time and memory are linear in the contents.

package bundle

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/estimates"
)

// header is what bundle.json declares of the whole bundle: a component is ""
// or nil when it is absent, invalid or, for jobs and profiles, empty, and then
// nothing is compared with it.
type header struct {
	project, initiative string
	jobs, profiles      map[string]bool
}

// declaration is what one distinct Baseline/v1 or Estimate/v1 content declares:
// a Baseline's kind and obligation keys, or the Work Item IDs an Estimate names.
// kind is "" and names nil when they are not known.
type declaration struct {
	kind  string
	names map[string]bool
	past  *history
	holds [2]int64 // an envelope's attempts and Worker minutes, 0 when not known, -1 when too large
}

// typed returns v when it is a valid ID of type prefix, else "".
func typed(v any, prefix string) string {
	if s, _ := v.(string); idRE.MatchString(s) && strings.HasPrefix(s, prefix+"_") {
		return s
	}
	return ""
}

// estimated returns the Work Item IDs the Estimate/v1 content m names, or nil
// when they are not known, as declaredKeys does.
func estimated(m map[string]any) map[string]bool {
	l, isList := m["work_items"].([]any)
	if !isList {
		return nil
	}
	ids := map[string]bool{}
	for _, r := range l {
		o, _ := r.(map[string]any)
		id := typed(o["id"], "wi")
		if id == "" {
			return nil
		}
		ids[id] = true
	}
	return ids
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

// ranges rejects each range names gives of the object m, whose fields are at
// prefix, when its low, expected and high are counts out of order.
func (c *checker) ranges(prefix string, m map[string]any, names ...string) {
	for _, name := range names {
		o, _ := m[name].(map[string]any)
		low, expected, high := numberText(o["low"]), numberText(o["expected"]), numberText(o["high"])
		if countRE.MatchString(low) && countRE.MatchString(expected) && countRE.MatchString(high) && (less(expected, low) || less(high, expected)) {
			c.add(prefix+name, "unordered-range", "want low <= expected <= high, got %s, %s and %s", Quote(o["low"]), Quote(o["expected"]), Quote(o["high"]))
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

// firsts maps each ID in entries to what the first entry of that ID declares:
// nothing known when its bytes were not read.
func (w workItems) firsts(entries []workItem) map[string]declaration {
	declared := map[string]declaration{}
	for _, it := range entries {
		if _, seen := declared[it.id]; !seen {
			declared[it.id] = declaration{}
			if it.body >= 0 {
				declared[it.id] = w.declared[it.body]
			}
		}
	}
	return declared
}

// estimates rejects a Work Item entry whose Estimate does not name it; graph
// reports an Estimate that is not in the bundle.
func (c *checker) estimates(w workItems) {
	declared := w.firsts(w.estimated)
	for _, it := range w.items {
		if it.id == "" || it.body < 0 {
			continue
		}
		id := w.bodies[it.body].estimate
		if names := declared[id].names; names != nil && !names[it.id] {
			c.add(it.path+".content.estimate", "unestimated-work-item", "Estimate/v1 artifact %s does not name Work Item %s", Quote(id), Quote(it.id))
		}
	}
}

// sizeUnits are the fields of a predicted size and of the limit on it.
var sizeUnits = [2]string{"net_lines", "files"}

// predicted is the size one Work Item content states: the upper end of each of
// sizeUnits, "" when it is not a valid count, whether the size and its basis are
// stated, the one Work Item the basis rests on, "" when it rests on more or on
// code, and the reason it gives for being an exception, "" for none. The rest is
// what a correction needs, and the mark of an item that is still to be divided.
type predicted struct {
	high          [2]string
	stated, based bool
	sole          string
	exception     string
	basis         string         // the weakest that applies, of bases
	lines         estimates.Size // at most estimates.Max each
	sized         bool           // lines can be read
	planned       map[string]bool
	marked        bool
	waits         []edge // what a mark waits for
	expects       string // the pull requests a mark states, "" when that is not a valid count
}

// sizeLimit is the change size limit of the Review Package content at path: each
// of sizeUnits, "" when it is not a valid count.
type sizeLimit struct {
	path       string
	most       [2]string
	stated     bool
	correction string         // the EstimateCorrection it names, "" when that is not a valid ID
	corrected  bool           // it names one
	forecast   map[string]any // nil when it states none that can be read
	forecasts  bool           // it states one
	splits     bool           // it states a split rule
}

// sized reads the predicted size of the WorkItem/v1 content m into b, with the
// Work Items its basis names, and rejects a range out of order.
func (c *checker) sized(b *body, m map[string]any) {
	v, stated := m["predicted_size"]
	o, _ := v.(map[string]any)
	b.size = &predicted{stated: stated}
	b.size.exception, _ = o["exception"].(string)
	c.ranges(b.path+".content.predicted_size.", o, sizeUnits[:]...)
	for i, unit := range sizeUnits {
		span, _ := o[unit].(map[string]any)
		b.size.high[i] = countRE.FindString(numberText(span["high"]))
	}
	basis, _ := o["basis"].(map[string]any)
	_, read := basis["code"]
	_, planned := basis["planned"]
	b.size.based = read || planned
	items, _ := basis["planned"].([]any)
	b.size.basis, b.size.planned = proved(basis), map[string]bool{}
	lines, _ := o["net_lines"].(map[string]any)
	expected, one := bounded(lines["expected"])
	high, both := bounded(lines["high"])
	b.size.lines, b.size.sized = estimates.Size{Expected: expected, High: high}, one && both
	mark, _ := m["to_divide"].(map[string]any)
	_, b.size.marked = m["to_divide"]
	b.size.expects = revisionRE.FindString(numberText(mark["pull_requests"]))
	waits, _ := mark["waits_for"].([]any)
	for k, v := range waits {
		b.size.waits = append(b.size.waits, edge{"waits_for", k, typed(v, "wi")})
	}
	for k, v := range items {
		id := typed(v, "wi")
		if id != "" {
			b.artifacts = append(b.artifacts, edge{"planned", k, id})
			b.size.planned[id] = true
		}
		if k == 0 && !read {
			b.size.sole = id
		} else if id != b.size.sole {
			b.size.sole = ""
		}
	}
}

// proved returns the weakest basis that applies to a size (PRD 11.8): what the
// author claims, or a weaker one when the proof is not named. Whether the proof
// shows what is claimed is for plan review.
func proved(basis map[string]any) string {
	draft, drafted := basis["draft"].(map[string]any)
	_, lacks := draft["lacks"]
	_, read := basis["code"]
	_, planned := basis["planned"]
	switch claim := basis["rests_on"]; {
	case planned || !read:
		return "ASSUMED"
	case claim == "TRIAL" && drafted && !lacks:
		return "TRIAL"
	case claim == "TRIAL" || claim == "READ":
		return "READ"
	}
	return "ASSUMED"
}

// limited returns the change size limit of the ReviewPackage/v1 content m at p.
func limited(p string, m map[string]any) sizeLimit {
	v, stated := m["change_size_limit"]
	o, _ := v.(map[string]any)
	l := sizeLimit{path: p, stated: stated}
	for i, unit := range sizeUnits {
		l.most[i] = revisionRE.FindString(numberText(o[unit]))
	}
	r, _ := m["correction"].(map[string]any)
	_, named := m["correction"]
	_, l.splits = m["split_rule"]
	l.forecast, _ = m["forecast"].(map[string]any)
	_, l.forecasts = m["forecast"]
	l.correction, l.corrected = typed(r["id"], "ecr"), named
	return l
}

// sizes rejects, once a Review Package proposes execution, such a package with no
// change size limit, a Work Item with no size or no basis for it, and one whose
// upper end, or whose expected size once corrected (PF-PLAN-15), is over the limit,
// the lowest when packages differ (PF-PLAN-11). An item marked to be divided is not
// held to the limit, and the mark is rejected when it is not needed or does not
// hold. It returns a notice, not a rejection, for each Work Item that names itself an
// exception; the limit alone is not held against that one. Whether the owner
// released the exception is for admission to decide. Another notice counts the sizes
// that too few earlier results are there to correct.
func (c *checker) sizes(w workItems) (notices checker) {
	if len(w.packages) == 0 {
		return nil
	}
	var most [2]string
	splits, named := true, "" // the first correction a package names
	for _, l := range w.packages {
		splits = splits && l.splits
		if !l.corrected {
			c.add(l.path+".content.correction", "missing-correction", "a package proposed for execution names no correction of its predictions")
		} else if named = cmp.Or(named, l.correction); l.correction != "" && l.correction != named {
			c.add(l.path+".content.correction", "different-correction", "packages proposed for execution name different corrections")
		}
		if !l.stated {
			c.add(l.path+".content.change_size_limit", "missing-size-limit", "a package proposed for execution states no change size limit")
		}
		if _, ok := bounded(json.Number(l.most[0])); !ok && l.most[0] != "" {
			c.add(l.path+".content.change_size_limit.net_lines", "too-large", "want at most %d, got %s", estimates.Max, l.most[0])
		}
		for i, n := range l.most {
			if n != "" && (most[i] == "" || less(n, most[i])) {
				most[i] = n
			}
		}
	}
	past := w.firsts(w.corrections)[named].past
	limit, ok := bounded(json.Number(most[0]))
	if !ok {
		limit = 0 // none that a corrected size can be held to
	}
	provisional := 0
	for _, it := range w.items {
		if it.body < 0 || w.bodies[it.body].size == nil {
			continue // unread or not an object, and reported as that
		}
		s, p := w.bodies[it.body].size, it.path+".content.predicted_size"
		if !s.stated {
			c.add(p, "missing-size", "Work Item %s is proposed for execution and states no predicted size", Quote(it.id))
			continue
		}
		if !s.based || s.sole != "" && s.sole == it.id {
			c.add(p+".basis", "missing-size-basis", "Work Item %s names neither the code its size was read against nor another Work Item that will create it", Quote(it.id))
		}
		if past != nil && past.of[s.basis].Used == 0 && s.lines.Expected >= estimates.Floor {
			provisional++
		}
		if s.exception != "" {
			notices.add(p+".exception", "size-exception", "Work Item %s names itself an exception to the change size limit: %s", Quote(it.id), Quote(s.exception))
		}
		over, exempt := false, s.marked || s.exception != ""
		// A ratio of one or less changes nothing: the author's upper end is held to the limit below.
		if past != nil && limit > 0 && s.sized && past.of[s.basis].Middle > 100 && past.of[s.basis].Over(estimates.Size{Expected: s.lines.Expected}, limit) {
			if over = true; !exempt {
				c.add(p+".net_lines.expected", "oversized-work-item", "Work Item %s is expected to take %d net lines once corrected by earlier results that were %s, over the change size limit of %s",
					Quote(it.id), past.of[s.basis].Apply(s.lines, limit).Expected, s.basis, most[0])
			}
		}
		for i, unit := range sizeUnits {
			if high := s.high[i]; most[i] != "" && less(most[i], high) {
				if over = true; !exempt {
					c.add(p+"."+unit+".high", "oversized-work-item", "Work Item %s predicts up to %s %s, over the change size limit of %s", Quote(it.id), high, strings.ReplaceAll(unit, "_", " "), most[i])
				}
			}
		}
		if s.marked {
			known := past != nil && limit > 0 && s.sized && most[1] != "" && s.high[1] != ""
			c.marked(it, s, known && !over, splits)
		}
	}
	if provisional > 0 {
		notices.add(w.packages[0].path+".content.correction", "provisional-sizes", "too few earlier results have the basis of these sizes, so they stay as their authors state them: %d", provisional)
	}
	c.forecasts(&notices, w, past, limit)
	return notices
}

// marked rejects the mark of the Work Item it, whose size is s, when the item is
// within the limit, when what it waits for is not a planned item that its size
// rests on, and when a package states no split rule.
func (c *checker) marked(it workItem, s *predicted, within, splits bool) {
	p := it.path + ".content.to_divide"
	if within {
		c.add(p, "needless-mark", "Work Item %s is within the change size limit, so there is nothing to divide", Quote(it.id))
	}
	if !splits {
		c.add(p, "missing-split-rule", "Work Item %s is to be divided and the package states no split_rule", Quote(it.id))
	}
	for _, e := range s.waits {
		if e.id != "" && (e.id == it.id || !s.planned[e.id]) {
			c.add(e.path(it.path), "unsupported-mark", "the size of Work Item %s does not rest on code that %s will create", Quote(it.id), Quote(e.id))
		}
	}
}

// parents rejects a parent the manifest names whose Baseline is of another kind.
func (c *checker) parents(parents []identity, w workItems) {
	declared := w.firsts(w.baselines)
	for _, r := range parents {
		want := strings.ToUpper(strings.TrimPrefix(r.path, "$.parents."))
		if kind := declared[r.id].kind; slices.Contains(baselineKinds, kind) && kind != want {
			c.add(r.path+".id", "wrong-baseline-kind", "want a %s Baseline, %s is a %s Baseline", want, Quote(r.id), kind)
		}
	}
}
