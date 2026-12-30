package admission

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// The command types of a release: what the owner is asked, and what they confirm.
const AskType, ConfirmType = "release.ask", "release.confirm"

// askedFor is how long the owner may take to confirm what they were shown.
const askedFor = 15 * time.Minute

const execution = "EXECUTION"

// Budget is what a release allows. That of an execution release is the cap of its whole Initiative (P9).
type Budget struct {
	Attempts int64 `json:"attempts"`
	Minutes  int64 `json:"worker_minutes"`
}

func (b Budget) String() string {
	return fmt.Sprintf("%d attempts and %d Worker minutes", b.Attempts, b.Minutes)
}

// Ask is what the owner wants to release.
type Ask struct {
	Package  string `json:"package"`
	Phase    string `json:"phase"`
	Budget   Budget `json:"budget"`
	Replaces string `json:"replaces,omitempty"` // an open release of the same Initiative
}

// Asked is the answer to an Ask: what to show the owner, and what they type to confirm it.
type Asked struct {
	publication.Answer
	Action, Text, Digest, Phrase string
}

// Confirmed is the answer to a confirmation.
type Confirmed struct {
	publication.Answer
	Release string // its ID, when it is saved
}

// Releaser saves the owner's phase releases. Only the owner's own door may reach it.
type Releaser struct {
	Lane      *publication.Lane
	Published *query.Snapshot
	Trusted   bundle.Profile
	Folder    string // for a package's files while they are checked
	Now       func() time.Time
	Spent     func(ctx context.Context, v *store.View, initiative string) (Budget, error) // under all its releases
	Desk      *attention.Desk
	Actor     string     // Factory's own, which raises and closes the questions
	mu        sync.Mutex // one package's question changes at a time
}

// Release is one that the owner confirmed, as it is saved.
type Release struct {
	ID      string
	Phase   string
	Package string
	Budget  Budget
	Open    bool // no other one has replaced it
}

// Releases lists an Initiative's releases, the last confirmed first. Those that a bundle brought are history,
// and aren't among them.
func Releases(ctx context.Context, v *store.View, initiative string) (out []Release, err error) {
	list, replaced, err := v.Releases(ctx, initiative)
	for _, b := range list {
		var r struct {
			ID, Phase string
			Package   struct{ ID string }
			Budget    Budget
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		out = append(out, Release{r.ID, r.Phase, r.Package.ID, r.Budget, !replaced[r.ID]})
	}
	return out, err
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

func saved(kind string, rec object) store.Write {
	return store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: newID("evt"), Type: kind, TypeVersion: 1, Subject: store.Ref{Kind: text(rec["kind"]), ID: text(rec["id"]), Revision: 1}}}}
}

// Ask checks the package again, and saves the exact action that the owner may confirm. The package's open question then
// names that action, and no other.
func (r *Releaser) Ask(ctx context.Context, c store.Command, ask Ask) (out Asked, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	raw, _ := json.Marshal(ask)
	c.Type, c.TypeVersion, c.RequestDigest = AskType, 1, fmt.Sprintf("%x", sha256.Sum256(raw))
	gate, err := r.gate(ctx, ask.Package)
	if err != nil {
		return out, err
	}
	return r.freeze(ctx, c, gate, askedFor, func(*store.View) (Ask, string, error) { return ask, "", nil })
}

// freeze saves the action that ask gives, for the owner to confirm within a time, and raises the question with it.
func (r *Releaser) freeze(ctx context.Context, c store.Command, gate *gate, within time.Duration, ask func(*store.View) (Ask, string, error)) (out Asked, err error) {
	out.Answer, err = r.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		what, of, err := ask(v)
		if err != nil {
			return refused(c, err)
		}
		rec, err := gate.action(ctx, v, what)
		if err != nil {
			return refused(c, err)
		}
		spent, err := r.Spent(ctx, v, gate.b.Initiative)
		if err != nil {
			return store.Write{}, err
		}
		rec["id"], rec["spent"], rec["expires_at"] = newID("oac"), budget(spent), r.Now().Add(within).UTC().Format(time.RFC3339)
		if of != "" {
			rec["budget_basis"] = of
		}
		if err := gate.show(ctx, v, rec); err != nil {
			return store.Write{}, err
		}
		return saved("release.asked", rec), nil
	})
	if err != nil || out.Disposition != publication.Released {
		return out, err
	}
	if err := r.read(ctx, out.Changed[0].ID, &out); err != nil {
		return out, err
	}
	if gate.rec["producer"] == nil { // only a running release's budget comes this far, and nobody known can ask about it
		return out, r.settle(ctx, text(gate.rec["id"]))
	}
	var due bool // a repeated command finds a question that has moved on, or one that a stop left out. Settle ends one that no longer holds
	if err = r.Published.Read(func(v *store.View) (err error) {
		due, err = v.Unasked(ctx, text(gate.rec["id"]), out.Action)
		return err
	}); err != nil || !due {
		return out, err
	}
	return out, r.raise(ctx, gate, &attention.Action{Action: attention.Ref{Kind: "owner_action", ID: out.Action}, Digest: out.Digest})
}

// Show is an action that is saved already, if an open question asks for it.
func (r *Releaser) Show(ctx context.Context, action string) (out Asked, err error) {
	if err := r.read(ctx, action, &out); err != nil {
		return out, err
	}
	return out, r.Published.Read(func(v *store.View) error {
		rec, err := current(ctx, v, action)
		if err != nil {
			return err
		}
		return asksFor(ctx, v, text(at(rec, "package", "id")), action, out.Digest)
	})
}

// asksFor fails if the package's open question doesn't ask for exactly this action.
func asksFor(ctx context.Context, v *store.View, pkg, action, digest string) error {
	i, err := attention.Open(v.Attention(ctx, question(pkg)))
	if err != nil && !errors.Is(err, attention.ErrNoItem) {
		return err
	} else if i.OwnerAction == nil || i.OwnerAction.Action.ID != action || i.OwnerAction.Digest != digest {
		return stale("the package's open question doesn't ask for %s", bundle.Quote(action))
	}
	return nil
}

func (r *Releaser) read(ctx context.Context, action string, out *Asked) error {
	return r.Published.Read(func(v *store.View) error {
		rec, err := current(ctx, v, action)
		out.Action, out.Text, out.Digest, out.Phrase = action, text(rec["shown"]), text(rec["shown_digest"]), text(rec["phrase"])
		return err
	})
}

// Confirm saves the release that action is of. digest is of what the owner was shown, and typed is what they typed.
// Everything is worked out again: if it isn't what was shown any more, nothing is released.
func (r *Releaser) Confirm(ctx context.Context, c store.Command, action, digest, typed string) (out Confirmed, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	raw, _ := json.Marshal([]string{action, digest, typed})
	c.Type, c.TypeVersion, c.RequestDigest = ConfirmType, 1, fmt.Sprintf("%x", sha256.Sum256(raw))
	var pkg string
	err = r.Published.Read(func(v *store.View) error {
		rec, err := current(ctx, v, action)
		pkg = text(at(rec, "package", "id"))
		return err
	})
	if err != nil {
		return out, err
	}
	gate, err := r.gate(ctx, pkg)
	if err != nil {
		return out, err
	}
	out.Answer, err = r.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		rec, err := gate.confirmed(ctx, v, c, action, digest, typed, r.Now())
		if err != nil {
			return refused(c, err)
		}
		return saved("release.confirmed", rec), nil
	})
	if err != nil || out.Disposition != publication.Released {
		return out, err
	}
	out.Release = out.Changed[0].ID
	_ = r.settle(ctx, pkg) // it closes the question. If that fails, the next Settle does it
	return out, nil
}

// confirmed is the release that the owner confirms.
func (g *gate) confirmed(ctx context.Context, v *store.View, c store.Command, action, digest, typed string, now time.Time) (object, error) {
	old, err := current(ctx, v, action)
	if err != nil {
		return nil, err
	} else if old["kind"] != "owner_action" {
		return nil, invalid("there is no request %s", bundle.Quote(action))
	}
	if digest != old["shown_digest"] || typed != old["phrase"] {
		return nil, invalid("this confirms something else than request %s", action)
	}
	rec, err := g.again(ctx, v, old, now)
	if err != nil {
		return nil, err
	}
	if g.rec["producer"] != nil { // else the owner asked for a running release's budget, and there is no question
		if err := asksFor(ctx, v, text(g.rec["id"]), action, digest); err != nil {
			return nil, err
		}
	}
	out := object{"kind": "phase_release", "schema_version": 1, "id": newID("phr"), "revision": 1, "limitations": []any{}, "baselines": []any{},
		"owner_action": exact(store.Ref{Kind: "owner_action", ID: action, Revision: 1}), "confirmation": object{"by": c.Actor, "at": now.UTC().Format(time.RFC3339), "locator": c.ID}}
	for _, name := range []string{"project", "initiative", "package", "planning_record", "phase", "scope", "budget", "replaces"} {
		if rec[name] != nil {
			out[name] = rec[name]
		}
	}
	return out, nil
}

// again works out a saved action again. It fails if the time to confirm it is over, or if it isn't what was shown any more.
func (g *gate) again(ctx context.Context, v *store.View, old object, now time.Time) (object, error) {
	if ends, err := time.Parse(time.RFC3339, text(old["expires_at"])); err != nil || !now.Before(ends) {
		return nil, stale("request %s ended at %s", old["id"], old["expires_at"])
	}
	ask := Ask{Package: text(at(old, "package", "id")), Phase: text(old["phase"]), Budget: budgetOf(old["budget"]), Replaces: text(at(old, "replaces", "id"))}
	rec, err := g.action(ctx, v, ask)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"id", "spent", "expires_at", "budget_basis", "package"} { // what is spent, or another evaluation, changes nothing that is released
		rec[name] = old[name]
	}
	if err := g.show(ctx, v, rec); err != nil {
		return nil, err
	} else if rec["shown"] != old["shown"] {
		return nil, stale("request %s shows what is no longer so", old["id"])
	}
	return rec, nil
}

// action is the record of what ask would release, as things are in v, or a refusal.
func (g *gate) action(ctx context.Context, v *store.View, ask Ask) (object, error) {
	all, err := Releases(ctx, v, g.b.Initiative)
	if err != nil {
		return nil, err
	}
	open := slices.DeleteFunc(all, func(r Release) bool { return !r.Open || r.Phase != ask.Phase })
	i := slices.IndexFunc(open, func(r Release) bool { return r.ID == ask.Replaces })
	graph, err := g.check(ctx, v, i >= 0 && open[i].Package == g.rec["id"])
	if err != nil {
		return nil, err
	}
	if ask.Phase != g.rec["proposed_release"] {
		return nil, invalid("the package proposes %s, and not %s", g.rec["proposed_release"], bundle.Quote(ask.Phase))
	}
	if ask.Budget.Attempts < 1 || ask.Budget.Minutes < 1 {
		return nil, invalid("a release needs a budget of at least one attempt and one Worker minute")
	}
	var plan struct{ Scope string } // as the package has it: a later plan may have brought a newer revision
	revision, _ := graph["revision"].(json.Number).Int64()
	b, err := v.Revision(ctx, store.Ref{Kind: "planning_record", ID: text(graph["id"]), Revision: revision})
	if err = errors.Join(err, json.Unmarshal(b, &plan)); err != nil {
		return nil, err
	}
	rec := object{"kind": "owner_action", "schema_version": 1, "revision": 1, "action": "PHASE_RELEASE", "project": g.rec["project"], "initiative": g.b.Initiative,
		"package": object{"kind": "review_package", "id": g.rec["id"], "revision": g.rec["revision"]}, "source": g.rec["source"], "bundle": g.rec["bundle"], "planning_record": graph,
		"phase": ask.Phase, "scope": plan.Scope, "budget": budget(ask.Budget)}
	switch {
	case ask.Replaces != "" && i < 0:
		return nil, invalid("%s is no open %s release of this Initiative", bundle.Quote(ask.Replaces), ask.Phase)
	case i >= 0:
		rec["replaces"] = exact(store.Ref{Kind: "phase_release", ID: ask.Replaces, Revision: 1})
	case slices.ContainsFunc(open, func(r Release) bool { return r.Package == g.rec["id"] }):
		return nil, invalid("the package is released already: replace that release")
	case ask.Phase == execution && len(open) > 0 && open[0].Budget != ask.Budget:
		return nil, invalid("the Initiative's cap is %s, and this says %s: to change the cap, name the release to replace", open[0].Budget, ask.Budget)
	}
	return rec, nil
}

// show writes into rec what the owner is shown of it, and what they are to type.
func (g *gate) show(ctx context.Context, v *store.View, rec object) error {
	all, err := Releases(ctx, v, text(rec["initiative"]))
	if err != nil {
		return err
	}
	var b strings.Builder
	line := func(name, format string, args ...any) {
		fmt.Fprintf(&b, "%-17s"+format+"\n", append([]any{name + ":"}, args...)...)
	}
	src, bnd, now := rec["source"].(object), rec["bundle"].(object), budgetOf(rec["budget"])
	line("Release", "%s, asked for as %s", rec["phase"], rec["id"])
	line("Project", "%s, Initiative %s", at(rec, "project", "id"), rec["initiative"])
	line("Package", "%s revision %v", at(rec, "package", "id"), at(rec, "package", "revision"))
	line("Its file", "%s revision %v, SHA-256 %s", src["id"], src["revision"], src["digest"])
	line("Its bundle", "%s revision %v, SHA-256 %s", bnd["id"], bnd["revision"], bnd["digest"])
	if g.rec["producer"] != nil {
		line("Made by", "%s", strconv.Quote(text(g.rec["producer"]))) // whole, and on one line
	} else {
		line("Made by", "not known: %s", strconv.Quote(text(g.rec["unknown_producer"])))
	}
	line("Scope", "%s", strconv.Quote(text(rec["scope"])))
	line("Budget", "%s", now)
	if of := text(rec["budget_basis"]); of != "" {
		line("Its basis", "PriFly's own proposal, and nobody's decision yet: %s", of)
	}
	if rec["phase"] == execution {
		line("Spent already", "%s, under all releases of this Initiative", budgetOf(rec["spent"]))
		first := true
		for _, r := range all {
			if !r.Open || r.Phase != execution {
				continue
			}
			if first {
				line("Cap", "%s now, %s after this", r.Budget, now)
			}
			if first = false; r.ID == at(rec, "replaces", "id") {
				line("Replaces", "%s, of package %s", r.ID, r.Package)
			} else {
				line("Also holds for", "%s, of package %s", r.ID, r.Package)
			}
		}
	} else if old := at(rec, "replaces", "id"); old != nil {
		line("Replaces", "%s", old)
	}
	if changed, err := g.changes(ctx, v, text(rec["phase"])); err != nil {
		return err
	} else if changed != "" {
		line("Changed", "%s", changed)
	}
	line("Confirm before", "%s", rec["expires_at"])
	rec["shown"] = b.String()
	rec["shown_digest"] = fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))
	rec["phrase"] = fmt.Sprintf("release %s %s", rec["phase"], text(rec["shown_digest"])[:8])
	return nil
}

func budget(b Budget) object {
	return object{"attempts": json.Number(fmt.Sprint(b.Attempts)), "worker_minutes": json.Number(fmt.Sprint(b.Minutes))}
}

func budgetOf(v any) (b Budget) {
	raw, _ := json.Marshal(v)
	_ = json.Unmarshal(raw, &b) // the schema has two whole numbers here
	return b
}
