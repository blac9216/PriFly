// Package validation keeps the Validation Runs: which exact revision of a target one is testing, and how far it is. Only a run
// of exactly that revision can say anything about it.
package validation

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

// RunType is the command that saves a step of a run.
const RunType = "validation.run"

// Types is what the lane must know of them. A command waits for an earlier one that may be about the same target, so every type
// that changes a target or a run belongs into each list.
func Types() map[string]publication.Type {
	return map[string]publication.Type{RunType: {Needs: []string{RunType}}}
}

// The state of a target that waits for its validation, and the steps of a run that are saved here.
const (
	Pending     = "PENDING_VALIDATION"
	Queued      = "QUEUED"
	Running     = "RUNNING"
	Interrupted = "INTERRUPTED"
)

// A refusal is one of these, or the store's: ErrStep, ErrReference. Nothing is saved then.
var (
	ErrTarget = errors.New("the target can't be run")
	ErrNone   = errors.New("there is no such record")
)

// Book saves what becomes of the runs.
type Book struct {
	Lane      *publication.Lane
	Published *query.Snapshot
	Actor     string
}

// Queue saves a run of exactly these revisions of targets. They have to be the current ones and pending, with the same project,
// integrated code and configuration, and no other run of one of them may still go on, so that two never say different things
// about the same code. contract is the JSON of everything else that was fixed for the run, and is saved with it.
func (b *Book) Queue(ctx context.Context, command string, targets []store.Ref, contract []byte) error {
	sum := digest(contract)
	return b.submit(ctx, command, RunType, []any{Queued, targets, sum}, func(v *store.View) (w store.Write, err error) {
		rec := map[string]any{"kind": "validation_run", "schema_version": 1, "id": newID("vrn"), "revision": json.Number("0"), "step": Queued,
			"contract": map[string]any{"digest": sum, "size": len(contract), "media_type": "application/json", "location": "sqlite:artifact_blob/" + sum,
				"access": "Factory", "requirement": "REQUIRED", "retention": "for as long as the run's record"}}
		if len(targets) == 0 || !json.Valid(contract) {
			return w, fmt.Errorf("a run needs a target, and a contract in JSON: %w", ErrTarget)
		}
		refs := []any{}
		for _, ref := range targets {
			t, err := record(ctx, v, ref.ID)
			if err != nil {
				return w, err
			}
			set, _ := t["version_set"].([]any)
			if t["state"] != Pending || len(set) == 0 || fmt.Sprint(t["revision"]) != fmt.Sprint(ref.Revision) {
				return w, fmt.Errorf("%s in revision %d: revision %v is %v with %d versions: %w", ref.ID, ref.Revision, t["revision"], t["state"], len(set), ErrTarget)
			}
			if run, err := v.Testing(ctx, ref); err != nil {
				return w, err
			} else if run != "" {
				return w, fmt.Errorf("%s has the run %s that goes on: %w", ref.ID, run, ErrTarget)
			}
			for _, what := range []string{"project", "version_set", "configuration"} {
				if has, ok := rec[what]; ok && !reflect.DeepEqual(has, t[what]) {
					return w, fmt.Errorf("%s has another %s: %w", ref.ID, what, ErrTarget)
				}
				rec[what] = t[what]
			}
			refs = append(refs, map[string]any{"kind": "validation_target", "id": ref.ID, "revision": ref.Revision})
		}
		rec["targets"], w.Bodies = refs, [][]byte{contract}
		save(&w, rec)
		return w, nil
	})
}

// Testing is the run of exactly this target revision that is queued or running, or "" if there is none. Whoever queued it finds it here.
func (b *Book) Testing(ctx context.Context, target store.Ref) (run string, err error) {
	err = b.Published.Read(func(v *store.View) (err error) { run, err = v.Testing(ctx, target); return err })
	return run, err
}

// Start says which Worker Attempt carries out a run.
func (b *Book) Start(ctx context.Context, command, run, attempt string) error {
	return b.change(ctx, command, run, Running, "attempt", map[string]any{"kind": "worker_attempt", "id": attempt})
}

// Interrupt ends a run that did not finish. It says nothing about the product, so its targets stay as they are.
func (b *Book) Interrupt(ctx context.Context, command, run, reason string) error {
	return b.change(ctx, command, run, Interrupted, "reason", reason)
}

// change saves the next step of a run that goes on, and the member that it adds. The store knows which one may follow.
func (b *Book) change(ctx context.Context, command, run, step, member string, value any) error {
	return b.submit(ctx, command, RunType, []any{step, run, value}, func(v *store.View) (w store.Write, err error) {
		rec, err := record(ctx, v, run)
		if err == nil && rec["step"] != Queued && rec["step"] != Running {
			err = fmt.Errorf("%s is %v: %w", run, rec["step"], store.ErrStep)
		}
		if err == nil {
			rec["step"], rec[member] = step, value
			save(&w, rec)
		}
		return w, err
	})
}

// submit runs one command, and is without an error only if what it saves is published. asked is all that its caller asked for.
func (b *Book) submit(ctx context.Context, command, kind string, asked []any, decide publication.Decide) error {
	raw, err := json.Marshal(asked)
	if err != nil {
		return err
	}
	a, err := b.Lane.Submit(ctx, store.Command{ID: command, Type: kind, TypeVersion: 1, Actor: b.Actor, Correlation: command, RequestDigest: digest(raw)}, decide)
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("%s is not published: %v", command, a.Disposition)
	}
	return err
}

// record is a record's current published revision, without its provenance.
func record(ctx context.Context, v *store.View, id string) (rec map[string]any, err error) {
	raw, found, err := v.Record(ctx, id)
	if err == nil && !found {
		err = ErrNone
	}
	if err == nil {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber() // the writer takes no floating point
		err = d.Decode(&rec)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	delete(rec, "provenance")
	return rec, nil
}

// save adds the next revision of rec to a write.
func save(w *store.Write, rec map[string]any) {
	n, _ := rec["revision"].(json.Number).Int64()
	rec["revision"] = n + 1
	about := store.Ref{Kind: rec["kind"].(string), ID: rec["id"].(string), Revision: n + 1}
	w.Records = append(w.Records, rec)
	w.Events = append(w.Events, store.Event{ID: newID("evt"), Type: about.Kind + ".saved", TypeVersion: 1, Subject: about})
}

func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return fmt.Sprintf("%s_%x", prefix, v)
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
