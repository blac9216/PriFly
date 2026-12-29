// Work Item content checks: the kind, consumers, dependencies and outcomes read
// from each WorkItem/v1 artifact's bytes, and the dependency graph over them (C1
// "acyclic dependencies"; "SLICE or justified ENABLER with named consumers";
// "explicit dependency conditions"; "coverage of all outcomes"; "finite
// envelopes"), and one Work Item per execution envelope. The table in
// shape_work.go checks the other fields. Also the question a Review Package asks.

package bundle

import (
	"fmt"
	"slices"
	"strings"
)

// edge is a reference from a Work Item's content to a Work Item ID or, when
// list is a key of resolves, to the ID of an artifact of that key's schema;
// list and k locate it, and its path is built only when it is reported.
type edge struct {
	list string // "dependencies", "consumers" or a key of resolves
	k    int
	id   string // "" when absent or invalid
}

func (e edge) path(p string) string {
	switch e.list {
	case "consumers":
		return fmt.Sprintf("%s.content.consumers[%d]", p, e.k)
	case "outcomes":
		return fmt.Sprintf("%s.content.outcomes[%d].baseline", p, e.k)
	case "planned":
		return fmt.Sprintf("%s.content.predicted_size.basis.planned[%d]", p, e.k)
	case "waits_for":
		return fmt.Sprintf("%s.content.to_divide.waits_for[%d]", p, e.k)
	case "execution_envelope", "estimate":
		return p + ".content." + e.list
	case "validation_targets":
		return fmt.Sprintf("%s.content.validation_targets[%d]", p, e.k)
	}
	return fmt.Sprintf("%s.content.dependencies[%d].work_item", p, e.k)
}

// resolves maps an edge list whose IDs are looked up by schema to that schema
// and the code reported when no entry of that schema has the ID.
var resolves = map[string][2]string{"outcomes": {"Baseline/v1", "unresolved-baseline"},
	"execution_envelope": {"ExecutionEnvelope/v1", "unresolved-envelope"}, "planned": {"WorkItem/v1", "unresolved-work-item"},
	"estimate": {"Estimate/v1", "unresolved-estimate"}, "validation_targets": {"ValidationTarget/v1", "unresolved-target"}}

// body is the references read from one distinct content, reported at path, the
// first Work Item entry naming those bytes; slice is whether its kind is SLICE;
// envelope and estimate are the valid IDs of those names, and known is whether the
// content is an object naming an envelope; size is nil when it is not an object.
type body struct {
	path                   string
	envelope, estimate     string
	deps, users, artifacts []edge
	slice, known           bool
	claims                 []claim
	size                   *predicted
}

// claim is an outcome's edge to its Baseline and the obligation, a non-empty
// string, it names there.
type claim struct {
	edge
	obligation string
}

// workItem is one WorkItem/v1 artifact entry at path with its ID ("" when
// invalid) and the index of its bytes' body (-1 when they were not read), or
// one Baseline/v1 or Estimate/v1 entry with the index of its bytes' declaration
// instead.
type workItem struct {
	path, id string
	body     int
}

// workItems holds the Work Item entries and the bodies they name, the schema
// and ID of every artifact entry, the first ExecutionEnvelope/v1 entry of each
// ID, and whether an entry of an unsupported WorkItem schema version, which may
// be a Work Item, exists, the Baseline/v1 and Estimate/v1 entries and what
// each distinct content of either declares, and the artifact bytes left to read (negative once
// MaxArtifactBytes is passed). Content is parsed once per schema and SHA-256 of exact bytes: entries
// sharing bytes share their references and diagnostics, so memory is linear in
// the bundle's bytes, not entries × bytes.
type workItems struct {
	items                  []workItem
	bodies                 []body
	digest                 map[string]int
	schemaIDs              map[string]bool // schema + " " + ID
	envelopes              []identity
	baselines              []workItem
	estimated              []workItem
	corrections, enveloped []workItem
	packages               []sizeLimit // of the packages proposed for execution
	declared               []declaration
	files                  []File                    // every file that was read
	contents               map[string]map[string]any // what was decoded, by digest; nil keeps none
	top                    header                    // what the contents must agree with
	unknown                bool
	left                   int
	values                 int        // the JSON values counted so far, past MaxValues once a content is refused
	trusted                Profile    // the external producer/reviewer pairs trusted
	refs                   []identity // the references contents hold that closure resolves
}

// read checks content of schema, whose SHA-256 is digest, at the entry path p
// only the first time that schema and those bytes are seen. It returns the
// index of a Work Item's body or of a Baseline's or an Estimate's declaration, else -1, as it does
// for a content past MaxValues, which it does not decode. What it decodes is decoded once, here, for the
// table in shapes and the checks below.
func (w *workItems) read(c *checker, p, schema, digest string, content []byte) int {
	if b, seen := w.digest[schema+" "+digest]; seen {
		return b
	}
	b := -1
	if w.values <= MaxValues { // no content past MaxValues is decoded
		if w.values += countValues(content); w.values > MaxValues {
			c.add(p+".content", "too-many-values", "content takes the bundle past %d JSON values", MaxValues)
		}
	}
	if w.values > MaxValues {
		return b
	}
	m := c.content(p, content)
	if w.contents != nil {
		w.contents[digest] = m
	}
	if fields := shapes[schema]; fields != nil && m != nil {
		w.refs = append(w.refs, c.members(m, p+".content", schema, fields)...)
	}
	switch schema {
	case "WorkItem/v1":
		b, w.bodies = len(w.bodies), append(w.bodies, c.body(p, m))
		c.inScope(p, m, w.top)
	case "Baseline/v1":
		kind, _ := m["baseline_kind"].(string)
		b, w.declared = len(w.declared), append(w.declared, declaration{kind: kind, names: declaredKeys(m)})
	case "Estimate/v1":
		b, w.declared = len(w.declared), append(w.declared, declaration{names: estimated(m)})
		c.ranges(p+".content.", m, "active_minutes", "review_minutes", "setup_minutes", "tokens")
	case "EstimateCorrection/v1":
		b, w.declared = len(w.declared), append(w.declared, declaration{past: c.corrects(p, m)})
	case "ReviewPackage/v1":
		c.asks(p, m)
		if m["proposed_release"] == "EXECUTION" {
			w.packages = append(w.packages, limited(p, m))
		}
	case "PlanningGraph/v1":
		c.planning(p, m)
	case "ExecutionEnvelope/v1":
		c.envelope(p, m)
		b, w.declared = len(w.declared), append(w.declared, declaration{holds: holds(m)})
	case "QualityEvaluation/v1":
		w.refs = append(w.refs, c.evaluation(p, m, w.trusted)...)
		c.undeclared("profile", m["profile"], p+".content.profile", w.top.profiles)
	}
	w.digest[schema+" "+digest] = b
	return b
}

// body reads kind, dependencies, outcomes, execution_envelope and consumers from
// the artifact content at path p (reported as p.content), and whether an ENABLER
// has a justification. consumers must be Work Item IDs on every kind, but only an
// ENABLER's are resolved. A Work Item names exactly one ExecutionEnvelope/v1
// artifact by ID.
func (c *checker) body(p string, m map[string]any) body {
	b, cp := body{path: p}, p+".content"
	if m == nil {
		return b
	}
	for _, key := range []string{"kind", "dependencies"} {
		if _, present := m[key]; !present {
			c.add(cp+"."+key, "missing-field", "required field is absent")
		}
	}
	for k, d := range c.list(m, cp, "dependencies") {
		dp := fmt.Sprintf("%s.dependencies[%d]", cp, k)
		o, isObject := d.(map[string]any)
		if !isObject {
			c.add(dp, "invalid-type", "want object")
			continue
		}
		c.members(o, dp, "WorkItem/v1", dependencyFields)
		if _, present := o["work_item"]; !present { // its condition is checked once it names one
			c.add(dp+".work_item", "missing-field", "required field is absent")
			continue
		}
		b.deps = append(b.deps, edge{"dependencies", k, c.idValue(o["work_item"], dp+".work_item", "wi")})
		c.text(o, dp, "condition", "missing-condition", "dependency states no condition")
	}
	outcomes := c.list(m, cp, "outcomes")
	if len(outcomes) == 0 {
		c.add(cp+".outcomes", "orphan-work-item", "Work Item names no outcome traced to a baseline obligation")
	}
	for k, o := range outcomes {
		op := fmt.Sprintf("%s.outcomes[%d]", cp, k)
		om, isObject := o.(map[string]any)
		if !isObject {
			c.add(op, "invalid-type", "want object")
			continue
		}
		c.members(om, op, "WorkItem/v1", outcomeFields)
		if _, present := om["baseline"]; !present { // its obligation is checked once it names one
			c.add(op+".baseline", "orphan-outcome", "outcome names no baseline obligation")
			continue
		}
		b.artifacts = append(b.artifacts, edge{"outcomes", k, c.idValue(om["baseline"], op+".baseline", "bsl")})
		if obligation, _ := om["obligation"].(string); obligation != "" {
			b.claims = append(b.claims, claim{b.artifacts[len(b.artifacts)-1], obligation})
		}
		c.text(om, op, "obligation", "orphan-outcome", "outcome names no baseline obligation")
	}
	if _, present := m["execution_envelope"]; !present {
		c.add(cp+".execution_envelope", "unbound-work-item", "Work Item names no ExecutionEnvelope/v1 artifact")
	} else {
		b.envelope = c.idValue(m["execution_envelope"], cp+".execution_envelope", "xen")
		b.artifacts, b.known = append(b.artifacts, edge{"execution_envelope", 0, b.envelope}), b.envelope != ""
	}
	if b.estimate = typed(m["estimate"], "est"); b.estimate != "" {
		b.artifacts = append(b.artifacts, edge{"estimate", 0, b.estimate})
	}
	targets, _ := m["validation_targets"].([]any)
	for k, v := range targets {
		if id := typed(v, "vt"); id != "" {
			b.artifacts = append(b.artifacts, edge{"validation_targets", k, id})
		}
	}
	c.sized(&b, m)
	b.slice = m["kind"] == "SLICE"
	users := c.list(m, cp, "consumers")
	for k, u := range users {
		if id := c.idValue(u, fmt.Sprintf("%s.consumers[%d]", cp, k), "wi"); m["kind"] == "ENABLER" {
			b.users = append(b.users, edge{"consumers", k, id})
		}
	}
	switch kind, present := m["kind"]; {
	case kind == "ENABLER":
		if len(users) == 0 {
			c.add(cp+".consumers", "unnamed-consumer", "ENABLER names no consuming Work Item")
		}
		if _, present := m["justification"]; !present {
			c.add(cp+".justification", "missing-field", "required field is absent")
		}
	case present && kind != "SLICE":
		c.add(cp+".kind", "invalid-kind", `want "SLICE" or "ENABLER", got %s`, Quote(kind))
	}
	return b
}

// asks rejects a ReviewPackage/v1 content m at p that proposes a phase release and
// carries no question, an option its question repeats, and a recommended or
// confirming option that the question does not offer. While an option has no valid
// name, any name may mean it, so none is reported as not offered.
func (c *checker) asks(p string, m map[string]any) {
	v, stated := m["question"]
	if phase, _ := m["proposed_release"].(string); !stated && slices.Contains(phases.of, phase) {
		c.add(p+".content.question", "missing-question", "a package that proposes a phase release carries no question to the owner")
	}
	o, _ := v.(map[string]any)
	options, known := o["options"].([]any)
	first := map[string]int{}
	for i, v := range options {
		option, _ := v.(map[string]any)
		name, _ := option["option"].(string)
		if j, seen := first[name]; name == "" {
			known = false
		} else if seen {
			c.add(fmt.Sprintf("%s.content.question.options[%d].option", p, i), "duplicate-option", "option %s is already offered at options[%d]", Quote(name), j)
		} else {
			first[name] = i
		}
	}
	recommendation, _ := o["recommendation"].(map[string]any)
	for path, v := range map[string]any{"recommendation.option": recommendation["option"], "confirms": o["confirms"]} {
		name, _ := v.(string)
		if _, found := first[name]; known && name != "" && !found {
			c.add(p+".content.question."+path, "unresolved-option", "the question offers no option %s", Quote(name))
		}
	}
}

// graph rejects a dependency or consumer naming no Work Item in the bundle, a
// consumer naming a Work Item whose content is read but is not a SLICE, and an
// outcome, execution_envelope, estimate, planned Work Item or validation target
// naming no entry of its schema, and an ExecutionEnvelope/v1 artifact named by
// several Work Item entries or by none;
// cycles then names one cycle in every cyclic component of the dependencies (C1
// "acyclic dependencies"). A body is a node every entry naming it depends on,
// so shared bytes' edges are held once. Time and memory are linear in the Work
// Items, bodies and body edges; nothing recurses.
func (c *checker) graph(w workItems) {
	items := w.items
	index := map[string]int{}
	for i, it := range items {
		if _, seen := index[it.id]; it.id != "" && !seen {
			index[it.id] = i
		}
	}
	for _, body := range w.bodies {
		for m, e := range slices.Concat(body.deps, body.users) {
			j, found := index[e.id]
			if e.id != "" && !found {
				c.add(e.path(body.path), "unresolved-work-item", "no Work Item in this bundle has ID %s", Quote(e.id))
			} else if found && m >= len(body.deps) && items[j].body >= 0 && !w.bodies[items[j].body].slice {
				c.add(e.path(body.path), "non-slice-consumer", "consumer %s is not a SLICE Work Item", Quote(e.id))
			}
		}
		for _, e := range body.artifacts {
			if r := resolves[e.list]; e.id != "" && !w.schemaIDs[r[0]+" "+e.id] {
				c.add(e.path(body.path), r[1], "no %s artifact in this bundle has ID %s", r[0], Quote(e.id))
			}
		}
	}
	c.obligations(w)
	c.estimates(w)
	// One envelope binds one Work Item. An entry repeating an earlier Work Item ID
	// is not counted. A binding that names no resolved envelope is unknown: it may
	// have meant any envelope, so while one exists no envelope is reported unnamed.
	named, unknown, counted := map[string]int{}, w.unknown, make([]bool, len(items))
	for i, it := range items {
		if it.body < 0 || !w.bodies[it.body].known {
			unknown = true // unreadable, not an object, or no valid execution_envelope
		} else if e := w.bodies[it.body].envelope; e != "" && !w.schemaIDs["ExecutionEnvelope/v1 "+e] {
			unknown = true // unresolved
		} else {
			first, seen := index[it.id]
			if counted[i] = !seen || first == i; counted[i] {
				named[e]++
			} else if _, found := named[e]; !found {
				named[e] = 0
			}
		}
	}
	for i, it := range items {
		if counted[i] && named[w.bodies[it.body].envelope] > 1 {
			e := w.bodies[it.body].envelope
			c.add(it.path+".content.execution_envelope", "shared-envelope", "ExecutionEnvelope/v1 artifact %s is named by %d Work Items", Quote(e), named[e])
		}
	}
	for _, e := range w.envelopes {
		if _, found := named[e.id]; !found && !unknown {
			c.add(e.path+".id", "orphan-envelope", "no Work Item in this bundle names this ExecutionEnvelope/v1 artifact")
		}
	}
	c.cycles(w, index)
}

// obligations rejects an outcome naming an obligation that the first Baseline/v1
// entry of the ID it names does not declare; graph reports an ID with no entry.
// Time and memory are linear in the Baseline entries and the claims.
func (c *checker) obligations(w workItems) {
	declared := w.firsts(w.baselines)
	for _, body := range w.bodies {
		for _, o := range body.claims {
			if keys := declared[o.id].names; keys != nil && !keys[o.obligation] {
				c.add(fmt.Sprintf("%s.content.outcomes[%d].obligation", body.path, o.k), "unresolved-obligation", "Baseline/v1 artifact %s declares no obligation %s", Quote(o.id), Quote(o.obligation))
			}
		}
	}
}

// cycles names one cycle in every cyclic component of the dependency graph, so
// one run shows every cycle a producer must break independently.
//
// Node i < n is Work Item entry i and node n+b is body b: an entry depends on
// its body, and a body on the first entry declaring each ID its dependencies
// name. Entries sharing bytes share their body's edges, so nodes and edges stay
// linear in the entries, bodies and body dependencies. Every path alternates
// entry and body nodes, so no node reaches itself in one step: a strongly
// connected component holds a cycle exactly when it holds more than one node,
// and every such component holds an entry.
//
// The components are Tarjan's, found iteratively: frames carries the traversal's
// own stack of nodes and of the dependency each has reached, num the order a
// node was first reached in, low the earliest num reachable from it, and comp
// the component it was assigned. A node is on stack exactly while it is reached
// and unassigned, so no separate flag is kept. Every node and edge is traversed
// once, and the walk that names each cycle stays inside one component, so the
// components partition its steps.
func (c *checker) cycles(w workItems, index map[string]int) {
	items, n := w.items, len(w.items)
	nodes := n + len(w.bodies)
	// next is the first successor of node v at or after cursor k, with the cursor
	// it was found at, or -1 when v has none left.
	next := func(v, k int) (int, int) {
		if v < n {
			if k == 0 && items[v].body >= 0 {
				return n + items[v].body, 0
			}
			return -1, k
		}
		for deps := w.bodies[v-n].deps; k < len(deps); k++ {
			if j, found := index[deps[k].id]; found {
				return j, k
			}
		}
		return -1, k
	}
	type frame struct{ v, k int }
	num, low, comp := make([]int, nodes), make([]int, nodes), make([]int, nodes)
	reached, components, stack, frames, starts := 0, 0, []int{}, []frame{}, []int{}
	for s := range nodes {
		if num[s] > 0 {
			continue
		}
		reached++
		num[s], low[s] = reached, reached
		stack, frames = append(stack, s), append(frames, frame{s, 0})
		for len(frames) > 0 {
			f := len(frames) - 1
			v := frames[f].v
			if t, at := next(v, frames[f].k); t < 0 {
				if frames = frames[:f]; f > 0 { // v is done: its low reaches its parent
					low[frames[f-1].v] = min(low[frames[f-1].v], low[v])
				}
				if low[v] != num[v] {
					continue
				}
				// v roots a component: pop it, and keep the least entry of a component
				// of more than one node to walk a cycle from.
				components++
				least, size := -1, 0
				for u := -1; u != v; {
					u = stack[len(stack)-1]
					stack, comp[u], size = stack[:len(stack)-1], components, size+1
					if u < n && (least < 0 || u < least) {
						least = u
					}
				}
				if size > 1 {
					starts = append(starts, least)
				}
			} else if frames[f].k = at + 1; num[t] == 0 {
				reached++
				num[t], low[t] = reached, reached
				stack, frames = append(stack, t), append(frames, frame{t, 0})
			} else if comp[t] == 0 { // t is on stack, so it reaches v
				low[v] = min(low[v], num[t])
			}
		}
	}
	// Every entry of a cyclic component has a dependency inside it, so a walk
	// along the first one never stops short and, the component being finite,
	// closes on an entry it already walked. Each component is walked once and
	// holds the entries it walks, so the walks cost one step per entry at most.
	walked, pos, via, walk := make([]int, n), make([]int, n), make([]edge, n), []int{}
	for _, s := range starts {
		cur, id := s, comp[s]
		for walk = walk[:0]; walked[cur] != id; {
			walked[cur], pos[cur] = id, len(walk)
			walk = append(walk, cur)
			for _, e := range w.bodies[items[cur].body].deps {
				if j, found := index[e.id]; found && comp[j] == id {
					via[cur], cur = e, j
					break
				}
			}
		}
		cycle := walk[pos[cur]:]
		names := make([]string, 0, len(cycle)+1)
		for _, i := range cycle {
			names = append(names, Quote(items[i].id))
		}
		last := cycle[len(cycle)-1]
		c.add(via[last].path(items[last].path), "dependency-cycle", "Work Items depend in a cycle: %s", strings.Join(append(names, names[0]), " -> "))
	}
}
