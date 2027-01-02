// Package closure says what still keeps an Initiative from being closed (PF-REL-01, PF-REL-05, PF-REL-06). It reads saved
// records alone, closes nothing, and never says that something is fulfilled: that takes an independent review and the owner.
//
// Nothing may use it yet, because it can say too much: Findings and questions are not looked at. And work that was divided, and a
// requirement that a newer plan dropped, look worse than they are.
package closure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// What the report may say of an Initiative.
const (
	Open    = "OPEN"               // something that was promised is unfinished, unproven or undecided
	Reduced = "REDUCED"            // nothing is unfinished, but not all that was once released was delivered
	Review  = "READY_FOR_CLOSEOUT" // nothing that is saved speaks against closing it
)

// The parts of the report. The first five keep the Initiative open.
const (
	Release      = "no release"
	Work         = "unfinished work"
	Requirements = "requirements without merged work"
	Targets      = "targets that aren't validated"
	Untested     = "merged, and no target says that it works"
	Dropped      = "released once, and not delivered"
	Merged       = "merged"
	Validated    = "validated"
)

var order = []string{Release, Work, Requirements, Targets, Untested, Dropped, Merged, Validated}

// Beyond is what no record says. The reviewer of the closeout and the owner judge it.
var Beyond = []string{"whether the documentation and the operator's instructions are current", "which risks remain, and who accepts them", "what was published outside of Factory"}

// Part is one part of the report. Total is how many rows there are, and Rows has the first of them.
type Part struct {
	Name  string
	Total int
	Rows  []query.Row
}

// record is what the report reads of a record.
type record struct {
	query.Ref
	State, Phase, Goal, Capability, Statement, Applicability, Reason string
	Baseline                                                         query.Ref `json:"delivery_baseline"`
	Package, Repository                                              query.Ref
	Requirements, Members, Evidence, Enables                         []query.Ref
	Targets                                                          []query.Ref                      `json:"validation_targets"`
	Versions                                                         []struct{ Repository query.Ref } `json:"version_set"`
}

type report struct {
	ctx   context.Context
	v     *store.View
	err   error
	parts map[string]*Part
}

// Evaluate says what is still open of an Initiative, and what shows the rest. Each part has at most `most` rows.
func Evaluate(ctx context.Context, v *store.View, initiative string, most int) (one query.Row, out []Part, err error) {
	r := &report{ctx: ctx, v: v, parts: map[string]*Part{}}
	proposed, err := v.Proposed(ctx, initiative)
	if err == nil && len(proposed) == 0 {
		err = fmt.Errorf("%w: no plan of %q", query.ErrNone, initiative)
	}
	if err != nil {
		return one, nil, err
	}
	items, dropped := r.items(initiative, proposed)
	r.targets(r.work(items, dropped))
	if r.err != nil {
		return one, nil, r.err
	}
	one = query.Row{Kind: "initiative", ID: initiative, State: Review}
	for i, name := range order {
		p := r.parts[name]
		if p == nil {
			continue
		}
		p.Name, p.Total = name, len(p.Rows)
		p.Rows = p.Rows[:min(most, p.Total)]
		out = append(out, *p)
		if i >= slices.Index(order, Merged) {
			continue
		}
		if one.Reason = append(one.Reason, fmt.Sprintf("%s: %d", name, p.Total)); name != Dropped {
			one.State = Open
		} else if one.State == Review {
			one.State = Reduced
		}
	}
	for _, what := range Beyond {
		one.Reason = append(one.Reason, "not judged here: "+what)
	}
	return one, out, nil
}

// items finds what the owner released, and still releases. What a package only proposes is no promise, unless it is the last one: then
// it is planned and waits for the owner. dropped is what was released once, and is in no release any more.
func (r *report) items(initiative string, proposed []store.Proposal) (items, dropped []string) {
	releases, replaced, err := r.v.Releases(r.ctx, initiative)
	r.err = errors.Join(r.err, err)
	inForce, once, last := map[string]bool{}, map[string]bool{}, proposed[len(proposed)-1].Package
	for _, b := range releases {
		if rel := r.read(b); rel.Phase == "EXECUTION" {
			once[rel.Package.ID] = true
			inForce[rel.Package.ID] = inForce[rel.Package.ID] || !replaced[rel.ID]
		}
	}
	if len(once) == 0 {
		r.add(Release, query.Row{Kind: "initiative", ID: initiative, Reason: []string{"the owner released no work of it"}})
	}
	for _, p := range proposed {
		if inForce[p.Package] || p.Package == last && !once[p.Package] {
			items = append(items, p.Item)
		} else if once[p.Package] {
			dropped = append(dropped, p.Item)
		}
	}
	slices.Sort(items)
	slices.Sort(dropped)
	return slices.Compact(items), slices.DeleteFunc(slices.Compact(dropped), func(id string) bool { return slices.Contains(items, id) })
}

// work looks at each Work Item, and at the requirements of its baseline. It returns the repositories of each target that has to be
// validated: of what is merged or still to be done.
func (r *report) work(items, dropped []string) map[string][]string {
	met, wanted, targets, listed, merged := map[string]bool{}, map[string]bool{}, map[string][]string{}, map[string]bool{}, []record{}
	for _, id := range append(items, dropped...) {
		rec := r.get(id)
		if rec.State == "PROPOSED" && slices.Contains(dropped, id) { // nobody waits for its requirements either
			r.add(Dropped, row(rec, "a later release doesn't have it"))
			continue
		}
		wanted[rec.Baseline.ID] = true
		if rec.State == "CANCELLED" {
			r.add(Dropped, row(rec, "it was cancelled"))
			continue
		}
		listed[id] = true
		for _, t := range rec.Targets {
			targets[t.ID] = append(targets[t.ID], rec.Repository.ID)
		}
		if rec.State != "INTEGRATED" {
			r.add(Work, row(rec, r.why(id)...))
			continue
		}
		merged = append(merged, rec)
		r.add(Merged, row(rec))
		for _, q := range rec.Requirements {
			met[q.ID] = true
		}
	}
	for _, rec := range merged { // work that enables other work of this report is tested with that. That none is needed is said by a target that is NOT_REQUIRED
		if len(rec.Targets) == 0 && !slices.ContainsFunc(rec.Enables, func(on query.Ref) bool { return listed[on.ID] && len(r.get(on.ID).Targets) > 0 }) {
			r.add(Untested, row(rec))
		}
	}
	for _, base := range slices.Sorted(maps.Keys(wanted)) {
		for _, m := range r.get(base).Members {
			if met[m.ID] {
				continue
			}
			met[m.ID] = true                                                                      // say it once
			if q := r.get(m.ID); q.Kind == "requirement" && q.Applicability != "NOT_APPLICABLE" { // one that nobody has decided on is open too
				r.add(Requirements, row(q))
			}
		}
	}
	return targets
}

// targets looks at each target, which has to be validated with the code of every repository that adds to it.
func (r *report) targets(repositories map[string][]string) {
	for _, id := range slices.Sorted(maps.Keys(repositories)) {
		t, lacks := r.get(id), []string{}
		slices.Sort(repositories[id])
		for _, repository := range slices.Compact(repositories[id]) {
			if t.State == "VALIDATED" && !slices.ContainsFunc(t.Versions, func(v struct{ Repository query.Ref }) bool { return v.Repository.ID == repository }) {
				lacks = append(lacks, "it was tested without "+repository)
			}
		}
		if t.State != "VALIDATED" && t.State != "NOT_REQUIRED" || len(lacks) > 0 {
			r.add(Targets, row(t, lacks...))
		} else {
			r.add(Validated, row(t))
		}
	}
}

// why says what a Work Item waits for, as far as a record says it.
func (r *report) why(id string) (out []string) {
	release, err := r.v.ReleaseOf(r.ctx, id, r.v.Sequence())
	blockers, unread := r.v.Owned(r.ctx, "work_item_blocker", id)
	r.err = errors.Join(r.err, err, unread)
	if release.Ref.ID == "" {
		out = append(out, "it is planned, and the owner's release doesn't cover it")
	}
	for _, b := range blockers {
		if one := r.read(b); one.State == "ACTIVE" {
			out = append(out, one.Reason)
		}
	}
	return out
}

func (r *report) add(part string, one query.Row) {
	if r.parts[part] == nil {
		r.parts[part] = &Part{}
	}
	r.parts[part].Rows = append(r.parts[part].Rows, one)
}

func (r *report) get(id string) record {
	b, found, err := r.v.Record(r.ctx, id)
	if err == nil && !found {
		err = fmt.Errorf("%q isn't saved", id)
	}
	if err != nil {
		r.err = errors.Join(r.err, err)
		return record{}
	}
	return r.read(b)
}

func (r *report) read(b []byte) (out record) {
	r.err = errors.Join(r.err, json.Unmarshal(b, &out))
	return out
}

func row(r record, reasons ...string) query.Row {
	return query.Row{Kind: r.Kind, ID: r.ID, Revision: r.Revision, State: r.State, What: r.Goal + r.Capability + r.Statement, Reason: reasons, Evidence: r.Evidence}
}
