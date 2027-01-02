// Package scheduler says which Work Items may start, and what each other one waits for (D3 C8). It decides on saved records alone,
// and on what the functions of a Judge say. What nobody can say yet holds the work too.
package scheduler

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

type object = map[string]any

// ReadyType is the command type that makes a Work Item READY.
const ReadyType = "work_item.ready"

// Types are the commands of this package. Needs isn't declared, so each is published alone, after all that it relies on.
func Types() map[string]publication.Type { return map[string]publication.Type{ReadyType: {}} }

// ErrHeld says that a Work Item may not start, or not be READY. What it waits for is in the error.
var ErrHeld = errors.New("the Work Item is held")

// Why a Work Item is held.
const (
	State      = "state"       // it is past its start, or cancelled
	Release    = "release"     // no open execution release covers exactly this
	Dependency = "dependency"  // the named condition of a dependency isn't met
	Finding    = "finding"     // an open Finding blocks it, or what it rests on
	Blocker    = "blocker"     // a blocker of it is active
	Limits     = "limits"      // nothing is left for one more attempt
	Validation = "validation"  // a failed Validation Target isn't shown to be another's
	Plan       = "plan"        // what its first attempt has to be given isn't saved
	Collision  = "collision"   // work that isn't merged may change the same
	Attempt    = "attempt"     // an attempt of it hasn't ended, or its result has no verdict
	Place      = "place"       // no Route that is allowed has a free place
	Base       = "base commit" // nobody knows the target branch's commit
	Unready    = "not ready"   // nobody made it READY yet
)

// late are the reasons that only keep an attempt from starting. With one of them, a Work Item can be READY.
var late = []string{Collision, Attempt, Place, Base, Unready}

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
	// Its place in the order: a repair first, then as the owner released it, then as the plan lists it.
	repair   bool
	sequence int64
	place    int64
}

// Err is nil if it may start, or an ErrHeld that says what it waits for.
func (w Verdict) Err() error { return held(w.Item, w.Waits) }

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
	ctx    context.Context
	v      *store.View
	rec    object
	out    Verdict
	err    error
	failed []string            // the failed Validation Targets of its project
	fixes  bool                // it repairs one of them
	all    map[string][]object // what belongs to the project, read once for all its items
}

// Look says what a Work Item waits for. It looks at everything, so that the owner sees all of it at once.
func (j *Judge) Look(ctx context.Context, v *store.View, item string) (Verdict, error) {
	return j.look(ctx, v, item, map[string][]object{})
}

func (j *Judge) look(ctx context.Context, v *store.View, item string, all map[string][]object) (Verdict, error) {
	l := &look{Judge: j, ctx: ctx, v: v, out: Verdict{Item: item}, all: all}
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
	for _, step := range []func(){l.release, l.findings, l.blockers, l.dependencies, l.targets, l.given, l.conflicts, l.attempts} {
		if step(); l.err != nil {
			return l.out, l.err
		}
	}
	l.ask(Limits, l.Limits)
	l.ask(Place, l.Place)
	l.ask(Attempt, l.Verdict)
	if l.out.State == "PROPOSED" {
		l.wait(Unready, "it is PROPOSED, and only READY work may start")
	}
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
	l.out.sequence, l.out.place = r.Sequence, r.Place
}

// findings looks for open ones that block the item, or what it rests on. One that is linked to the item, because its work is to
// settle it, doesn't hold it. Nor do those that another repair is to settle, or that a failed target has: repairs don't wait for each
// other, because the target stays failed until all of them are merged. One that names the item itself always holds it.
func (l *look) findings() {
	rests := append([]string{l.out.Item, id(l.rec["delivery_baseline"]), id(l.rec["implementation_envelope"])}, ids(l.rec["requirements"])...)
	rests = append(append(rests, ids(l.rec["constraints"])...), ids(l.rec["validation_targets"])...)
	for _, r := range l.out.Plan {
		release := l.record(r.ID)
		rests = append(rests, r.ID, id(release["package"]), id(release["planning_record"]))
	}
	for _, t := range l.owned("validation_target", id(l.rec["project"])) {
		if t["state"] == "VALIDATION_FAILED" {
			l.failed = append(l.failed, id(t))
		}
	}
	of := []any{}
	for _, one := range rests {
		of = append(of, object{"id": one})
	}
	open, err := l.v.Blocking(l.ctx, of) // it adds the item's verification plan and dependencies
	own, wrong := l.v.Repairs(l.ctx, l.out.Item)
	l.err = errors.Join(l.err, err, wrong)
	settles := strings.Fields(own)
	for _, one := range settles { // whatever it is about, also what the item doesn't rest on
		if blocks := about(l.record(one)); len(blocks) > 0 {
			l.out.repair, l.fixes = true, l.fixes || common(blocks, l.failed)
		}
	}
	for _, one := range strings.Fields(open) {
		f := l.record(one)
		if !slices.Contains(settles, one) && (!l.out.repair || slices.Contains(about(f), l.out.Item) || !common(about(f), l.failed) && !linked(f, "work_item")) {
			l.wait(Finding, text(f["claim"]), id(f))
		}
	}
}

// about are the records that a Finding blocks. A later improvement doesn't block what it is about.
func about(f object) []string {
	if f["proposal"] == "FOLLOW_UP" {
		return ids(f["blocks"])
	}
	return append(ids(f["blocks"]), id(f["subject"]))
}

func common(a, b []string) bool {
	return slices.ContainsFunc(a, func(one string) bool { return slices.Contains(b, one) })
}

func linked(f object, kind string) bool {
	list, _ := f["links"].([]any)
	return slices.ContainsFunc(list, func(one any) bool { return one.(object)["kind"] == kind })
}

func (l *look) blockers() {
	for _, b := range l.owned("work_item_blocker", l.out.Item) {
		if b["state"] == "ACTIVE" {
			l.wait(Blocker, fmt.Sprintf("%s. It ends when: %s", b["reason"], b["clear_condition"]), id(b))
		}
	}
}

// The conditions that a dependency can name. Several are joined by "; ", and all have to be met.
const (
	Integrated = "PR integrated"
	Qualified  = "profile qualified"
	Validated  = "target validated"
)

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

// condition says what a prerequisite lacks for one condition. Being merged doesn't qualify a profile, and neither validates a target.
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
	case name == Qualified && rec["kind"] == "work_item":
		return "no record can say yet that a profile is qualified"
	case name == Validated && rec["kind"] == "validation_target":
		return unvalidated(rec)
	case name == Validated && rec["kind"] == "work_item":
		targets := ids(rec["validation_targets"])
		if len(targets) == 0 {
			return "it names no Validation Target"
		}
		for _, t := range targets {
			if lacks := unvalidated(l.record(t)); lacks != "" {
				return lacks
			}
		}
		return l.condition(Integrated, rec) // a target that passed before this was in it says nothing
	}
	return "nobody can judge this condition"
}

func unvalidated(target object) string {
	if state := text(target["state"]); state != "VALIDATED" && state != "NOT_REQUIRED" {
		return fmt.Sprintf("%s is %s", id(target), state)
	}
	return ""
}

// targets holds what a failed Validation Target may concern: work that names it, that names none, or that is built on such work. Work
// goes on that names only others, and so does every repair of a failed one.
func (l *look) targets() {
	if l.fixes {
		return
	}
	own, under := ids(l.rec["validation_targets"]), map[string]string{}
	if len(l.failed) > 0 {
		l.built(l.out.Item, under, map[string]bool{})
	}
	for _, failed := range l.failed {
		if len(own) == 0 {
			l.wait(Validation, failed+" failed, and nothing says whether this work concerns it", failed)
		} else if slices.Contains(own, failed) {
			l.wait(Validation, failed+" failed, and this work adds to it", failed)
		} else if on := under[failed]; on != "" {
			l.wait(Validation, fmt.Sprintf("%s failed, and this work is built on %s, which adds to it", failed, on), failed, on)
		}
	}
}

// built finds the targets of all that an item depends on, however far away.
func (l *look) built(item string, under map[string]string, seen map[string]bool) {
	for _, d := range l.owned("work_item_dependency", item) {
		on := id(d["prerequisite"])
		if seen[on] || !strings.HasPrefix(on, "wi_") {
			continue
		}
		seen[on] = true
		for _, t := range ids(l.record(on)["validation_targets"]) {
			under[t] = on
		}
		l.built(on, under, seen)
	}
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

// Next lists the READY Work Items of a project that may start, the first one first, and says of all others that haven't
// begun what they wait for.
func (j *Judge) Next(ctx context.Context, v *store.View, project string) (next, waits []Verdict, err error) {
	l := &look{ctx: ctx, v: v, all: map[string][]object{}}
	for _, rec := range l.owned("work_item", project) {
		if rec["state"] != "PROPOSED" && rec["state"] != "READY" {
			continue
		}
		w, e := j.look(ctx, v, id(rec), l.all)
		if err = errors.Join(err, e); e != nil {
			continue // one that can't be judged holds up no other
		}
		if w.State == "READY" && w.Err() == nil {
			next = append(next, w)
		} else {
			waits = append(waits, w)
		}
	}
	slices.SortStableFunc(next, func(a, b Verdict) int {
		if a.repair != b.repair {
			return map[bool]int{true: -1, false: 1}[a.repair]
		}
		return cmp.Or(cmp.Compare(a.sequence, b.sequence), cmp.Compare(a.place, b.place))
	})
	return next, waits, errors.Join(err, l.err)
}

// early says what keeps a Work Item from being READY.
func early(w Verdict) error {
	waits := slices.DeleteFunc(slices.Clone(w.Waits), func(r Reason) bool { return slices.Contains(late, r.Why) })
	if w.State == "READY" {
		waits = append(waits, Reason{Why: State, Detail: "it is READY"})
	}
	return held(w.Item, waits)
}

// Ready makes a Work Item READY, if the owner released it and nothing but a free place is missing. It is a save of its own. An ErrHeld saves nothing.
func (j *Judge) Ready(ctx context.Context, lane *publication.Lane, c store.Command, item string) (publication.Answer, error) {
	c.Type, c.TypeVersion, c.RequestDigest = ReadyType, 1, fmt.Sprintf("%x", sha256.Sum256([]byte(item)))
	return lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		w, err := j.Look(ctx, v, item)
		if err != nil {
			return store.Write{}, err
		}
		if err := early(w); err != nil {
			return store.Write{}, err
		}
		l := &look{ctx: ctx, v: v}
		rec := l.record(item)
		if l.err != nil {
			return store.Write{}, l.err
		}
		delete(rec, "provenance")
		to := store.Ref{Kind: "work_item", ID: item, Revision: number(rec["revision"]) + 1}
		rec["state"], rec["revision"] = "READY", to.Revision
		return store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: drawn("evt"), Type: ReadyType, TypeVersion: 1, Subject: to}}}, nil
	})
}

// ReadyAll makes each Work Item of a project READY that can be, in saves of their own. One that fails holds up no other.
func (j *Judge) ReadyAll(ctx context.Context, lane *publication.Lane, published *query.Snapshot, project, actor string) (err error) {
	var waits []Verdict
	err = published.Read(func(v *store.View) (err error) { _, waits, err = j.Next(ctx, v, project); return err })
	for _, w := range waits {
		if w.State != "PROPOSED" || early(w) != nil {
			continue
		}
		id := drawn("cmd")
		a, e := j.Ready(ctx, lane, store.Command{ID: id, Actor: actor, Correlation: id}, w.Item)
		if e == nil && a.Disposition != publication.Released {
			e = fmt.Errorf("making %s READY: %s", w.Item, a.Disposition)
		}
		if !errors.Is(e, ErrHeld) { // something changed since
			err = errors.Join(err, e)
		}
	}
	return err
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
	key := kind + " " + by
	if out, read := l.all[key]; read {
		return out
	}
	all, err := l.v.Owned(l.ctx, kind, by)
	l.err = errors.Join(l.err, err)
	for _, b := range all {
		out = append(out, l.read(b))
	}
	if l.all != nil && l.err == nil { // what couldn't be read isn't empty for the next item
		l.all[key] = out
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

func ids(v any) (out []string) {
	list, _ := v.([]any)
	for _, one := range list {
		out = append(out, id(one))
	}
	return out
}

func exact(v any) store.Ref {
	o, _ := v.(object)
	return store.Ref{Kind: text(o["kind"]), ID: id(v), Revision: number(o["revision"])}
}

func drawn(prefix string) string {
	var b [16]byte
	rand.Read(b[:]) // never fails: the program stops if the system gives no random bytes
	return prefix + "_" + hex.EncodeToString(b[:])
}
