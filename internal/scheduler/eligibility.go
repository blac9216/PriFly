// Package scheduler says which Work Items may start, and what each other one waits for (D3 C8). It decides on saved records alone,
// and on what the functions of a Judge say. What nobody can say yet holds the work too.
package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/store"
)

type object = map[string]any

// ErrHeld says that a Work Item may not start, or not be READY. What it waits for is in the error.
var ErrHeld = errors.New("the Work Item is held")

// Why a Work Item is held.
const (
	State   = "state"   // it is past its start, or cancelled
	Release = "release" // no open execution release covers exactly this
)

// Reason is one thing that a Work Item waits for, in words for the owner, and the records that it is about.
type Reason struct {
	Why, Detail string
	About       []string
}

// Verdict is what was found out about a Work Item, on one published state.
type Verdict struct {
	Item  string
	State string
	Waits []Reason
	// What its first attempt is given: the verification plan, the delivery baseline and the release, and the commit of the
	// target branch that its work begins on.
	Plan []store.Ref
	Base string
}

// Err says what it waits for. Not everything is looked at yet, so nothing may start.
func (w Verdict) Err() error {
	return held(w.Item, append(slices.Clone(w.Waits), Reason{Why: State, Detail: "nothing looks at its blockers, dependencies, Findings, limits, failed validation, or what may collide yet"}))
}

func held(item string, waits []Reason) error {
	if len(waits) == 0 {
		return nil
	}
	all := []string{}
	for _, r := range waits {
		all = append(all, r.Why+": "+r.Detail)
	}
	return fmt.Errorf("%s: %w: %s", item, ErrHeld, strings.Join(all, "; "))
}

func (l *look) wait(why, detail string, about ...string) {
	l.out.Waits = append(l.out.Waits, Reason{why, detail, about})
}

// Judge finds out what a Work Item waits for.
type Judge struct{}

// look is one Work Item, looked at once.
type look struct {
	ctx context.Context
	v   *store.View
	rec object
	out Verdict
	err error
}

// Look says what a Work Item waits for. It looks at everything, so that the owner sees all of it at once.
func (j *Judge) Look(ctx context.Context, v *store.View, item string) (Verdict, error) {
	l := &look{ctx: ctx, v: v, out: Verdict{Item: item}}
	if l.rec = l.record(item); l.err == nil && l.rec["kind"] != "work_item" {
		l.err = fmt.Errorf("%s is no Work Item", item)
	}
	if l.err != nil {
		return l.out, l.err
	}
	l.out.State = text(l.rec["state"])
	if l.out.State != "PROPOSED" && l.out.State != "READY" {
		l.wait(State, "it is "+l.out.State)
		return l.out, nil
	}
	l.release()
	return l.out, l.err
}

// release looks for the owner's release. What is only proposed has to be exactly what the released package holds. Later, no plan can change it.
func (l *look) release() {
	r, err := l.v.ReleaseOf(l.ctx, l.out.Item, l.v.Sequence())
	if err != nil {
		l.err = err
	} else if r.Ref.ID == "" {
		l.wait(Release, "no open execution release covers it")
	} else if saved := number(l.rec["revision"]); l.out.State == "PROPOSED" && saved != r.Covers {
		l.wait(Release, fmt.Sprintf("the release covers revision %d of it, and the plan has %d now", r.Covers, saved), r.Ref.ID)
	} else {
		l.out.Plan = append(l.out.Plan, r.Ref)
	}
}

func (l *look) record(id string) object {
	b, found, err := l.v.Record(l.ctx, id)
	if err == nil && !found {
		err = fmt.Errorf("%q isn't saved", id)
	}
	l.err = errors.Join(l.err, err)
	return l.read(b)
}

func (l *look) read(b []byte) (rec object) {
	if len(b) > 0 {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		l.err = errors.Join(l.err, d.Decode(&rec))
	}
	return rec
}

func text(v any) string { s, _ := v.(string); return s }

func number(v any) int64 { n, _ := v.(json.Number); i, _ := n.Int64(); return i }

// id is the ID in a reference or a record.
func id(v any) string { o, _ := v.(object); return text(o["id"]) }
