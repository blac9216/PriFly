package admission

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// AskType is the command type of what the owner is asked to release.
const AskType = "release.ask"

// askedFor is how long the owner may take to confirm it.
const askedFor = 15 * time.Minute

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
	Package string `json:"package"`
	Phase   string `json:"phase"`
	Budget  Budget `json:"budget"`
}

// Asked is the answer to an Ask.
type Asked struct {
	publication.Answer
	Action string // its ID, when it is saved
}

// Releaser saves the owner's phase releases. Only the owner's own door may reach it.
type Releaser struct {
	Lane      *publication.Lane
	Published *query.Snapshot
	Trusted   bundle.Profile
	Folder    string // for a package's files while they are checked
	Now       func() time.Time
	Spent     func(ctx context.Context, v *store.View, initiative string) (Budget, error) // under all its releases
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

// Ask checks the package again, and saves the exact action that the owner may confirm.
func (r *Releaser) Ask(ctx context.Context, c store.Command, ask Ask) (out Asked, err error) {
	raw, _ := json.Marshal(ask)
	c.Type, c.TypeVersion, c.RequestDigest = AskType, 1, fmt.Sprintf("%x", sha256.Sum256(raw))
	gate, err := r.gate(ctx, ask.Package)
	if err != nil {
		return out, err
	}
	out.Answer, err = r.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		rec, err := gate.action(ctx, v, ask)
		if err != nil {
			return refused(c, err)
		}
		spent, err := r.Spent(ctx, v, gate.b.Initiative)
		if err != nil {
			return store.Write{}, err
		}
		rec["id"], rec["spent"], rec["expires_at"] = newID("oac"), budget(spent), r.Now().Add(askedFor).UTC().Format(time.RFC3339)
		return saved("release.asked", rec), nil
	})
	if err != nil || out.Disposition != publication.Released {
		return out, err
	}
	out.Action = out.Changed[0].ID
	return out, nil
}

// action is the record of what ask would release, as things are in v, or a refusal.
func (g *gate) action(ctx context.Context, v *store.View, ask Ask) (object, error) {
	graph, err := g.check(ctx, v)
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
	return object{"kind": "owner_action", "schema_version": 1, "revision": 1, "action": "PHASE_RELEASE", "project": g.rec["project"], "initiative": g.b.Initiative,
		"package": object{"kind": "review_package", "id": g.rec["id"], "revision": g.rec["revision"]}, "source": g.rec["source"], "bundle": g.rec["bundle"], "planning_record": graph,
		"phase": ask.Phase, "scope": plan.Scope, "budget": budget(ask.Budget)}, nil
}

func budget(b Budget) object {
	return object{"attempts": json.Number(fmt.Sprint(b.Attempts)), "worker_minutes": json.Number(fmt.Sprint(b.Minutes))}
}
