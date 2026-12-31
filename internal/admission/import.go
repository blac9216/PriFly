package admission

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// ImportType is the import's command type. It relies on what earlier imports saved, so it finds them published. A release does too.
const ImportType = "plan.import"

// Types are the command types of this package.
func Types() map[string]publication.Type {
	needs := []string{ImportType, AskType, ConfirmType}
	return map[string]publication.Type{ImportType: {Needs: []string{ImportType}}, AskType: {Needs: needs}, ConfirmType: {Needs: append(needs, attention.RaiseType, attention.CloseType)}}
}

// Importer saves plans.
type Importer struct {
	Lane      *publication.Lane
	Published *query.Snapshot // of what the lane published
	Trusted   bundle.Profile  // who may have produced and reviewed what an evaluation is of
}

// Answer is the answer to an import.
type Answer struct {
	publication.Answer
	Package  string              // the ID of the package's record, once the plan is saved
	Producer string              // who made the package
	Unknown  string              // why that isn't known
	Unsaved  []string            // what was checked and has no record
	Findings []bundle.Diagnostic // why the plan is refused. A repeated command has the first of them in Rejection
	Notices  []bundle.Diagnostic // what is odd, and refuses nothing
}

// Import saves the plan in dir as command c. The same command with the same bundle gives the first
// answer. A bundle that is refused saves nothing but the refusal, which is final for this command. After an
// error, such as a database that can't be read, nothing is saved, and the same command can be sent again.
func (i *Importer) Import(ctx context.Context, c store.Command, dir string) (out Answer, err error) {
	b, findings, notices := bundle.Read(dir, i.Trusted)
	out.Findings, out.Notices = findings, notices
	if b.Digest == "" { // there is no manifest whose bytes the command could stand for
		return out, nil
	}
	c.Type, c.TypeVersion, c.RequestDigest = ImportType, 1, b.Digest
	out.Answer, err = i.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		p := &plan{ctx: ctx, v: v, b: b, found: findings}
		imported := p.run()
		if p.err != nil { // before the reasons: a refusal is final
			return store.Write{}, p.err
		}
		if out.Findings = p.found; len(p.found) > 0 {
			return store.Write{Rejected: &store.Rejection{Reason: "INVALID_CONTENT", Detail: said(p.found), NextAction: "correct the plan, or bring back a file that is missing, and import it with a new command"},
				Events: []store.Event{{ID: newID("evt"), Type: "plan.refused", TypeVersion: 1, Subject: store.Ref{Kind: "command_result", ID: c.ID, Revision: 1}}}}, nil
		}
		return p.write(imported), nil
	})
	if err != nil || out.Disposition != publication.Released {
		return out, err
	}
	// From the exact revision that this command's event names, so that a repeated command gets the same answer.
	at := slices.IndexFunc(out.Changed, func(r store.Ref) bool { return r.Kind == "ledger_event" })
	return out, i.Published.Read(func(v *store.View) error {
		var imported struct{ Subject store.Ref }
		var rec struct {
			Producer string
			Unknown  string `json:"unknown_producer"`
			Unsaved  []string
		}
		event, err := v.Revision(ctx, out.Changed[at])
		if err = errors.Join(err, json.Unmarshal(event, &imported)); err != nil {
			return err
		}
		b, err := v.Revision(ctx, imported.Subject)
		err = errors.Join(err, json.Unmarshal(b, &rec))
		out.Package, out.Producer, out.Unknown, out.Unsaved = imported.Subject.ID, rec.Producer, rec.Unknown, rec.Unsaved
		return err
	})
}

// said is the first findings in words, for the stored refusal.
func said(found []bundle.Diagnostic) string {
	var lines []string
	for _, d := range found[:min(len(found), 20)] {
		lines = append(lines, d.String())
	}
	return fmt.Sprintf("%d findings: %s", len(found), strings.Join(lines, "; "))
}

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

// maxStored is how many bytes the files of one bundle may have. All of them go into the database.
const maxStored = 8 << 20

// run makes the bundle's records, and names the package that it brings.
func (p *plan) run() (imported store.Ref) {
	if len(p.found) > 0 {
		return imported
	}
	size := 0
	for _, f := range p.b.Files {
		size += len(f.Raw)
		digest, err := p.v.Filed(p.ctx, f.ID, f.Revision)
		if p.err = cmp.Or(p.err, err); digest != "" && digest != f.Digest {
			p.add(f.ID, "changed-file", "Factory holds other bytes under this ID and revision")
		}
	}
	if size > maxStored {
		p.add("$.artifacts", "too-large", "the files hold %d bytes, and Factory saves at most %d", size, maxStored)
	}
	if rec, _ := p.stored(p.b.Project); rec == nil && p.err == nil {
		p.add("$.scope.project", "unknown-project", "Factory has no project %s", bundle.Quote(p.b.Project))
	}
	packages := brought(p.b)
	if len(packages) != 1 {
		p.add("$.artifacts", "want-one-package", "an import brings exactly one package that no baseline came from, got %d", len(packages))
	}
	if len(p.found) > 0 || p.err != nil {
		return imported
	}
	for _, f := range p.b.Files {
		if !slices.Contains(kept, typeOf(f)) && unsaved[typeOf(f)] == "" {
			p.add(f.ID, "unsaved-record", "Factory can't save a file of the type %s yet", typeOf(f))
		}
	}
	graphs, delivery, items := p.of("PlanningGraph/v1"), p.of("Baseline/v1 DELIVERY"), p.of("WorkItem/v1")
	if len(graphs) != 1 {
		p.add("$.artifacts", "want-one-graph", "a plan is saved with exactly one planning graph, got %d", len(graphs))
		return imported
	}
	if len(delivery) > 1 || len(delivery) < min(len(items), 1) {
		p.add("$.artifacts", "want-one-delivery-baseline", "a plan has at most one delivery baseline, and Work Items need one, got %d", len(delivery))
	}
	p.graph, p.refs, p.ids, p.about = graphs[0], map[string]store.Ref{}, map[string]string{}, map[string]object{}
	fresh, known := p.packages(packages[0])
	if known {
		return p.refs[packages[0].ID]
	}
	p.refs[p.graph.ID] = p.record(p.graph)
	for _, n := range p.graph.Content["nodes"].([]any) {
		p.say(p.graph.ID, n.(object))
	}
	for _, f := range p.of("PhaseRelease/v1") {
		p.release(f)
	}
	for _, f := range p.of("Baseline/v1 DESIGN") {
		p.design(f)
	}
	for _, f := range p.of("ExecutionEnvelope/v1") {
		p.envelope(f)
	}
	var held object
	for _, f := range delivery {
		for _, o := range f.Content["obligations"].([]any) {
			p.say(f.ID, o.(object))
		}
		held = p.place(f, "delivery_baseline", "")
		p.items(items, f.ID)
	}
	for _, f := range p.of("ValidationTarget/v1") {
		p.target(f)
	}
	for _, f := range delivery {
		p.delivery(f, packages[0], held)
	}
	for _, f := range fresh {
		if f.ID == packages[0].ID {
			p.pack(f, p.b.Files, p.left)
		} else {
			p.pack(f, []bundle.File{f}, nil)
		}
	}
	return p.refs[packages[0].ID]
}
