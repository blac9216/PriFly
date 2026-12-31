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
	State      = "state"       // it is past its start, or cancelled
	Release    = "release"     // no open execution release covers exactly this
	Dependency = "dependency"  // the named condition of a dependency isn't met
	Blocker    = "blocker"     // a blocker of it is active
	Limits     = "limits"      // nothing is left for one more attempt
	Plan       = "plan"        // what its first attempt has to be given isn't saved
	Attempt    = "attempt"     // an attempt of it hasn't ended, or its result has no verdict
	Place      = "place"       // no Route that is allowed has a free place
	Base       = "base commit" // nobody knows the target branch's commit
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
	return held(w.Item, append(slices.Clone(w.Waits), Reason{Why: State, Detail: "nothing looks at Findings, failed validation, or what may collide yet"}))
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

// Judge finds out what a Work Item waits for. Each function says what is missing for the item, or "". One that is nil holds it.
type Judge struct {
	Limits  func(ctx context.Context, v *store.View, item string) (string, error) // for one more attempt, in all envelopes (#83)
	Place   func(ctx context.Context, v *store.View, item string) (string, error) // on a Route that its project allows (#82)
	Verdict func(ctx context.Context, v *store.View, item string) (string, error) // on a completed result (#658)
	// Head is the commit that a branch of a repository is at, or "" if nobody knows.
	Head func(ctx context.Context, v *store.View, repository, branch string) (string, error)
}

// look is one Work Item, looked at once.
type look struct {
	*Judge
	ctx context.Context
	v   *store.View
	rec object
	out Verdict
	err error
}

// Look says what a Work Item waits for. It looks at everything, so that the owner sees all of it at once.
func (j *Judge) Look(ctx context.Context, v *store.View, item string) (Verdict, error) {
	l := &look{Judge: j, ctx: ctx, v: v, out: Verdict{Item: item}}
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
	for _, step := range []func(){l.release, l.blockers, l.dependencies, l.given, l.attempts} {
		if step(); l.err != nil {
			return l.out, l.err
		}
	}
	l.ask(Limits, l.Limits)
	l.ask(Place, l.Place)
	l.ask(Attempt, l.Verdict)
	return l.out, l.err
}

func (l *look) wait(why, detail string, about ...string) {
	l.out.Waits = append(l.out.Waits, Reason{why, detail, about})
}

// ask adds what f says is missing.
func (l *look) ask(why string, f func(context.Context, *store.View, string) (string, error)) {
	if f == nil {
		l.wait(why, "nothing can say yet")
	} else if says, err := f(l.ctx, l.v, l.out.Item); err != nil {
		l.err = errors.Join(l.err, err)
	} else if says != "" {
		l.wait(why, says)
	}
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

func (l *look) blockers() {
	for _, b := range l.owned("work_item_blocker", l.out.Item) {
		if b["state"] == "ACTIVE" {
			l.wait(Blocker, fmt.Sprintf("%s. It ends when: %s", b["reason"], b["clear_condition"]), id(b))
		}
	}
}

// Integrated is the condition that a dependency can name. Several are joined by "; ", and all have to be met.
const Integrated = "PR integrated"

func (l *look) dependencies() {
	for _, d := range l.owned("work_item_dependency", l.out.Item) {
		on := id(d["prerequisite"])
		rec := l.record(on)
		for _, condition := range strings.Split(text(d["condition"]), "; ") {
			if lacks := l.condition(condition, rec); lacks != "" {
				l.wait(Dependency, fmt.Sprintf("%s has to be met by %s: %s", condition, on, lacks), id(d), on)
			}
		}
	}
}

// condition says what a prerequisite lacks for one condition.
func (l *look) condition(name string, rec object) string {
	state := text(rec["state"])
	switch {
	case name == Integrated && rec["kind"] == "work_item":
		if state == "CANCELLED" {
			return "it is CANCELLED, so the plan has to change"
		} else if state != "INTEGRATED" {
			return "it is " + state
		}
		return ""
	}
	return "nobody can judge this condition"
}

// given finds what the first attempt is given.
func (l *look) given() {
	for _, p := range l.owned("verification_plan", l.out.Item) {
		l.out.Plan = append(l.out.Plan, exact(p))
	}
	if !slices.ContainsFunc(l.out.Plan, func(r store.Ref) bool { return r.Kind == "verification_plan" }) {
		l.wait(Plan, "it has no verification plan")
	}
	l.out.Plan = append(l.out.Plan, exact(l.rec["delivery_baseline"]))
	branch, err := text(l.record(id(l.rec["implementation_envelope"]))["target"]), error(nil)
	if l.err == nil && l.Head != nil {
		l.out.Base, err = l.Head(l.ctx, l.v, id(l.rec["repository"]), branch)
		l.err = errors.Join(l.err, err)
	}
	if l.out.Base == "" {
		l.wait(Base, "nobody knows which commit its work begins on")
	}
}

// attempts holds a second attempt while the first may still write.
func (l *look) attempts() {
	for _, a := range l.owned("worker_attempt", l.out.Item) {
		if a["state"] != "TERMINATED" {
			l.wait(Attempt, fmt.Sprintf("%s is %s", id(a), a["state"]), id(a))
		}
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

func (l *look) owned(kind, by string) (out []object) {
	all, err := l.v.Owned(l.ctx, kind, by)
	l.err = errors.Join(l.err, err)
	for _, b := range all {
		out = append(out, l.read(b))
	}
	return out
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

func exact(v any) store.Ref {
	o, _ := v.(object)
	return store.Ref{Kind: text(o["kind"]), ID: id(v), Revision: number(o["revision"])}
}
