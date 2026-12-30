package admission

import (
	"encoding/json"
	"maps"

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

// record saves the Planning Record that the graph is a revision of. The graph's content stays as it is: files with
// the same bytes share it.
func (p *plan) record(graph bundle.File) {
	rec, of := maps.Clone(graph.Content), graph.Content["planning_record"].(object)
	delete(rec, "planning_record")
	id := text(of["id"])
	revision, err := of["revision"].(json.Number).Int64()
	if err != nil {
		p.add(graph.ID, "revision-too-large", "Factory can't save revision %s of a Planning Record", bundle.Quote(of["revision"]))
		return
	}
	file, newest := p.newest(name("file", graph.ID), graph.Revision)
	before, _ := p.newest(file.Name, newest)
	n, last := p.newest(name("planning_record", id), revision)
	saved := p.save("planning_record", id, rec)
	switch {
	case file.ID != "" && file.Digest != graph.Digest:
		p.add(graph.ID, "changed-file", "Factory holds other bytes under this ID and revision")
	case before.ID != "" && before.ID != id:
		p.add(graph.ID, "other-record", "an earlier revision of this file became %s, and every revision of a file is one record's", before.ID)
	case newest > graph.Revision || last > revision:
		p.add(graph.ID, "older-file", "Factory holds a later Planning Record")
	case saved && n.ID != "": // a release names the revision alone
		p.add(graph.ID, "changed-record", "Factory holds revision %d of this Planning Record with other content", revision)
	case !saved && n.ID == "": // unsaved, a later plan could give this revision other content
		p.add(graph.ID, "unchanged-record", "revision %d of this Planning Record says the same as the one that Factory holds", revision)
	case saved: // the names come with their record, and never without it: a wrong one can't be corrected
		p.names = append(p.names, store.Name{Name: file.Name, Revision: file.Revision, Digest: graph.Digest, ID: id}, store.Name{Name: n.Name, Revision: n.Revision, ID: id})
	}
}
