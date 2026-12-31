package admission

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

// partsUnsaved are the parts of a Work Item that its record has no field for.
var partsUnsaved = map[string]string{"initiative": "an initiative", "epic": "an epic", "capabilities": "the routes proposed for a Work Item", "projection": "a provider projection"}

func (p *plan) envelope(f bundle.File) {
	p.place(f, "execution_envelope", f.ID)
	revision, _ := p.save("execution_envelope", f.ID, maps.Clone(f.Content))
	p.refs[f.ID] = store.Ref{Kind: "execution_envelope", ID: f.ID, Revision: revision}
}

// items saves the Work Items under their delivery baseline. Nothing here makes one eligible to start. One that has gone on from
// PROPOSED stays as it is, under the baseline that it was released under, and a plan that says something else of it is refused.
func (p *plan) items(items []bundle.File, baseline string) {
	held := map[string]object{}
	for _, f := range items {
		p.place(f, "work_item", f.ID)
		held[f.ID], _ = p.stored(f.ID)
	}
	for _, do := range []func(bundle.File, string, object, bool){p.item, p.dependencies} {
		for _, f := range items {
			old, before := held[f.ID], len(p.records)
			begun := old != nil && old["state"] != "PROPOSED"
			if do(f, baseline, old, begun); begun && len(p.records) > before {
				p.add(f.ID, "not-proposed", "it is %s, and Factory holds something else of it", text(old["state"]))
			}
		}
	}
}

func (p *plan) item(f bundle.File, baseline string, held object, begun bool) {
	c := f.Content
	if c["to_divide"] != nil {
		p.add(f.ID+".to_divide", "to-divide", "Factory can't hold such an item back yet")
	}
	owner, repo, _ := strings.Cut(text(c["repository"]), "/")
	repository, err := p.v.Repository(p.ctx, p.b.Project, owner, repo)
	if p.err = cmp.Or(p.err, err); repository == "" {
		p.add(f.ID+".repository", "unknown-repository", "the project has no repository %s", bundle.Quote(c["repository"]))
	}
	for _, part := range slices.Sorted(maps.Keys(partsUnsaved)) {
		if list, isList := c[part].([]any); !isList || len(list) > 0 {
			p.left = append(p.left, partsUnsaved[part])
		}
	}
	outcomes, methods, evidence, required := []any{}, []any{}, []any{}, c["requirements"].([]any)
	for i, one := range c["outcomes"].([]any) {
		o, key := one.(object), fmt.Sprintf("O%d", i+1)
		outcomes = append(outcomes, object{"key": key, "statement": o["statement"]})
		methods = append(methods, object{"outcomes": []any{key}, "method": o["verification"]})
		evidence = append(evidence, object{"key": key, "method": o["verification"], "evidence": o["evidence"]})
		if o["baseline"] == baseline {
			required = append(required, o["obligation"])
		} else {
			p.left = append(p.left, "an obligation that a Work Item meets of another baseline than the delivery baseline")
		}
	}
	change, plan := p.id("ien", f.ID), p.id("vpl", f.ID)
	revision, _ := p.save("implementation_envelope", change, object{"repository": named("repository", repository), "base": c["base"], "target": c["target"],
		"paths": c["implementation_envelope"], "design": c["design"]})
	p.save("verification_plan", plan, object{"work_item": named("work_item", f.ID), "outcomes": evidence, "evaluations": c["evaluations"], "probes": c["probes"], "validation_basis": c["validation_basis"]})
	lane := []string{repository, f.ID} // an item that collides with nothing has a lane of its own
	if keys := c["collision_keys"].([]any); len(keys) > 0 {
		lane = lane[:1]
		for _, key := range keys {
			lane = append(lane, text(key))
		}
		slices.Sort(lane[1:])
		lane = slices.Compact(lane)
	}
	item := func(id any) any {
		if held, _ := p.stored(text(id)); held == nil && p.refs[text(id)].ID == "" {
			p.add(f.ID, "unknown-record", "neither this bundle nor Factory has the Work Item %s", bundle.Quote(id))
		}
		return named("work_item", text(id))
	}
	rec := object{"repository": named("repository", repository), "delivery_baseline": exact(p.refs[baseline]), "work_kind": c["kind"], "goal": c["goal"],
		"required_outcomes": outcomes, "verification": methods, "constraints": each(c["constraints"], p.constraint), "requirements": each(required, p.requirement),
		"justification": c["justification"], "predicted_footprint": each(c["predicted_footprint"], itself), "lane": named("lane", p.id("lan", lane...)),
		"implementation_envelope": exact(store.Ref{Kind: "implementation_envelope", ID: change, Revision: revision}), "execution_envelope": exact(p.refs[text(c["execution_envelope"])]),
		"predicted_size": sized(c["predicted_size"], item), "validation_targets": each(c["validation_targets"], func(id any) any { return named("validation_target", text(id)) })}
	rec["divided_from"], rec["enables"] = nil, nil
	if from := text(c["divided_from"]); from != "" { // may never have been in this Factory
		rec["divided_from"] = named("work_item", from)
	}
	if c["consumers"] != nil {
		rec["enables"] = each(c["consumers"], item)
	}
	says := slices.Collect(maps.Keys(rec))
	rec["state"] = "PROPOSED"
	if begun {
		rec["delivery_baseline"] = held["delivery_baseline"]
	}
	revision, _ = p.save("work_item", f.ID, rec, says...)
	p.refs[f.ID] = store.Ref{Kind: "work_item", ID: f.ID, Revision: revision}
}

// sized is a predicted size as a record holds it: a planned item by its reference, and nothing twice.
func sized(v any, item func(any) any) any {
	size, ok := v.(object)
	if !ok {
		return nil
	}
	size = maps.Clone(size)
	if basis, ok := size["basis"].(object); ok {
		basis = maps.Clone(basis)
		if basis["code"] != nil {
			basis["code"] = each(basis["code"], itself)
		}
		if basis["planned"] != nil {
			basis["planned"] = each(basis["planned"], item)
		}
		size["basis"] = basis
	}
	return size
}

// dependencies saves what the Work Item waits for. A condition that can never be met is refused, because the owner would release
// work that never starts.
func (p *plan) dependencies(f bundle.File, _ string, _ object, begun bool) {
	before, err := p.v.Prerequisites(p.ctx, f.ID)
	p.err = cmp.Or(p.err, err)
	now, says := map[string]bool{}, []string{"condition", "prerequisite"}
	if begun { // what it waits for may have a newer revision
		says = says[:1]
	}
	for i, one := range f.Content["dependencies"].([]any) {
		d := one.(object)
		id, path := text(d["work_item"]), fmt.Sprintf("%s.dependencies[%d]", f.ID, i)
		if now[id] {
			p.add(path, "repeated-dependency", "it waits for %s twice, and one dependency can hold several conditions, joined by %q", id, "; ")
		}
		now[id] = true
		at := slices.IndexFunc(p.b.Files, func(f bundle.File) bool { return f.ID == id })
		for _, condition := range strings.Split(text(d["condition"]), "; ") {
			if condition != "PR integrated" && (condition != "target validated" || len(p.b.Files[at].Content["validation_targets"].([]any)) == 0) {
				p.add(path, "unknown-condition", "%s can never be met: want %q, or %q of an item with a target", bundle.Quote(condition), "PR integrated", "target validated")
			}
		}
		p.save("work_item_dependency", p.id("dep", f.ID, id), object{"work_item": named("work_item", f.ID), "prerequisite": exact(p.refs[id]), "condition": d["condition"]}, says...)
	}
	for _, id := range before {
		if !now[id] {
			p.add(f.ID+".dependencies", "dropped-dependency", "Factory holds a dependency on %s, and can't take one back yet", id)
		}
	}
}
