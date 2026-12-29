// Package saved keeps the bindings of Worker Attempts in the database. What a binding means is
// package attempts's.
package saved

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// BindType is the command type that saves a binding.
const BindType = "attempt.bind"

// Types is what the lane must know of this package's command types. This one declares no need,
// so it publishes alone.
func Types() map[string]publication.Type { return map[string]publication.Type{BindType: {}} }

// Keeper saves and loads bindings.
type Keeper struct {
	Lane      *publication.Lane
	Published *query.Snapshot
}

// record is attempt_binding.1.json, without what the writer adds.
type record struct {
	Kind          string             `json:"kind"`
	SchemaVersion int                `json:"schema_version"`
	ID            string             `json:"id"`
	Revision      int64              `json:"revision"`
	Attempt       ref                `json:"attempt"`
	Run           string             `json:"run"`
	Generation    int64              `json:"generation"`
	Role          string             `json:"role"`
	Job           string             `json:"job"`
	Subject       subject            `json:"subject"`
	Manifests     attempts.Manifests `json:"manifests"`
	Expires       time.Time          `json:"expires"`
	Allowed       []attempts.Kind    `json:"allowed"`
	SecretDigest  string             `json:"secret_digest"`
}

// subject is the message's subject with its kind, by which the writer checks that it is stored.
type subject struct {
	Kind string `json:"kind"`
	attempts.Subject
}

type ref struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Bind saves b as its attempt's binding; kind is what kind of record b's subject is. The secret
// is valid once that is released. The same command again gives the first answer for the same
// binding, and publication.ErrConflict for another: Bind sets c's request digest from b.
func (k *Keeper) Bind(ctx context.Context, c store.Command, kind string, b attempts.Binding) (publication.Answer, error) {
	r := record{Kind: "attempt_binding", SchemaVersion: 1, Revision: 1, Attempt: ref{"worker_attempt", b.Attempt}, Run: b.Run,
		Generation: b.Generation, Role: b.Role, Job: b.Job, Subject: subject{kind, b.Subject}, Manifests: b.Manifests, Expires: b.Expires.UTC(), Allowed: b.Allowed,
		SecretDigest: hex.EncodeToString(b.SecretDigest[:])}
	request, _ := json.Marshal(r) // all but the record's ID, which is new each time. write returns the error
	c.Type, c.TypeVersion, c.RequestDigest, r.ID = BindType, 1, fmt.Sprintf("%x", sha256.Sum256(request)), newID("atb")
	return k.Lane.Submit(ctx, c, func(*store.View) (store.Write, error) { return r.write("attempt_binding.bound") })
}

// write is the write that saves r, with one event that names it.
func (r record) write(event string) (store.Write, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return store.Write{}, err
	}
	var rec map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	err = d.Decode(&rec)
	return store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: newID("evt"), Type: event, TypeVersion: 1,
		Subject: store.Ref{Kind: r.Kind, ID: r.ID, Revision: r.Revision}}}}, err
}

func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return prefix + "_" + hex.EncodeToString(v[:])
}

var schemas = sync.OnceValues(store.RecordSchemas)

// load returns the published binding of an attempt.
func load(ctx context.Context, v *store.View, attempt string) (r record, b attempts.Binding, found bool, err error) {
	raw, found, err := v.Binding(ctx, attempt)
	if err == nil && !found {
		return r, b, false, nil
	}
	s, e := schemas()
	if err = errors.Join(err, e); err == nil {
		err = s.ValidateRecord(raw) // also that nothing is missing, which would read as a zero
	}
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}
	if err == nil && (r.Kind != "attempt_binding" || r.Attempt.ID != attempt) {
		err = errors.New("its record is another's")
	}
	if err != nil {
		return r, b, false, fmt.Errorf("the binding of %s: %w", attempt, err)
	}
	b = attempts.Binding{Identity: attempts.Identity{Attempt: r.Attempt.ID, Run: r.Run, Generation: r.Generation, Role: r.Role, Job: r.Job,
		Subject: r.Subject.Subject, Manifests: r.Manifests}, Expires: r.Expires, Allowed: r.Allowed}
	_, err = hex.Decode(b.SecretDigest[:], []byte(r.SecretDigest))
	return r, b, err == nil, err
}

// Load returns the published binding of an attempt, and whether it has one. A secret whose
// binding is not published proves nothing.
func (k *Keeper) Load(ctx context.Context, attempt string) (b attempts.Binding, found bool, err error) {
	err = k.Published.Read(func(v *store.View) (err error) { _, b, found, err = load(ctx, v, attempt); return err })
	return b, found, err
}
