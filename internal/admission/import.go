package admission

import (
	"slices"

	"github.com/blac9216/PriFly/internal/bundle"
)

// brought lists the packages that b brings: those that none of its baselines came from.
func brought(b bundle.Bundle) (out []bundle.File) {
	before := map[string]bool{}
	for _, f := range b.Files {
		if from, ok := f.Content["source_package"].(object); ok {
			before[text(from["id"])] = true
		}
	}
	for _, f := range b.Files {
		if f.Type == "ReviewPackage/v1" && !before[f.ID] {
			out = append(out, f)
		}
	}
	return out
}

// run makes the bundle's records.
func (p *plan) run() {
	if rec, _ := p.stored(p.b.Project); rec == nil && p.err == nil {
		p.add("$.scope.project", "unknown-project", "Factory has no project %s", bundle.Quote(p.b.Project))
	}
	if packages := brought(p.b); len(packages) != 1 {
		p.add("$.artifacts", "want-one-package", "an import brings exactly one package that no baseline came from, got %d", len(packages))
	}
	if len(p.found) > 0 || p.err != nil {
		return
	}
	for _, f := range p.b.Files {
		if slices.Contains(later, f.Type) {
			p.add(f.ID, "unsaved-record", "Factory can't save a file of the type %s yet", f.Type)
		}
	}
	if graphs := p.of("PlanningGraph/v1"); len(graphs) != 1 {
		p.add("$.artifacts", "want-one-graph", "a plan is saved with exactly one planning graph, got %d", len(graphs))
	} else {
		p.record(graphs[0])
	}
}
