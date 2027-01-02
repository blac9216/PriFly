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
	"slices"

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

// The states of a target that needs a validation, the steps of a run, and what it can say about a target.
const (
	Pending   = "PENDING_VALIDATION"
	Failed    = "VALIDATION_FAILED"
	Validated = "VALIDATED"

	Queued      = "QUEUED"
	Running     = "RUNNING"
	Completed   = "COMPLETED"
	Interrupted = "INTERRUPTED"

	Pass  = "PASSED"
	Fail  = "FAILED"
	Block = "BLOCKED" // it couldn't be judged
)

// A refusal is one of these, or the store's: ErrStep, ErrReference. Nothing is saved then.
var (
	ErrTarget = errors.New("the target can't be run")
	ErrProof  = errors.New("the evidence doesn't show this")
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

// Result is what a run says about one of its targets. Only a failure needs Findings, by their IDs, and a pass can't have any.
type Result struct {
	Target   store.Ref   `json:"target"`
	Outcome  string      `json:"outcome"`
	Reason   string      `json:"reason,omitempty"`
	Evidence []store.Ref `json:"evidence,omitempty"`
	Findings []string    `json:"findings,omitempty"`
}

// Finish ends a running run with one result for each of its targets. Only a result for a target's current revision changes the
// target: a pass validates it, and a failure gives it the Findings that block it. Every other result is only kept with the run.
func (b *Book) Finish(ctx context.Context, command, run string, results []Result) error {
	return b.submit(ctx, command, RunType, []any{Completed, run, results}, func(v *store.View) (w store.Write, err error) {
		rec, err := record(ctx, v, run)
		if err == nil && rec["step"] != Running {
			err = fmt.Errorf("%s is %v: %w", run, rec["step"], store.ErrStep)
		}
		if err != nil {
			return w, err
		}
		targets, said := rec["targets"].([]any), []any{}
		if len(results) != len(targets) {
			return w, fmt.Errorf("%d results for %d targets: %w", len(results), len(targets), ErrProof)
		}
		for _, target := range targets {
			i := slices.IndexFunc(results, func(r Result) bool { return reflect.DeepEqual(plain(r.Target), target) })
			if i < 0 {
				return w, fmt.Errorf("no result for %v: %w", target, ErrProof)
			}
			r := results[i]
			checked, err := shown(ctx, v, rec, r)
			if err != nil {
				return w, fmt.Errorf("%s: %w", r.Target.ID, err)
			}
			one, blockers := plain(r).(map[string]any), []any{}
			for _, f := range r.Findings {
				blockers = append(blockers, map[string]any{"kind": "finding", "id": f})
			}
			if len(blockers) > 0 {
				one["findings"] = blockers
			}
			said = append(said, one)
			t, err := record(ctx, v, r.Target.ID)
			if err != nil {
				return w, err
			}
			if r.Outcome == Block || t["revision"] != target.(map[string]any)["revision"] {
				continue
			}
			if t["state"], t["evidence"] = Validated, one["evidence"]; r.Outcome == Fail {
				t["state"], t["blockers"] = Failed, blockers
			} else if i := slices.IndexFunc(t["scenarios"].([]any), func(s any) bool { return !checked[s.(string)] }); i >= 0 {
				return w, fmt.Errorf("%s: %q was not checked: %w", r.Target.ID, t["scenarios"].([]any)[i], ErrProof)
			}
			save(&w, t)
		}
		rec["step"], rec["results"] = Completed, said
		save(&w, rec)
		return w, nil
	})
}

// shown is what a result's evidence checked. All of it must be from this run's attempt, and about exactly this target revision and
// the run's code and configuration, and a pass needs some for each repository. What any of it skipped was not checked.
func shown(ctx context.Context, v *store.View, run map[string]any, r Result) (map[string]bool, error) {
	set, seen := run["version_set"].([]any), map[int]bool{}
	checked, skipped := map[string]bool{}, []string{}
	for _, ref := range r.Evidence {
		var e struct {
			Revision int64
			Origin   string
			Subject  struct {
				Repository, Commit, Tree any
				Targets                  []store.Ref `json:"validation_targets"`
			}
			Producer struct {
				Attempt any `json:"worker_attempt"`
			}
			Scope       struct{ Checks []string }
			Execution   struct{ Skipped []struct{ Check string } }
			Environment struct{ Configuration struct{ Digest any } }
		}
		if err := read(ctx, v, ref.ID, &e); err != nil {
			return nil, err
		}
		s := e.Subject
		code := map[string]any{"repository": s.Repository, "commit": s.Commit, "tree": s.Tree}
		i := slices.IndexFunc(set, func(one any) bool { return reflect.DeepEqual(one, code) })
		if i < 0 || e.Origin != "VALIDATION_RUN" || e.Revision != ref.Revision || !slices.Contains(s.Targets, r.Target) ||
			!reflect.DeepEqual(e.Producer.Attempt, run["attempt"]) || e.Environment.Configuration.Digest != run["configuration"].(map[string]any)["digest"] {
			return nil, fmt.Errorf("%s is about something else: %w", ref.ID, ErrProof)
		}
		seen[i] = true
		for _, c := range e.Scope.Checks {
			checked[c] = true
		}
		for _, c := range e.Execution.Skipped {
			skipped = append(skipped, c.Check)
		}
	}
	for _, c := range skipped {
		delete(checked, c)
	}
	switch {
	case r.Outcome == Pass && (len(seen) != len(set) || len(r.Findings) > 0):
		return nil, fmt.Errorf("a pass with evidence for %d of %d repositories and %d Findings: %w", len(seen), len(set), len(r.Findings), ErrProof)
	case r.Outcome == Fail && (len(r.Evidence) == 0 || len(r.Findings) == 0):
		return nil, fmt.Errorf("a failure needs evidence and a Finding: %w", ErrProof)
	}
	for _, id := range r.Findings {
		var f struct{ Blocks []store.Ref }
		if err := read(ctx, v, id, &f); err != nil {
			return nil, err
		} else if !slices.Contains(f.Blocks, r.Target) {
			return nil, fmt.Errorf("%s doesn't block this revision: %w", id, ErrProof)
		}
	}
	return checked, nil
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
	err = read(ctx, v, id, &rec)
	delete(rec, "provenance")
	return rec, err
}

// read decodes a record's current published revision, which has to be there.
func read(ctx context.Context, v *store.View, id string, into any) error {
	raw, found, err := v.Record(ctx, id)
	if err == nil && !found {
		err = ErrNone
	}
	if err == nil {
		err = decode(raw, into)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", id, err)
	}
	return nil
}

func decode(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber() // the writer takes no floating point
	return d.Decode(into)
}

// plain is v as it is in a decoded record.
func plain(v any) (out any) {
	raw, _ := json.Marshal(v)
	_ = decode(raw, &out)
	return out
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
