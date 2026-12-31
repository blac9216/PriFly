package admission

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

// unsaved are the files that Factory keeps in their package and has no record for.
var unsaved = map[string]string{"Baseline/v1 PRODUCT": "a product baseline", "Estimate/v1": "an estimate", "EstimateCorrection/v1": "an estimate correction"}

// kept are the files that become records, or part of their package's. A plan with any other is refused, and none is dropped in silence.
var kept = []string{"PlanningGraph/v1", "ReviewPackage/v1", "PhaseRelease/v1", "Baseline/v1 DESIGN", "Baseline/v1 DELIVERY", "ValidationTarget/v1", "QualityEvaluation/v1", "WorkItem/v1", "ExecutionEnvelope/v1"}

// sizeLimit names the threshold that a change of code may not pass.
const sizeLimit = "change size limit"

func typeOf(f bundle.File) string {
	return strings.TrimSpace(f.Type + " " + text(f.Content["baseline_kind"]))
}

// of lists the bundle's files of a type, or of one kind of baseline, in the manifest's order.
func (p *plan) of(kind string) (out []bundle.File) {
	for _, f := range p.b.Files {
		if f.Type == kind || typeOf(f) == kind {
			out = append(out, f)
		}
	}
	return out
}

// record saves the Planning Record that the graph is a revision of, and names it. The graph's content stays as it is: files with
// the same bytes share it.
func (p *plan) record(graph bundle.File) store.Ref {
	rec, of := maps.Clone(graph.Content), graph.Content["planning_record"].(object)
	delete(rec, "planning_record")
	id := text(of["id"])
	revision, err := of["revision"].(json.Number).Int64()
	if err != nil {
		p.add(graph.ID, "revision-too-large", "Factory can't save revision %s of a Planning Record", bundle.Quote(of["revision"]))
		return store.Ref{}
	}
	file, newest := p.newest(name("file", graph.ID), graph.Revision)
	before, _ := p.newest(file.Name, newest)
	n, last := p.newest(name("planning_record", id), revision)
	current, saved := p.save("planning_record", id, rec)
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
	return store.Ref{Kind: "planning_record", ID: id, Revision: current}
}

// say keeps what the plan says under a key. Two statements under one key can't both be meant by it.
func (p *plan) say(path string, about object) {
	key := text(about["key"])
	if said := p.about[key]; said == nil {
		p.about[key] = about
	} else if said["statement"] != about["statement"] {
		p.add(path, "ambiguous-key", "the plan has two statements under the key %s", bundle.Quote(key))
	}
}

// release saves a release that was made elsewhere. It is history: nothing reads it as the owner's confirmation.
func (p *plan) release(f bundle.File) {
	if p.place(f, "phase_release", "") != nil {
		return
	}
	c, by := f.Content, f.Content["confirmation"].(object)
	if !same(c["planning_record"], p.graph.Content["planning_record"]) {
		p.add(f.ID, "unknown-record", "it releases a Planning Record, or a revision of one, that isn't the graph's")
	}
	p.save("phase_release", p.refs[f.ID].ID, object{"source": source(f.ID, f.Revision, f.Digest), "package": p.refer(f.ID+".package", "review_package", c["package"]),
		"planning_record": exact(p.refs[p.graph.ID]), "phase": c["authorized_phase"], "scope": c["scope"], "budget": c["budget"], "limitations": c["limitations"],
		"baselines": each(c["baselines"], cited), "confirmation": object{"by": by["confirmed_by"], "at": by["confirmed_at"], "locator": by["locator"]},
		"valid_until": c["valid_until"], "supersedes": cited(c["supersedes"])})
}

func (p *plan) design(f bundle.File) {
	p.place(f, "design_baseline", "")
	rec := maps.Clone(f.Content)
	delete(rec, "baseline_kind")
	rec["source"] = source(f.ID, f.Revision, f.Digest)
	for _, name := range []string{"members", "evidence"} {
		rec[name] = each(rec[name], cited)
	}
	for _, name := range []string{"source_package", "phase_release", "predecessor"} {
		rec[name] = cited(rec[name])
	}
	p.save("design_baseline", p.refs[f.ID].ID, rec)
}

// target saves a Validation Target as pending. What was validated since stays so, unless the target changed.
func (p *plan) target(f bundle.File) {
	c := f.Content
	if len(c["blockers"].([]any)) > 0 {
		p.add(f.ID+".blockers", "unsaved-record", "a blocker is a Finding, and Factory holds none for these words")
	}
	if len(c["version_set"].([]any)) > 0 {
		p.left = append(p.left, "the versions that a Validation Target was planned against")
	}
	p.place(f, "validation_target", f.ID)
	revision, _ := p.save("validation_target", f.ID, object{"state": "PENDING_VALIDATION", "capability": c["capability"], "intended_behavior": c["intended_behavior"],
		"requirements": each(c["requirements"], p.requirement), "scenarios": each(c["scenarios"], itself), "version_set": []any{}, "blockers": []any{},
		"configuration": p.body([]byte(text(c["configuration"])), "text/plain; charset=utf-8")}, "capability", "intended_behavior", "requirements", "scenarios", "configuration")
	p.refs[f.ID] = store.Ref{Kind: "validation_target", ID: f.ID, Revision: revision}
}

// delivery saves the delivery baseline. Its members are its obligations, as requirements, and the records of its
// files. A file that is no record is one of its artifacts, and so is its own.
func (p *plan) delivery(f, imported bundle.File, held object) {
	c, thresholds := f.Content, slices.Clone(f.Content["thresholds"].([]any))
	if limit, ok := imported.Content["change_size_limit"].(object); ok {
		thresholds = append(thresholds, object{"name": sizeLimit, "value": limit["net_lines"], "unit": "net lines"}, object{"name": sizeLimit, "value": limit["files"], "unit": "files"})
	}
	if thresholds = each(thresholds, itself); held != nil {
		if !same(held["thresholds"], thresholds) {
			p.left = append(p.left, "a change size limit that isn't the saved delivery baseline's")
		}
		return
	}
	for _, name := range []string{"evidence", "changes"} {
		if len(c[name].([]any)) > 0 {
			p.add(f.ID+"."+name, "unsaved-record", "it names %s, and Factory holds no such record yet", name)
		}
	}
	members, artifacts := []any{}, []any{p.body(f.Raw, "application/json")}
	for _, o := range c["obligations"].([]any) {
		members = append(members, p.requirement(o.(object)["key"]))
	}
	for _, m := range c["members"].([]any) {
		if r, raw := p.find(m.(object)); r.ID != "" {
			members = append(members, exact(r))
		} else if raw != nil {
			artifacts = append(artifacts, p.body(raw, "application/json"))
		} else {
			p.left = append(p.left, "a member of the delivery baseline that neither the bundle nor Factory holds")
		}
	}
	p.save("delivery_baseline", p.refs[f.ID].ID, object{"members": each(members, itself), "artifacts": each(artifacts, itself), "thresholds": thresholds, "scope": c["scope"],
		"source_package": p.refer(f.ID+".source_package", "review_package", c["source_package"]), "phase_release": p.refer(f.ID+".phase_release", "phase_release", c["phase_release"]),
		"policies": each(c["policies"], p.policy), "profiles": each(c["profiles"], p.profile), "constraints": each(c["constraints"], p.constraint),
		"evidence": []any{}, "change_requests": []any{}, "predecessor": p.refer(f.ID+".predecessor", "delivery_baseline", c["predecessor"])})
}
