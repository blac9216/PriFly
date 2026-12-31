package admission

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

// change is what the owner is shown of a changed plan before they release it.
type change struct {
	lines [][2]string
}

func (c *change) tell(name, format string, args ...any) {
	c.lines = append(c.lines, [2]string{name, fmt.Sprintf(format, args...)})
}

// term is one thing that a plan says.
type term struct {
	name string
	says any
}

// terms are what a package's plan says, beside its Work Items and targets. Which files say it, and the size limit of a change, don't
// count: begun work keeps its own limit.
func (p *plan) terms(pkg object) map[string]term {
	out := map[string]term{}
	add := func(kind, key string, says any) {
		out[kind+" "+key] = term{kind + " " + bundle.Quote(key), says}
	}
	refs := func(list any) {
		for _, one := range list.([]any) {
			if name, says := p.says(one.(object)); says != nil {
				out[text(at(one, "id"))] = term{name, says}
			}
		}
	}
	for _, one := range pkg["files"].([]any) {
		file := one.(object)
		ref, _ := file["record"].(object)
		rec, source := p.exactly(ref), text(at(file, "source", "id"))
		switch kind := ref["kind"]; {
		case kind == nil && file["schema"] == "Baseline/v1":
			b, err := p.v.Body(p.ctx, text(at(file, "artifact", "digest")))
			if rec, p.err = decoded(b); err != nil {
				p.err = err
			}
			add("product baseline", source, demands(rec))
		case kind == "planning_record":
			add("plan's", "need", rec["need"])
			add("plan's", "scope", rec["scope"])
			for _, one := range slices.Concat(rec["nodes"].([]any), rec["edges"].([]any), rec["concerns"].([]any)) {
				m := one.(object)
				add("statement", cmp.Or(text(m["key"]), text(m["concern"]), text(m["upstream"])+" to "+text(m["downstream"])+": "+text(m["relation"])), m)
			}
		case kind == "design_baseline":
			add("design baseline", source, demands(rec))
		case kind == "delivery_baseline":
			add("delivery baseline's", "scope", rec["scope"])
			refs(rec["members"])
			refs(rec["constraints"])
			refs(rec["policies"])
			refs(rec["profiles"])
			for _, one := range rec["thresholds"].([]any) {
				if t := one.(object); t["name"] != sizeLimit {
					add("threshold", text(t["name"])+" in "+text(t["unit"]), t["value"])
				}
			}
		}
	}
	return out
}

// demands is what a design or a product baseline says, without the packages and files that it came from.
func demands(rec object) any {
	return []any{rec["scope"], rec["obligations"], rec["profiles"], rec["policies"], rec["constraints"], rec["thresholds"]}
}

// exactly is the revision of a record that ref names, and nil for no ref.
func (p *plan) exactly(ref object) (rec object) {
	if ref == nil || p.err != nil {
		return object{}
	}
	n, _ := ref["revision"].(json.Number).Int64()
	b, err := p.v.Revision(p.ctx, store.Ref{Kind: text(ref["kind"]), ID: text(ref["id"]), Revision: n})
	if p.err = err; err == nil {
		rec, p.err = decoded(b)
	}
	return rec
}

func decoded(b []byte) (rec object, err error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return rec, d.Decode(&rec)
}

// says names the record of ref in its own words, with what it demands. That is nil for a kind that demands nothing by itself.
func (p *plan) says(ref object) (name string, says any) {
	switch ref["kind"] {
	case "requirement", "constraint", "policy":
		rec := p.exactly(ref)
		return text(ref["kind"]) + " " + bundle.Quote(rec["statement"]), []any{rec["statement"], rec["applicability"]}
	case "rubric_profile":
		return "checklist " + bundle.Quote(ref["id"]), ref["revision"]
	}
	return "", nil
}

// moved names what the later of two plans says otherwise, leaves out or adds. What is new counts too: nobody has shown yet that it
// leaves begun work alone (PF-CHG-03).
func moved(old, now map[string]term) map[string]string {
	out := map[string]string{}
	for key, t := range old {
		if other, still := now[key]; !still {
			out[key] = t.name + " is gone"
		} else if !same(t.says, other.says) {
			out[key] = t.name + " changed"
		}
	}
	for key, t := range now {
		if _, was := old[key]; !was {
			out[key] = t.name + " is new"
		}
	}
	return out
}

func words(m map[string]string) string {
	return strings.Join(slices.Sorted(maps.Values(m)), "; ")
}

// changes works out what a first release of g says otherwise than the Initiative's latest plan. Nothing is held for it yet, so work
// that was begun under the plan before goes on.
func (g *gate) changes(ctx context.Context, v *store.View, phase string) (*change, error) {
	out := &change{}
	all, err := Releases(ctx, v, g.b.Initiative)
	if err != nil || phase != execution || slices.ContainsFunc(all, func(r Release) bool { return r.Phase == execution && r.Package == g.rec["id"] }) {
		return out, err // only another budget
	}
	p := &plan{ctx: ctx, v: v, b: g.b}
	latest := slices.IndexFunc(all, func(r Release) bool { return r.Phase == execution })
	if latest < 0 {
		return out, nil
	}
	pkg, _ := p.stored(all[latest].Package)
	if p.err != nil {
		return nil, p.err
	}
	if m := moved(p.terms(pkg), p.terms(g.rec)); len(m) > 0 {
		out.tell("Changed", "%s", words(m))
	}
	return out, p.err
}
