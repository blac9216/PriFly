package admission

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/blac9216/PriFly/internal/store"
)

// term is one thing that a plan says. Its name is the plan's own word for it, whole and on one line.
type term struct {
	name string
	says any
}

// terms are what a package's plan says, beside its Work Items and targets. Which files say it, and the size limit of a change, don't
// count: begun work keeps its own limit. A plan may give two things one name, and then both stand under it.
func (p *plan) terms(pkg object) map[string][]term {
	out := map[string][]term{}
	add := func(kind, key string, says any) {
		out[kind+" "+key] = append(out[kind+" "+key], term{kind + " " + strconv.Quote(key), says})
	}
	refs := func(list any) {
		for _, one := range list.([]any) {
			if name, says := p.says(one.(object)); says != nil {
				out[text(at(one, "id"))] = []term{{name, says}}
			}
		}
	}
	files, _ := pkg["files"].([]any)
	for _, one := range files {
		file := one.(object)
		ref, _ := file["record"].(object)
		rec, source, product := p.exactly(ref), text(at(file, "source", "id")), ref == nil && file["schema"] == "Baseline/v1"
		if product {
			rec = p.read(p.v.Body(p.ctx, text(at(file, "artifact", "digest"))))
		}
		if p.err != nil {
			return nil // nothing may be compared with what can't be read
		}
		switch kind := ref["kind"]; {
		case product:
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

// demands is what a design or a product baseline says, without the packages and files that it came from, and without its list of changes.
func demands(rec object) any {
	return []any{rec["scope"], rec["obligations"], rec["profiles"], rec["policies"], rec["constraints"], rec["thresholds"]}
}

// exactly is the revision of a record that ref names, and nil for no ref.
func (p *plan) exactly(ref object) (rec object) {
	if ref == nil {
		return object{}
	}
	n, _ := ref["revision"].(json.Number).Int64()
	return p.read(p.v.Revision(p.ctx, store.Ref{Kind: text(ref["kind"]), ID: text(ref["id"]), Revision: n}))
}

// read decodes a record, unless it couldn't be had. The first error of all stays.
func (p *plan) read(b []byte, err error) (rec object) {
	if err == nil {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		err = d.Decode(&rec)
	}
	p.err = cmp.Or(p.err, err)
	return rec
}

// says names the record of ref in its own words, with what it demands. That is nil for a kind that demands nothing by itself.
func (p *plan) says(ref object) (name string, says any) {
	switch ref["kind"] {
	case "requirement", "constraint", "policy":
		rec := p.exactly(ref)
		return text(ref["kind"]) + " " + strconv.Quote(text(rec["statement"])), []any{rec["statement"], rec["applicability"]}
	case "rubric_profile":
		return "checklist " + strconv.Quote(text(ref["id"])), ref["revision"]
	}
	return "", nil
}

// moved names what the later of two plans says otherwise, leaves out or adds. What is new counts too: nobody has shown yet that it
// leaves begun work alone (PF-CHG-03). Of several things with one name, those that both plans have are put aside first.
func moved(old, now map[string][]term) (out []string) {
	all := map[string][]term{}
	maps.Copy(all, old)
	maps.Copy(all, now)
	for key := range all {
		was, is := without(old[key], now[key]), without(now[key], old[key])
		for i, t := range was {
			out = append(out, t.name+map[bool]string{true: " changed", false: " is gone"}[i < len(is)])
		}
		for _, t := range is[min(len(was), len(is)):] {
			out = append(out, t.name+" is new")
		}
	}
	slices.Sort(out)
	return out
}

// without is what is left of a if each one of b takes away one that says the same.
func without(a, b []term) (left []term) {
	b = slices.Clone(b)
	for _, t := range a {
		if i := slices.IndexFunc(b, func(o term) bool { return same(t.says, o.says) }); i >= 0 {
			b = slices.Delete(b, i, i+1)
		} else {
			left = append(left, t)
		}
	}
	return left
}

// changes names what a first release of g says otherwise than the Initiative's latest plan, for the owner to read before it. Nothing
// is held for it yet, so work that was begun under the plan before goes on.
func (g *gate) changes(ctx context.Context, v *store.View, phase string) (string, error) {
	all, err := Releases(ctx, v, g.b.Initiative)
	latest := slices.IndexFunc(all, func(r Release) bool { return r.Phase == execution })
	if err != nil || phase != execution || latest < 0 || slices.ContainsFunc(all, func(r Release) bool { return r.Phase == execution && r.Package == g.rec["id"] }) {
		return "", err // no plan before it, or only another budget
	}
	p := &plan{ctx: ctx, v: v, b: g.b}
	pkg, _ := p.stored(all[latest].Package)
	out := moved(p.terms(pkg), p.terms(g.rec))
	return strings.Join(out, "; "), p.err
}
