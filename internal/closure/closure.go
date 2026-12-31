// Package closure says what still keeps an Initiative from being closed (PF-REL-01, PF-REL-05, PF-REL-06). It reads saved
// records alone, closes nothing, and never says that something is fulfilled: that takes an independent review and the owner.
//
// Nothing may use it yet, because it can say too much: Validation Targets, Findings and questions are not looked at, and work that had
// begun and that a later release leaves out isn't in it at all. And work that was cancelled or divided, and a requirement that a newer
// plan dropped, look unfinished.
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
	Open   = "OPEN"               // something that was promised is unfinished, unproven or undecided
	Review = "READY_FOR_CLOSEOUT" // nothing that is saved speaks against closing it
)

// The parts of the report. The first three keep the Initiative open.
const (
	Release      = "no release"
	Work         = "unfinished work"
	Requirements = "requirements without merged work"
	Merged       = "merged"
)

var order = []string{Release, Work, Requirements, Merged}

// Part is one part of the report. Total is how many rows there are, and Rows has the first of them.
type Part struct {
	Name  string
	Total int
	Rows  []query.Row
}

// record is what the report reads of a record.
type record struct {
	query.Ref
	State, Phase, Goal, Capability, Statement, Applicability string
	Baseline                                                 query.Ref `json:"delivery_baseline"`
	Package                                                  query.Ref
	Requirements, Members, Evidence                          []query.Ref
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
	r.work(r.items(initiative, proposed))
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
		if i < slices.Index(order, Merged) {
			one.State, one.Reason = Open, append(one.Reason, fmt.Sprintf("%s: %d", name, p.Total))
		}
	}
	return one, out, nil
}

// items finds what the owner released, and still releases. What a package only proposes is no promise, unless it is the last one: then
// it is planned and waits for the owner.
func (r *report) items(initiative string, proposed []store.Proposal) (items []string) {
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
		}
	}
	slices.Sort(items)
	return slices.Compact(items)
}

// work looks at each Work Item, and at the requirements of its baseline.
func (r *report) work(items []string) {
	met, wanted := map[string]bool{}, map[string]bool{}
	for _, id := range items {
		rec := r.get(id)
		wanted[rec.Baseline.ID] = true
		if rec.State != "INTEGRATED" {
			r.add(Work, row(rec, r.why(id)...))
			continue
		}
		r.add(Merged, row(rec))
		for _, q := range rec.Requirements {
			met[q.ID] = true
		}
	}
	for _, base := range slices.Sorted(maps.Keys(wanted)) {
		for _, m := range r.get(base).Members {
			if met[m.ID] {
				continue
			}
			met[m.ID] = true                                       // say it once
			if q := r.get(m.ID); q.Applicability == "APPLICABLE" { // it may be a record of another kind
				r.add(Requirements, row(q))
			}
		}
	}
}

// why says what a Work Item waits for, as far as a record says it.
func (r *report) why(id string) (out []string) {
	if rel, err := r.v.ReleaseOf(r.ctx, id, r.v.Sequence()); err != nil {
		r.err = errors.Join(r.err, err)
	} else if rel.Ref.ID == "" {
		out = append(out, "it is planned, and the owner's release doesn't cover it")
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
