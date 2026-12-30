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

// The treatments of a Finding that are decided here.
const (
	Awaiting = "AWAITING_TRIAGE"
	Held     = "HELD"
)

// The command types.
const (
	HoldType = "finding.hold"
	BackType = "finding.reconsider"
)

// Types are what the lane must know. Each needs all of them published, because it reads what the last one made of a Finding. also
// are the types that save Findings elsewhere, or change what they hold up.
func Types(also ...string) map[string]publication.Type {
	all := append([]string{HoldType, BackType}, also...)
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
func (t *Tracker) decide(ctx context.Context, c store.Command, kind string, request any, of []Of, from []string, do func([]finding) error) (publication.Answer, error) {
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
			if err != nil {
				return refused(c, err)
			}
			all = append(all, f)
		}
		if err := do(all); err != nil {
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

// Hold keeps a Finding for later, with the reason and what brings it back.
func (t *Tracker) Hold(ctx context.Context, c store.Command, of Of, reason, until string) (publication.Answer, error) {
	return t.decide(ctx, c, HoldType, []string{reason, until}, []Of{of}, []string{Awaiting}, func(all []finding) error {
		if strings.TrimSpace(reason) == "" || strings.TrimSpace(until) == "" {
			return invalid("a hold needs a reason, and what would end it")
		}
		all[0].object["treatment"], all[0].object["hold_reason"], all[0].object["reconsideration"] = Held, reason, until
		return nil
	})
}

// Reconsider brings held Findings back to triage. What was decided before stays in the revisions before this one.
func (t *Tracker) Reconsider(ctx context.Context, c store.Command, of []Of, reason string) (publication.Answer, error) {
	return t.decide(ctx, c, BackType, reason, of, []string{Held}, func(all []finding) error {
		if strings.TrimSpace(reason) == "" {
			return invalid("going back needs a reason")
		}
		for _, f := range all {
			for _, name := range []string{"hold_reason", "reconsideration"} {
				delete(f.object, name)
			}
			f.object["treatment"], f.object["reconsidered"] = Awaiting, reason
		}
		return nil
	})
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

func newID(prefix string) string {
	var b [16]byte
	rand.Read(b[:]) // never fails: the program stops if the system gives no random bytes
	return fmt.Sprintf("%s_%x", prefix, b)
}
