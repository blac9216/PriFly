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
	BackType  = "finding.reconsider"
)

// Types are what the lane must know. Each needs all of them published, because it reads what the last one made of a Finding. also
// are the types that save Findings elsewhere, change what they hold up, or start or judge a review.
func Types(also ...string) map[string]publication.Type {
	all := append([]string{HoldType, GroupType, PlanType, WorkType, BackType}, also...)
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
	return finding{rec, of.ID, text(rec["treatment"])}, nil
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

// free refuses to change a Finding while a Reviewer has it, who has to answer exactly the revision that was given. Whose it is
// has to be what View.Open says: without a Work Item of its own, it belongs to the one that it is about.
func free(ctx context.Context, v *store.View, f finding) error {
	if f.object["proposal"] == followUp { // which no Reviewer is given
		return nil
	}
	item, is := f.object["work_item"].(object)
	if !is {
		item = f.object["subject"].(object)
	}
	busy, err := v.Reviewing(ctx, text(item["id"]))
	if err == nil && busy {
		err = &refusal{"INVALID_CONTENT", fmt.Sprintf("%s is before a Reviewer of %v now", f.id, item["id"]), "wait until that review is judged"}
	}
	return err
}

// triaged refuses a correction of the current candidate: that goes back to its Implementer, and never waits here (PF-FND-02).
func triaged(all []finding, what string) error {
	for _, f := range all {
		if f.object["proposal"] == correction {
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

// Why says what still keeps a Finding from being settled, and what it holds up until then. A settled one has nothing.
func Why(ctx context.Context, v *store.View, id string) (out []string, err error) {
	f, err := record(ctx, v, id)
	if err != nil {
		return nil, err
	} else if f["kind"] != "finding" {
		return nil, invalid("there is no Finding %q", id)
	}
	switch f["treatment"] {
	case Resolved:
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
		for _, item := range ids(f["links"]) {
			if rec, err := record(ctx, v, item); err != nil {
				return nil, err
			} else if rec["kind"] == "work_item" && rec["state"] != "INTEGRATED" {
				out = append(out, fmt.Sprintf("%s is %s", item, rec["state"]))
			}
		}
		if len(out) == 0 {
			out = []string{"the work for " + id + " is integrated, and nobody has shown yet that it is settled"}
		}
	}
	held := ids(f["blocks"])
	if about := text(f["subject"].(object)["id"]); f["proposal"] != followUp && !slices.Contains(held, about) {
		held = append(held, about)
	}
	for _, one := range held {
		out = append(out, id+" holds up "+one)
	}
	return out, nil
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
