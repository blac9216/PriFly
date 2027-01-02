// Package findings keeps every Finding in the open until what it asks for is done, or somebody with the authority for it
// decided that it needn't be (PRD 16.4, PF-FND-04 to 10). It decides nothing by itself: a caller says what was decided, and
// this says whether that may follow.
package findings

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// The treatments of a Finding. Only the last one ends it.
const (
	Awaiting  = "AWAITING_TRIAGE"
	Held      = "HELD"
	Grouped   = "GROUPED"
	Planned   = "RELEASED_TO_PLANNING"
	InWork    = "WORK_IN_PROGRESS"
	Authority = "AWAITING_AUTHORITY"
	Resolved  = "RESOLVED"
)

// The proposals of a producer that are treated otherwise here.
const (
	correction = "CURRENT_CORRECTION"
	followUp   = "FOLLOW_UP"
)

// The command types.
const (
	HoldType  = "finding.hold"
	GroupType = "finding.group"
	PlanType  = "finding.plan"
	WorkType  = "finding.work"
	FixedType = "finding.fixed"
	SameType  = "finding.duplicate"
	BackType  = "finding.reconsider"
)

// Types are what the lane must know. Each needs all of them published, because it reads what the last one made of a Finding. also
// are the types that save Findings elsewhere, change what they hold up, or start or judge a review.
func Types(also ...string) map[string]publication.Type {
	all := append([]string{HoldType, GroupType, PlanType, WorkType, FixedType, SameType, BackType}, also...)
	types := map[string]publication.Type{}
	for _, name := range all[:len(all)-len(also)] {
		types[name] = publication.Type{Needs: all}
	}
	return types
}

type object = map[string]any

// refusal is a decision that can't follow, as it is saved.
type refusal struct{ reason, detail, next string }

func (r *refusal) Error() string { return r.detail }

func invalid(format string, args ...any) error {
	return &refusal{"INVALID_CONTENT", fmt.Sprintf(format, args...), "decide something that can follow"}
}

// Tracker records what was decided about Findings.
type Tracker struct{ Lane *publication.Lane }

// Of names a Finding, and the revision that whoever decided has read.
type Of struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

// finding is one as it is saved.
type finding struct {
	object
	id, treatment string
	stands        bool // View.Stands
}

func read(ctx context.Context, v *store.View, of Of) (f finding, err error) {
	rec, err := record(ctx, v, of.ID)
	if err != nil {
		return f, err
	} else if rec["kind"] != "finding" {
		return f, invalid("there is no Finding %q", of.ID)
	} else if number(rec["revision"]) != of.Revision {
		return f, &refusal{"STALE_REVISION", fmt.Sprintf("%s is at revision %v, and not at %d", of.ID, rec["revision"], of.Revision), "read the Finding again, and decide anew"}
	}
	stands, err := v.Stands(ctx, of.ID)
	return finding{rec, of.ID, text(rec["treatment"]), stands}, err
}

// decide runs one command about some Findings, all or none of them. Each has to be in one of the treatments from, and do changes them.
func (t *Tracker) decide(ctx context.Context, c store.Command, kind string, request any, of []Of, from []string, do func(*store.View, []finding) error) (publication.Answer, error) {
	raw, err := json.Marshal([]any{c.Actor, of, request})
	if err != nil {
		return publication.Answer{}, err
	}
	c.Type, c.TypeVersion, c.RequestDigest = kind, 1, fmt.Sprintf("%x", sha256.Sum256(raw))
	return t.Lane.Submit(ctx, c, func(v *store.View) (w store.Write, err error) {
		all := []finding{}
		if len(of) == 0 {
			return refused(c, invalid("no Finding is named"))
		}
		for _, one := range of {
			f, err := read(ctx, v, one)
			if err == nil && !slices.Contains(from, f.treatment) {
				err = invalid("%s is %s, and %q can't follow", one.ID, f.treatment, kind)
			} else if err == nil && slices.ContainsFunc(all, func(had finding) bool { return had.id == one.ID }) {
				err = invalid("%s is named twice", one.ID)
			}
			if err == nil {
				err = free(ctx, v, f)
			}
			if err != nil {
				return refused(c, err)
			}
			all = append(all, f)
		}
		if err := do(v, all); err != nil {
			return refused(c, err)
		}
		for i, f := range all {
			next := of[i].Revision + 1
			f.object["revision"] = json.Number(fmt.Sprint(next))
			delete(f.object, "provenance") // the writer's
			w.Records = append(w.Records, f.object)
			w.Events = append(w.Events, store.Event{ID: newID("evt"), Type: kind, TypeVersion: 1, Subject: store.Ref{Kind: "finding", ID: f.id, Revision: next}})
		}
		return w, nil
	})
}

// refused saves a refusal, and passes on any other error.
func refused(c store.Command, err error) (store.Write, error) {
	var r *refusal
	if !errors.As(err, &r) {
		return store.Write{}, err
	}
	return store.Write{Rejected: &store.Rejection{Reason: r.reason, Detail: r.detail, NextAction: r.next},
		Events: []store.Event{{ID: newID("evt"), Type: c.Type + ".refused", TypeVersion: 1, Subject: store.Ref{Kind: "command_result", ID: c.ID, Revision: 1}}}}, nil
}

// whose is the Work Item that a Finding belongs to, as View.Open has it: without one of its own, the one that it is about.
func whose(f object) object {
	if item, is := f["work_item"].(object); is {
		return item
	}
	return f["subject"].(object)
}

// free refuses to change a Finding while a Reviewer has it, who has to answer exactly the revision that was given.
func free(ctx context.Context, v *store.View, f finding) error {
	if f.object["proposal"] == followUp { // which no Reviewer is given
		return nil
	}
	item := whose(f.object)
	busy, err := v.Reviewing(ctx, text(item["id"]))
	if err == nil && busy {
		err = &refusal{"INVALID_CONTENT", fmt.Sprintf("%s is before a Reviewer of %v now", f.id, item["id"]), "wait until that review is judged"}
	}
	return err
}

// corrects says whether a Finding has to be corrected before its Work Item is accepted. What is only an Implementer's word on its
// own work goes back to nobody until a Reviewer said that it is so, and may be triaged.
func (f finding) corrects() bool { return f.object["proposal"] == correction && f.stands }

// triaged refuses a correction of the current candidate: that goes back to its Implementer, and never waits here (PF-FND-02).
func triaged(all []finding, what string) error {
	for _, f := range all {
		if f.corrects() {
			return invalid("%s has to be corrected before its Work Item is accepted, so it can't be %s", f.id, what)
		}
	}
	return nil
}

// whole refuses a decision about only some of a group, because its members move together.
func whole(all []finding) error {
	for _, f := range all {
		for _, id := range ids(f.object["batch"]) {
			if f.treatment == Grouped && !slices.ContainsFunc(all, func(g finding) bool { return g.id == id }) {
				return invalid("%s is in a group with %s, and they move together", f.id, id)
			}
		}
	}
	return nil
}

// link is a reference to what is to settle a Finding. That has to be of this kind, there, and of the same project.
func link(ctx context.Context, v *store.View, f finding, kind string, to store.Ref) (any, error) {
	rec, err := record(ctx, v, to.ID)
	if err != nil {
		return nil, err
	} else if to.Kind != kind || rec["kind"] != kind || to.Revision < 1 || to.Revision > number(rec["revision"]) {
		return nil, invalid("there is no %s %q at revision %d", kind, to.ID, to.Revision)
	} else if project(rec) != project(f.object) {
		return nil, invalid("%s and %s are of different projects", f.id, to.ID)
	}
	return object{"kind": kind, "id": to.ID, "revision": json.Number(fmt.Sprint(to.Revision))}, nil
}

// Hold keeps a Finding for later, with the reason and what brings it back.
func (t *Tracker) Hold(ctx context.Context, c store.Command, of Of, reason, until string) (publication.Answer, error) {
	return t.decide(ctx, c, HoldType, []string{reason, until}, []Of{of}, []string{Awaiting}, func(_ *store.View, all []finding) error {
		if strings.TrimSpace(reason) == "" || strings.TrimSpace(until) == "" {
			return invalid("a hold needs a reason, and what would end it")
		}
		all[0].object["treatment"], all[0].object["hold_reason"], all[0].object["reconsideration"] = Held, reason, until
		return triaged(all, "held")
	})
}

// Group puts Findings together, to be planned as one. Each stays what it is, and names the others.
func (t *Tracker) Group(ctx context.Context, c store.Command, of []Of) (publication.Answer, error) {
	return t.decide(ctx, c, GroupType, nil, of, []string{Awaiting}, func(_ *store.View, all []finding) error {
		if len(all) < 2 {
			return invalid("a group needs more than one Finding")
		}
		for _, f := range all {
			batch := []any{}
			for _, other := range all {
				if project(other.object) != project(f.object) {
					return invalid("%s and %s are of different projects", f.id, other.id)
				} else if other.id != f.id {
					batch = append(batch, object{"kind": "finding", "id": other.id})
				}
			}
			f.object["treatment"], f.object["batch"] = Grouped, batch
		}
		return triaged(all, "grouped")
	})
}

// Plan hands Findings over to planning: by is the Planning Record that plans them. None of them is settled by that (PF-FND-07).
func (t *Tracker) Plan(ctx context.Context, c store.Command, of []Of, by store.Ref) (publication.Answer, error) {
	return t.decide(ctx, c, PlanType, by, of, []string{Awaiting, Grouped}, func(v *store.View, all []finding) error {
		if err := whole(all); err != nil {
			return err
		}
		for _, f := range all {
			to, err := link(ctx, v, f, "planning_record", by)
			if err != nil {
				return err
			}
			f.object["treatment"], f.object["links"] = Planned, []any{to}
		}
		return triaged(all, "planned")
	})
}

// Work links a planned Finding to every Work Item that it takes to settle it. A later command can add another.
func (t *Tracker) Work(ctx context.Context, c store.Command, of Of, items []store.Ref) (publication.Answer, error) {
	return t.decide(ctx, c, WorkType, items, []Of{of}, []string{Planned, InWork}, func(v *store.View, all []finding) error {
		f := all[0]
		links, _ := f.object["links"].([]any)
		had := len(links)
		for _, item := range items {
			to, err := link(ctx, v, f, "work_item", item)
			if err != nil {
				return err
			} else if !slices.Contains(ids(links), item.ID) {
				links = append(links, to)
			}
		}
		if len(links) == had {
			return invalid("%s is linked to these already, or none is named", f.id)
		}
		f.object["treatment"], f.object["links"] = InWork, links
		return nil
	})
}

// Fixed settles a Finding whose work is done: every linked Work Item is integrated, and evidence names each, which somebody else
// than its Implementer gathered. Whether that shows the problem gone is for whoever calls this to judge: only its form is checked.
func (t *Tracker) Fixed(ctx context.Context, c store.Command, of Of, rationale string, evidence []string) (publication.Answer, error) {
	return t.decide(ctx, c, FixedType, []any{rationale, evidence}, []Of{of}, []string{InWork}, func(v *store.View, all []finding) error {
		f, files, about := all[0], []any{}, []string{}
		left, err := unfinished(ctx, v, f.object)
		if err != nil {
			return err
		} else if len(left) > 0 {
			return invalid("%s isn't fixed: %s", f.id, strings.Join(left, "; "))
		}
		for _, id := range evidence {
			rec, err := record(ctx, v, id)
			if err != nil {
				return err
			} else if rec["kind"] != "verification_evidence" {
				return invalid("there is no evidence %q", id)
			}
			if item, is := rec["subject"].(object)["work_item"].(object); is && rec["origin"] != "IMPLEMENTER" {
				about = append(about, text(item["id"]))
			}
			files = union(files, rec["artifact"])
		}
		for _, l := range f.object["links"].([]any) {
			if l := l.(object); l["kind"] == "work_item" && !slices.Contains(about, text(l["id"])) {
				return invalid("no evidence is named for %s that somebody else than its Implementer gathered", l["id"])
			}
		}
		return resolve(f, c.Actor, rationale, files)
	})
}

// Duplicate closes a Finding because another one stands for the same defect. What the first one held up, the other one holds up
// from the same save on, so nothing gets free by it (PF-FND-10).
func (t *Tracker) Duplicate(ctx context.Context, c store.Command, of, survivor Of, rationale string) (publication.Answer, error) {
	return t.decide(ctx, c, SameType, rationale, []Of{of, survivor}, []string{Awaiting, Held, Grouped, Planned, InWork}, func(v *store.View, all []finding) error {
		first, other := all[0], all[1]
		f, s := first.object, other.object
		item := whose(f)
		reviewed := whose(s)["id"] == item["id"] // by the same Reviewer
		switch {
		case first.treatment != Awaiting:
			return invalid("%s is %s, and %q can't follow", first.id, first.treatment, SameType)
		case project(s) != project(f):
			return invalid("%s and %s are of different projects", first.id, other.id)
		case first.stands && !other.stands:
			return invalid("%s counts, and %s is only an Implementer's word on its own work", first.id, other.id)
		case first.corrects() && !(other.corrects() && reviewed):
			return invalid("%s has to be corrected with its Work Item, and %s doesn't", first.id, other.id)
		case item["kind"] == "work_item" && f["proposal"] != followUp && (s["proposal"] == followUp || !reviewed || first.stands && slices.Contains(ids(s["links"]), text(item["id"]))):
			rec, err := record(ctx, v, text(item["id"]))
			if err != nil {
				return err
			} else if state := rec["state"]; state == "INTEGRATED" || state == "CANCELLED" {
				break
			} else if first.stands { // View.Unsettled
				return invalid("%s keeps %s from being accepted, and %s wouldn't", first.id, item["id"], other.id)
			} else if state != "ACCEPTED" && state != "MERGE_PENDING" {
				return invalid("no Reviewer has judged %s yet, and none would be given %s for it", first.id, other.id)
			}
		}
		for _, held := range holds(f, first.stands) {
			if kind := held.(object)["kind"]; kind == "work_item" || kind == "validation_target" {
				s["blocks"] = union(s["blocks"], held)
			} else if id := held.(object)["id"]; s["proposal"] == followUp || s["subject"].(object)["id"] != id { // blocks names no other kind
				return invalid("%s holds up %s, and %s wouldn't", first.id, id, other.id)
			}
		}
		for _, name := range []string{"scopes", "violated", "validation_targets"} {
			if more, _ := f[name].([]any); len(more) > 0 {
				s[name] = union(s[name], more...)
			}
		}
		f["duplicate_of"] = object{"kind": "finding", "id": other.id}
		return resolve(first, c.Actor, rationale, nil)
	})
}

// resolve closes a Finding, with who did it and why.
func resolve(f finding, by, rationale string, evidence []any) error {
	if strings.TrimSpace(rationale) == "" {
		return invalid("closing a Finding needs a reason")
	}
	closure := object{"authority": object{"kind": "actor", "id": by}, "rationale": rationale}
	if len(evidence) > 0 {
		closure["evidence"] = evidence
	}
	f.object["treatment"], f.object["closure"] = Resolved, closure
	return nil
}

// Reconsider brings Findings back to triage: held or planned ones, a whole group, or one that turned out not to be settled.
// What was decided before stays in the revisions before this one.
func (t *Tracker) Reconsider(ctx context.Context, c store.Command, of []Of, reason string) (publication.Answer, error) {
	return t.decide(ctx, c, BackType, reason, of, []string{Held, Grouped, Planned, InWork, Resolved}, func(_ *store.View, all []finding) error {
		if strings.TrimSpace(reason) == "" {
			return invalid("going back needs a reason")
		} else if err := whole(all); err != nil {
			return err
		}
		for _, f := range all {
			for _, name := range []string{"hold_reason", "reconsideration", "batch", "links", "closure", "duplicate_of"} {
				delete(f.object, name)
			}
			f.object["treatment"], f.object["reconsidered"] = Awaiting, reason
		}
		return nil
	})
}

// Why says what still keeps a Finding from being settled, and what it holds up until then. A settled one has nothing, and a
// duplicate what the one that stands for it has.
func Why(ctx context.Context, v *store.View, id string) (out []string, err error) {
	f, err := record(ctx, v, id)
	if err != nil {
		return nil, err
	} else if f["kind"] != "finding" {
		return nil, invalid("there is no Finding %q", id)
	}
	switch f["treatment"] {
	case Resolved:
		if other, is := f["duplicate_of"].(object); is {
			return Why(ctx, v, text(other["id"]))
		}
		return nil, nil
	case Awaiting:
		out = []string{id + " waits for triage"}
	case Held:
		out = []string{fmt.Sprintf("%s is held: %s. It comes back: %s", id, f["hold_reason"], f["reconsideration"])}
	case Grouped:
		out = []string{fmt.Sprintf("%s is grouped with %s, and none of them is planned", id, strings.Join(ids(f["batch"]), " "))}
	case Authority:
		out = []string{id + " waits for somebody with the authority to decide about it"}
	case Planned:
		out = []string{id + " is planned, and no Work Item is linked"}
	default:
		if out, err = unfinished(ctx, v, f); err != nil {
			return nil, err
		} else if len(out) == 0 {
			out = []string{"the work for " + id + " is integrated, and nobody has shown yet that it is settled"}
		}
	}
	stands, err := v.Stands(ctx, id)
	if err != nil {
		return nil, err
	} else if !stands && f["proposal"] != followUp {
		out = append(out, id+" is only an Implementer's word on its own work, and no Reviewer has said that it is so")
	}
	for _, one := range ids(holds(f, stands)) {
		out = append(out, id+" holds up "+one)
	}
	return out, nil
}

// unfinished says which of a Finding's Work Items aren't integrated.
func unfinished(ctx context.Context, v *store.View, f object) (out []string, err error) {
	for _, item := range ids(f["links"]) {
		if rec, err := record(ctx, v, item); err != nil {
			return nil, err
		} else if rec["kind"] == "work_item" && rec["state"] != "INTEGRATED" {
			out = append(out, fmt.Sprintf("%s is %s", item, rec["state"]))
		}
	}
	return out, nil
}

// holds are the records that an open Finding holds up, as View.Blocking has it: those that it names, and what it is about, unless
// it only asks for something later or doesn't count.
func holds(f object, stands bool) []any {
	held, _ := f["blocks"].([]any)
	if f["proposal"] == followUp || !stands || slices.Contains(ids(held), text(f["subject"].(object)["id"])) {
		return held
	}
	return append(slices.Clone(held), f["subject"])
}

// union is a list with more in it, each once.
func union(list any, more ...any) []any {
	all, _ := list.([]any)
	for _, one := range more {
		if !slices.ContainsFunc(all, func(had any) bool { return reflect.DeepEqual(had, one) }) {
			all = append(all, one)
		}
	}
	return all
}

// record is a record's current revision, or nil if there is none.
func record(ctx context.Context, v *store.View, id string) (rec object, err error) {
	b, found, err := v.Record(ctx, id)
	if !found || err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return rec, d.Decode(&rec)
}

func text(v any) string  { s, _ := v.(string); return s }
func number(v any) int64 { n, _ := v.(json.Number); i, _ := n.Int64(); return i }

// project is the ID of a record's project.
func project(rec object) any { return rec["project"].(object)["id"] }

// ids are the IDs in a list of references.
func ids(refs any) (out []string) {
	all, _ := refs.([]any)
	for _, ref := range all {
		out = append(out, text(ref.(object)["id"]))
	}
	return out
}

func newID(prefix string) string {
	var b [16]byte
	rand.Read(b[:]) // never fails: the program stops if the system gives no random bytes
	return fmt.Sprintf("%s_%x", prefix, b)
}
