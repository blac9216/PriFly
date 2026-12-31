package admission

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

// packages names each package's record, and lists the packages that Factory doesn't hold. To one that it holds, the bundle's
// evaluations are added. If that is the imported one, nothing else is: any other file must be one that came with it.
func (p *plan) packages(imported bundle.File) (fresh []bundle.File, held bool) {
	for _, f := range p.of("ReviewPackage/v1") {
		rec := p.place(f, "review_package", "")
		if rec == nil {
			fresh = append(fresh, f)
			continue
		}
		for _, one := range p.b.Files {
			came := func(file any) bool { return same(file.(object)["source"], source(one.ID, one.Revision, one.Digest)) }
			if f.ID == imported.ID && one.Type != "QualityEvaluation/v1" && !slices.ContainsFunc(rec["files"].([]any), came) {
				p.add(one.ID, "changed-file", "Factory holds this package already, and it came without this file")
			}
		}
		held = held || f.ID == imported.ID
		p.judge(rec, f.ID == imported.ID)
		id := p.refs[f.ID].ID
		revision, _ := p.save("review_package", id, rec)
		p.refs[f.ID] = store.Ref{Kind: "review_package", ID: id, Revision: revision}
	}
	return fresh, held
}

// pack saves a package with the exact bytes of files, and says which of them have no record, beside what else is left out.
func (p *plan) pack(f bundle.File, files []bundle.File, left []any) {
	held, without := []any{}, slices.Clone(left)
	for _, one := range files {
		if one.Type == "QualityEvaluation/v1" {
			continue
		}
		file := object{"source": source(one.ID, one.Revision, one.Digest), "schema": one.Type, "artifact": p.body(one.Raw, "application/json")}
		if r, ok := p.refs[one.ID]; ok {
			file["record"] = exact(r)
		} else {
			without = append(without, unsaved[typeOf(one)])
		}
		held = append(held, file)
	}
	rec := object{"source": source(f.ID, f.Revision, f.Digest), "bundle": source(p.b.ID, p.b.Revision, p.b.Digest), "manifest": p.body(p.b.Raw, "application/json"),
		"proposed_release": f.Content["proposed_release"], "files": held, "unsaved": each(without, itself), "evaluations": []any{}}
	p.judge(rec, len(files) > 1)
	p.save("review_package", p.refs[f.ID].ID, rec)
}

// judge adds the bundle's evaluations to rec: all of them, or those of exactly this package. The producer is the one that
// every evaluation of exactly this package names. Else rec says why it isn't known.
func (p *plan) judge(rec object, all bool) {
	evaluations, names := slices.Clone(rec["evaluations"].([]any)), []any{}
	for _, one := range p.of("QualityEvaluation/v1") {
		e := object{"source": source(one.ID, one.Revision, one.Digest), "artifact": p.body(one.Raw, "application/json"),
			"subject": cited(one.Content["subject"]), "producer": one.Content["producer"], "reviewer": one.Content["reviewer"]}
		if all || same(e["subject"], rec["source"]) {
			evaluations = append(evaluations, e)
		}
	}
	rec["evaluations"] = each(evaluations, itself)
	for _, one := range evaluations {
		if e := one.(object); same(e["subject"], rec["source"]) && !slices.Contains(names, e["producer"]) {
			names = append(names, e["producer"])
		}
	}
	delete(rec, "producer")
	delete(rec, "unknown_producer")
	switch len(names) {
	case 0:
		rec["unknown_producer"] = "no evaluation is of exactly this package"
	case 1:
		rec["producer"] = names[0]
	default:
		rec["unknown_producer"] = fmt.Sprintf("its evaluations name different producers: %s and %s", bundle.Quote(names[0]), bundle.Quote(names[1]))
	}
}

// write is what p saves, with an event for the imported package and for each other record that needs one.
func (p *plan) write(imported store.Ref) store.Write {
	saved, _ := json.Marshal(p.records)
	bodies := slices.DeleteFunc(p.bodies, func(b []byte) bool { return !bytes.Contains(saved, fmt.Appendf(nil, "%x", sha256.Sum256(b))) }) // a record that stays as it was names none
	w := store.Write{Records: p.records, Names: p.names, Bodies: bodies, Events: []store.Event{{ID: newID("evt"), Type: "plan.imported", TypeVersion: 1, Subject: imported}}}
	for _, rec := range p.records {
		n, _ := rec["revision"].(json.Number).Int64()
		if r := (store.Ref{Kind: text(rec["kind"]), ID: text(rec["id"]), Revision: n}); r != imported && store.NeedsEvent(r.Kind) {
			w.Events = append(w.Events, store.Event{ID: newID("evt"), Type: "plan.record_saved", TypeVersion: 1, Subject: r})
		}
	}
	return w
}
