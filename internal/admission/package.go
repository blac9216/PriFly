package admission

import (
	"encoding/json"
	"slices"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

// packages names each package's record, and lists the packages that Factory doesn't hold.
func (p *plan) packages(imported bundle.File) (fresh []bundle.File) {
	for _, f := range p.of("ReviewPackage/v1") {
		if held := p.place(f, "review_package"); held == nil {
			fresh = append(fresh, f)
		} else if f.ID == imported.ID && !same(held["bundle"], source(p.b.ID, p.b.Revision, p.b.Digest)) {
			p.add(f.ID, "unsaved-record", "Factory holds this package from another bundle, and can't add to it yet")
		}
	}
	return fresh
}

// pack saves a package with the exact bytes of files, and says which of them have no record, beside what else is left out.
func (p *plan) pack(f bundle.File, files []bundle.File, left []any) {
	held, without := []any{}, slices.Clone(left)
	for _, one := range files {
		file := object{"source": source(one.ID, one.Revision, one.Digest), "schema": one.Type, "artifact": p.body(one.Raw, "application/json")}
		if r, ok := p.refs[one.ID]; ok {
			file["record"] = exact(r)
		} else {
			without = append(without, unsaved[typeOf(one)])
		}
		held = append(held, file)
	}
	p.save("review_package", p.refs[f.ID].ID, object{"source": source(f.ID, f.Revision, f.Digest), "bundle": source(p.b.ID, p.b.Revision, p.b.Digest), "proposed_release": f.Content["proposed_release"],
		"files": held, "unsaved": each(without, itself), "evaluations": []any{}, "unknown_producer": "Factory can't save evaluations yet"})
}

// write is what p saves, with an event for the imported package and for each other record that needs one.
func (p *plan) write(imported store.Ref) store.Write {
	w := store.Write{Records: p.records, Names: p.names, Bodies: p.bodies, Events: []store.Event{{ID: newID("evt"), Type: "plan.imported", TypeVersion: 1, Subject: imported}}}
	for _, rec := range p.records {
		n, _ := rec["revision"].(json.Number).Int64()
		if r := (store.Ref{Kind: text(rec["kind"]), ID: text(rec["id"]), Revision: n}); r != imported && store.NeedsEvent(r.Kind) {
			w.Events = append(w.Events, store.Event{ID: newID("evt"), Type: "plan.record_saved", TypeVersion: 1, Subject: r})
		}
	}
	return w
}
