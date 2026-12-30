package admission

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

// packages saves the packages that Factory doesn't hold: the imported one with every file of the bundle, and an
// earlier one with its own file. Each revision of a package's file is a record of its own.
func (p *plan) packages(imported bundle.File) {
	var fresh []bundle.File
	for _, f := range p.of("ReviewPackage/v1") {
		n, _ := p.newest(name("file", f.ID), f.Revision)
		held := n.ID != ""
		if !held {
			n.Digest, n.ID = f.Digest, newID("pkg")
			p.names, fresh = append(p.names, n), append(fresh, f)
		}
		rec, revision := p.stored(n.ID)
		p.refs[f.ID] = store.Ref{Kind: "review_package", ID: n.ID, Revision: max(revision, 1)}
		if n.Digest != f.Digest {
			p.add(f.ID, "changed-file", "Factory holds other bytes under this ID and revision")
		} else if held && f.ID == imported.ID && !same(rec["bundle"], source(p.b.ID, p.b.Revision, p.b.Digest)) {
			p.add(f.ID, "unsaved-record", "Factory holds this package from another bundle, and can't add to it yet")
		}
	}
	for _, f := range fresh {
		if f.ID == imported.ID {
			p.pack(f, p.b.Files)
		} else {
			p.pack(f, []bundle.File{f})
		}
	}
}

// pack saves a package with the exact bytes of files, and says which of them have no record.
func (p *plan) pack(f bundle.File, files []bundle.File) {
	held, without := []any{}, []any{}
	for _, one := range files {
		file := object{"source": source(one.ID, one.Revision, one.Digest), "schema": one.Type, "artifact": object{"digest": one.Digest, "size": json.Number(fmt.Sprint(len(one.Raw))),
			"media_type": "application/json", "location": "sqlite:artifact_blob/" + one.Digest, "access": "Factory", "requirement": "REQUIRED", "retention": "for as long as the plan's records"}}
		if r, ok := p.refs[one.ID]; ok {
			file["record"] = exact(r)
		} else if words := any(unsaved[typeOf(one)]); !slices.Contains(without, words) {
			without = append(without, words)
		}
		held, p.bodies = append(held, file), append(p.bodies, one.Raw)
	}
	p.save("review_package", p.refs[f.ID].ID, object{"source": source(f.ID, f.Revision, f.Digest), "bundle": source(p.b.ID, p.b.Revision, p.b.Digest), "proposed_release": f.Content["proposed_release"],
		"files": held, "unsaved": without, "evaluations": []any{}, "unknown_producer": "Factory can't save evaluations yet"})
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
