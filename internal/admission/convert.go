package admission

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

// later are the files that Factory has no records for yet. A plan with one is refused, and none is dropped in silence.
var later = []string{"Baseline/v1", "PhaseRelease/v1", "WorkItem/v1", "ExecutionEnvelope/v1", "ValidationTarget/v1", "QualityEvaluation/v1"}

// of lists the bundle's files of a type, in the manifest's order.
func (p *plan) of(kind string) (out []bundle.File) {
	for _, f := range p.b.Files {
		if f.Type == kind {
			out = append(out, f)
		}
	}
	return out
}

// convert makes the records of a plan that Factory does not hold yet.
func (p *plan) convert() {
	for _, f := range p.b.Files {
		if slices.Contains(later, f.Type) {
			p.add(f.ID, "unsaved-record", "Factory can't save a file of the type %s yet", f.Type)
		}
	}
	graphs := p.of("PlanningGraph/v1")
	if len(graphs) != 1 {
		p.add("$.artifacts", "want-one-graph", "a plan is saved with exactly one planning graph, got %d", len(graphs))
		return
	}
	p.record(graphs[0])
}

// record saves the Planning Record that the graph is a revision of. The graph's content stays as it is: files with
// the same bytes share it.
func (p *plan) record(graph bundle.File) {
	g := graph.Content
	rec := maps.Clone(g)
	delete(rec, "planning_record")
	id := text(g["planning_record"].(object)["id"])
	revision, err := g["planning_record"].(object)["revision"].(json.Number).Int64()
	if err != nil {
		p.add(graph.ID, "revision-too-large", "Factory can't save revision %s of a Planning Record", bundle.Quote(g["planning_record"].(object)["revision"]))
		return
	}
	file, newest := p.newest(name("file", graph.ID), graph.Revision)
	n, last := p.newest(name("planning_record", id), revision)
	saved := p.save("planning_record", id, rec)
	switch {
	case file.ID != "" && file.Digest != graph.Digest:
		p.add(graph.ID, "changed-file", "Factory holds other bytes under this ID and revision")
	case newest > graph.Revision || last > revision || saved && file.ID != "":
		p.add(graph.ID, "older-file", "Factory holds a later Planning Record")
	case saved: // the names come with their record, and never without it: a wrong one can't be corrected
		p.names = append(p.names, store.Name{Name: file.Name, Revision: file.Revision, Digest: graph.Digest, ID: id})
		if n.ID == "" {
			p.names = append(p.names, store.Name{Name: n.Name, Revision: n.Revision, ID: id})
		}
	}
}
