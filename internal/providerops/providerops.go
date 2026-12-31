// Package providerops makes changes at a provider such as GitHub, at most once each. What a change is to be is saved
// first, as an obligation. Then it is armed, and only once that is published it may be sent. After that nobody knows
// that it was not sent, until its outcome is proved (C7).
package providerops

import (
	"bytes"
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

// The two command types, for the lane. Neither declares what it needs, so each publishes alone.
const (
	kind        = "provider_obligation"
	PrepareType = "provider.prepare"
	StepType    = "provider.step"
)

// Types is what the lane must know of them. A step goes on at the storage limit, so that no change stays unknown for that.
func Types() map[string]publication.Type {
	return map[string]publication.Type{PrepareType: {}, StepType: {Control: true}}
}

// The steps of an obligation. The last two prove its outcome, and free its conflict scope.
const (
	Prepared  = "PREPARED"
	Armed     = "SEND_ARMED"
	Unknown   = "UNKNOWN"
	Succeeded = "SUCCEEDED"
	Failed    = "FAILED"
)

// Whoever asks for something that is refused gets one of these, or store.ErrStep. Nothing is saved then, or sent.
var (
	ErrConflict   = errors.New("an obligation whose outcome is not proved holds this conflict scope")
	ErrGeneration = errors.New("a later generation has this obligation")
	ErrText       = errors.New("a text is not valid UTF-8, or a reason is missing")
)

// Operation is one change at a provider. It holds no secret: it is saved as it is.
type Operation struct {
	Profile  ProfileID `json:"profile"`
	Identity string    `json:"identity"` // as whom it is sent
	Target   string    `json:"target"`
	Conflict string    `json:"conflict"` // what no other obligation may touch meanwhile, compared letter by letter: a profile settles on one spelling
	Source   store.Ref `json:"source"`   // the record that authorizes it
	Payload  string    `json:"payload"`  // exactly what the profile sends
}

// ProfileID names one version of an operation profile.
type ProfileID struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
}

// Obligation is provider_obligation.1.json, without its provenance. Its ID is the marker by which a profile finds its effect.
type Obligation struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Revision      int64  `json:"revision"`
	Generation    int64  `json:"generation"`
	Operation
	PayloadDigest string `json:"payload_digest"`
	Step          string `json:"step"`
	ArmedBy       int64  `json:"armed_by,omitempty"`
	Unknown       string `json:"unknown,omitempty"`
	Evidence      string `json:"evidence,omitempty"`
}

// Book saves obligations.
type Book struct {
	Lane       *publication.Lane
	Published  *query.Snapshot
	Generation int64
	Actor      string
}

// Prepare saves an obligation, which holds its conflict scope from now on. The same command again gives the same one, and
// is refused if it asks for anything else. So is an operation with a text that JSON would change.
func (b *Book) Prepare(ctx context.Context, c store.Command, o Operation) (id string, err error) {
	asked, err := exact(o)
	if err != nil {
		return "", err
	}
	c.Type, c.TypeVersion, c.RequestDigest = PrepareType, 1, digest(string(asked))
	a, err := released(b.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		all, err := open(ctx, v)
		if err != nil {
			return store.Write{}, err
		}
		if i := slices.IndexFunc(all, func(other Obligation) bool { return other.Conflict == o.Conflict }); i >= 0 {
			return store.Write{}, fmt.Errorf("%s: %w", all[i].ID, ErrConflict)
		}
		return written(Obligation{Kind: kind, SchemaVersion: 1, ID: newID("pob"), Generation: b.Generation, Operation: o,
			PayloadDigest: digest(o.Payload), Step: Prepared})
	}))
	for _, r := range a.Changed {
		if r.Kind == kind {
			id = r.ID
		}
	}
	return id, err
}

// How the evidence begins of a change that had no effect though the provider didn't refuse it.
const (
	NeverArmed = "it was never armed: "
	Unsent     = "nothing was sent: " // something failed before the first byte
)

// Withdraw ends an obligation that was never armed. It is known to be unsent. The reason is saved.
func (b *Book) Withdraw(ctx context.Context, id, why string) error {
	if strings.TrimSpace(why) == "" {
		return ErrText
	}
	return b.step(ctx, id, func(_ *store.View, o *Obligation) error {
		if o.Step != Prepared {
			return store.ErrStep
		}
		o.Step, o.Evidence = Failed, NeverArmed+why
		return nil
	})
}

// Open is every published obligation whose outcome is not proved.
func (b *Book) Open(ctx context.Context) (out []Obligation, err error) {
	err = b.Published.Read(func(v *store.View) (err error) { out, err = open(ctx, v); return err })
	return out, err
}

// History is every obligation that a conflict scope had, the one that changed last first.
func History(ctx context.Context, v *store.View, conflict string) ([]Obligation, error) {
	return read(v.History(ctx, conflict))
}

// Record is one published obligation.
func Record(ctx context.Context, v *store.View, id string) (o Obligation, err error) {
	raw, found, err := v.Record(ctx, id)
	if err != nil || !found {
		return o, errors.Join(err, store.ErrStep)
	} else if err := json.Unmarshal(raw, &o); err != nil || o.Kind != kind {
		return o, errors.Join(err, store.ErrStep)
	}
	return o, nil
}

func open(ctx context.Context, v *store.View) ([]Obligation, error) { return read(v.Obligations(ctx)) }

func read(all [][]byte, err error) ([]Obligation, error) {
	out := make([]Obligation, len(all))
	for i, raw := range all {
		err = errors.Join(err, json.Unmarshal(raw, &out[i]))
	}
	return out, err
}

// step saves what how makes of an obligation. A generation before the one that prepared or armed it saves nothing.
func (b *Book) step(ctx context.Context, id string, how func(*store.View, *Obligation) error) error {
	c := store.Command{ID: newID("cmd"), Type: StepType, TypeVersion: 1, Actor: b.Actor, Correlation: id, RequestDigest: digest(id)}
	_, err := released(b.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		o, err := Record(ctx, v, id)
		if err != nil {
			return store.Write{}, err
		}
		if b.Generation < max(o.Generation, o.ArmedBy) {
			return store.Write{}, ErrGeneration
		}
		if err := how(v, &o); err != nil {
			return store.Write{}, err
		}
		return written(o)
	}))
	return err
}

// written is the write that saves o as its next revision.
func written(o Obligation) (w store.Write, err error) {
	o.Revision++
	b, err := exact(o)
	if err != nil {
		return w, err
	}
	var rec map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&rec); err != nil {
		return w, err
	}
	w.Records = []map[string]any{rec}
	w.Events = []store.Event{{ID: newID("evt"), Type: kind + ".saved", TypeVersion: 1, Subject: store.Ref{Kind: o.Kind, ID: o.ID, Revision: o.Revision}}}
	return w, nil
}

// exact is v as JSON, if that says exactly the same. JSON would change a text that is not valid UTF-8, and say nothing.
func exact[T comparable](v T) ([]byte, error) {
	b, err := json.Marshal(v)
	var back T
	if err = errors.Join(err, json.Unmarshal(b, &back)); err == nil && back != v {
		err = ErrText
	}
	return b, err
}

func released(a publication.Answer, err error) (publication.Answer, error) {
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("it is not published: %v", a.Disposition)
	}
	return a, err
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return prefix + "_" + hex.EncodeToString(v[:])
}
