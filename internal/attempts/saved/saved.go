// Package saved keeps the bindings of Worker Attempts and their size statements, and accepts each
// attempt's one final result. The rules are package attempts's, and the publication lane makes them hold when
// messages come at once: a result is decided on the published state, while nothing else is pending.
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
	"slices"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// The command types, for the lane.
const (
	BindType      = "attempt.bind"
	AcceptType    = "attempt.accept_result"
	SizeType      = "attempt.state_size"
	MisformedType = "attempt.refuse_form" // always rejected: it saves what was wrong, and counts
)

// Types is what the lane must know of them. A message that is rejected is not stored: whether it
// comes again and is accepted then is decided anew. Results of several attempts may share a group, but each only counts
// for what its attempt published before. The others are gates, so each publishes alone.
func Types() map[string]publication.Type {
	ends := publication.Type{Control: true} // else no attempt could be stopped or cleaned up at the storage limit
	return map[string]publication.Type{BindType: {}, ClaimType: {}, StepType: ends, CancelType: ends, EndType: ends, MisformedType: {},
		AcceptType: {Needs: []string{BindType, ClaimType, StepType, CancelType, EndType, MisformedType}, ForgetsRejections: true}, SizeType: {ForgetsRejections: true}}
}

// ErrNotResult is returned for an authenticated message of which nothing is saved.
var ErrNotResult = errors.New("the message is neither a final result nor a size statement")

// ErrNotSaved is returned for a message that could not be decided in time, because the lane was
// not free. It was neither accepted nor refused, and its sender sends the same bytes again.
var ErrNotSaved = errors.New("the message is not saved, and not refused")

// Keeper saves bindings and accepts results.
type Keeper struct {
	Lane       *publication.Lane
	Published  *query.Snapshot
	Generation int64 // Factory's current one
	Actor      string
	Now        func() time.Time
	// Wrong says what is wrong with the form of a result's body, or "" if nothing is. It says nothing
	// about whether the work is right. Without it no form is checked here.
	Wrong func(attempts.Message) string

	mu       sync.Mutex
	arrived  map[string][]note // by attempt
	received map[string]int    // by attempt, how many messages wait for their answer
}

func (k *Keeper) wrong(m attempts.Message) string {
	if k.Wrong == nil {
		return ""
	}
	return k.Wrong(m)
}

// repairs is how often an attempt may hand in its result again because of its form (P9).
const repairs = 2

// errKnown stops a command that would save nothing new.
var errKnown = errors.New("known already")

// misformed saves that a result had a wrong form, once for each different one, and answers its sender. A restart
// gives no new repairs, because what counts is what is saved. This waits for the lane, as a result does.
func (k *Keeper) misformed(ctx context.Context, attempt, by string, presented, raw []byte, m attempts.Message, wrong string, running bool) (reply attempts.Reply, why attempts.Reason, err error) {
	sum := digestOf(raw)
	c := store.Command{ID: newID("cmd"), Type: MisformedType, TypeVersion: 1, Actor: k.Actor, Attempt: attempt, Route: by, Correlation: m.Run, RequestDigest: sum}
	var d attempts.Decision
	left := 0
	a, err := k.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		if _, d, err = k.decide(ctx, v, attempt, presented, raw, k.Now(), running, 0); err != nil {
			return store.Write{}, err
		}
		before, err := v.Requests(ctx, MisformedType, attempt)
		if err != nil {
			return store.Write{}, err
		}
		known := slices.Contains(before, sum)
		if left = repairs + 1 - len(before); known || d.Message == nil {
			return store.Write{}, errKnown
		} else if left <= 0 {
			d.Message, d.Why = nil, attempts.NoRepairs
			return store.Write{}, errKnown
		}
		left--
		return store.Write{Rejected: &store.Rejection{Reason: "UNSUPPORTED_SCHEMA", Detail: "a result had a wrong form", NextAction: todo(left)},
			Events: []store.Event{{ID: newID("evt"), Type: "attempt.form_refused", TypeVersion: 1, Subject: store.Ref{Kind: "command_result", ID: c.ID, Revision: 1}}}}, nil
	})
	if errors.Is(err, errKnown) {
		err = k.Published.Read(func(v *store.View) error { a.Sequence = v.Sequence(); return nil })
	} else if err == nil && a.Disposition == publication.Unresolved {
		err = ErrNotSaved
	}
	if err != nil {
		return attempts.Reply{}, "", err
	}
	reply = attempts.Reply{Receipt: d.Receipt, Command: m.CommandID, Sequence: &a.Sequence, Generation: k.Generation}
	if d.Message == nil {
		reply.Outcome, reply.Reason = attempts.Rejected, d.Why
		return reply, d.Why, nil
	}
	// What is wrong may quote the Worker, so only the Worker gets it, and it isn't saved.
	reply.Receipt = attempts.Receipt{Outcome: attempts.Rejected, Reason: attempts.Malformed}
	reply.Wrong, reply.Next = wrong, todo(left)
	return reply, attempts.Malformed, nil
}

func todo(left int) string {
	if left == 0 {
		return "stop: no repair is left, and no other result is taken"
	}
	return fmt.Sprintf("correct the form alone, not the facts, and send the result with a new command ID; repairs left: %d", left)
}

// Spent reports whether an attempt has used up its repairs. It can't give a result any more, so the controller ends it.
func (k *Keeper) Spent(ctx context.Context, attempt string) (spent bool, err error) {
	err = k.Published.Read(func(v *store.View) (err error) { spent, err = used(ctx, v, attempt); return err })
	return spent, err
}

func used(ctx context.Context, v *store.View, attempt string) (bool, error) {
	before, err := v.Requests(ctx, MisformedType, attempt)
	return len(before) > repairs, err
}

func digestOf(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

// note is when the message with this digest first came.
type note struct {
	digest [sha256.Size]byte
	at     time.Time
}

// remembered is of how many results of one attempt it is kept when they first came, if they could
// have been accepted then. A result waits for the lane as long as the storage fails, and must not
// be late for that. It is kept in memory only, so a restart forgets it. When there are 64, each
// takes 64 bytes: a digest, a time, and its share of the room that the list keeps free. The
// attempt's own entry in the map comes on top, once for all of them.
const remembered = 64

// again is what the sender of an unresolved result does.
const again = "send the same bytes again, or ask for the status of this command; never make a new command ID"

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
	Result        *result            `json:"result,omitempty"`

	by, item string // the attempt's Route and Work Item, which are not in this record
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

type result struct {
	Command ref    `json:"command"`
	Digest  string `json:"digest"`
	Size    int    `json:"size"`
}

// Bind saves b as its attempt's binding; kind is what kind of record b's subject is. The secret
// is valid once that is released. The same command again gives the first answer for the same
// binding, and publication.ErrConflict for another: Bind sets c's request digest from b.
func (k *Keeper) Bind(ctx context.Context, c store.Command, kind string, b attempts.Binding) (publication.Answer, error) {
	r := bound(kind, b)
	c.Type, c.TypeVersion, c.RequestDigest = BindType, 1, digest(r)
	return k.Lane.Submit(ctx, c, func(*store.View) (store.Write, error) { return written(nil, change{"attempt_binding.bound", r}) })
}

func bound(kind string, b attempts.Binding) record {
	return record{Kind: "attempt_binding", SchemaVersion: 1, Revision: 1, Attempt: ref{"worker_attempt", b.Attempt}, Run: b.Run,
		Generation: b.Generation, Role: b.Role, Job: b.Job, Subject: subject{kind, b.Subject}, Manifests: b.Manifests, Expires: b.Expires.UTC(), Allowed: b.Allowed,
		SecretDigest: hex.EncodeToString(b.SecretDigest[:])}
}

// digest is of a request's content. What can't be encoded is refused when it is written.
func digest(request ...any) string {
	b, _ := json.Marshal(request)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// change is a new revision of a record, and the event that names it. A record without an ID gets a new one.
type change struct {
	event string
	rec   any
}

// prefixes are of the records that are made here.
var prefixes = map[string]string{"attempt_binding": "atb", "attempt_launch": "lch"}

// written is the write that saves the changes, all of them or none.
func written(bodies [][]byte, changes ...change) (store.Write, error) {
	w := store.Write{Bodies: bodies}
	for _, c := range changes {
		b, err := json.Marshal(c.rec)
		if err != nil {
			return store.Write{}, err
		}
		rec, err := members(b)
		if err != nil {
			return store.Write{}, err
		}
		subject := store.Ref{Kind: rec["kind"].(string), ID: rec["id"].(string)}
		if subject.ID == "" {
			subject.ID = newID(prefixes[subject.Kind])
			rec["id"] = subject.ID
		}
		subject.Revision, _ = rec["revision"].(json.Number).Int64()
		w.Records = append(w.Records, rec)
		w.Events = append(w.Events, store.Event{ID: newID("evt"), Type: c.event, TypeVersion: 1, Subject: subject})
	}
	return w, nil
}

// members decodes a record, and keeps its numbers as they are written.
func members(b []byte) (rec map[string]any, err error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	err = d.Decode(&rec)
	return rec, err
}

func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return prefix + "_" + hex.EncodeToString(v[:])
}

var schemas = sync.OnceValues(store.RecordSchemas)

// whole reads a record that the store gave into to. One that is incomplete is an error, because
// what is missing would read as a zero.
func whole(raw []byte, err error, to any) error {
	s, e := schemas()
	if err = errors.Join(err, e); err == nil {
		err = s.ValidateRecord(raw)
	}
	if err == nil {
		err = json.Unmarshal(raw, to)
	}
	return err
}

// load returns the published binding of an attempt.
func load(ctx context.Context, v *store.View, attempt string) (r record, b attempts.Binding, found bool, err error) {
	raw, found, err := v.Binding(ctx, attempt)
	if err == nil && !found {
		return r, b, false, nil
	}
	if err = whole(raw, err, &r); err == nil && (r.Kind != "attempt_binding" || r.Attempt.ID != attempt) {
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

// looked is what counts here of an attempt's record.
type looked struct {
	ID           string
	Route        ref
	WorkItem     ref `json:"work_item"` // empty if the attempt is for something else
	State        string
	Cancellation json.RawMessage
	SupersededBy json.RawMessage `json:"superseded_by"`
}

// open says whether the attempt still takes a result. One that is draining, ended, cancelled or superseded does not,
// whenever the result came.
func (a looked) open() bool {
	return (a.State == "ADMITTED" || a.State == "RUNNING") && a.Cancellation == nil && a.SupersededBy == nil
}

func look(ctx context.Context, v *store.View, attempt string) (a looked, err error) {
	raw, _, err := v.Record(ctx, attempt)
	if err = whole(raw, err, &a); err == nil && a.ID != attempt { // an ID also says the kind
		err = errors.New("it is another's")
	}
	if err != nil { // also if there is none
		err = fmt.Errorf("the record of %s: %w", attempt, err)
	}
	return a, err
}

// decide applies the rules to one message, on the published state.
func (k *Keeper) decide(ctx context.Context, v *store.View, attempt string, presented, raw []byte, now time.Time, running bool, progress int64) (record, attempts.Decision, error) {
	r, b, found, err := load(ctx, v, attempt)
	if err != nil || !found {
		return r, attempts.Decision{Receipt: attempts.Receipt{Outcome: attempts.Rejected, Reason: attempts.Refused}, Why: "binding"}, err
	}
	a, err := look(ctx, v, attempt)
	r.by, r.item = a.Route.ID, a.WorkItem.ID
	s := attempts.State{Now: now, Generation: k.Generation, Running: running && a.open(), Progress: progress}
	if r.Result != nil { // the lane answers the same command again, so only another one comes here
		s.Earlier = []attempts.Answer{{CommandID: r.Result.Command.ID, Kind: attempts.Result, Receipt: attempts.Receipt{Outcome: attempts.Released}}}
	}
	return r, attempts.Decide(b, presented, raw, s), err
}

// Arrived notes that a result came, before anybody asks whether its attempt runs.
func (k *Keeper) Arrived(ctx context.Context, attempt string, presented, raw []byte) error {
	_, _, err := k.arrive(ctx, attempt, presented, raw)
	return err
}

// arrive judges a message on the published state, also for a caller that is out of time, and
// notes a result that would be accepted. If it finds that the attempt has a published result, it
// drops the notes, whatever the answer to the message is.
func (k *Keeper) arrive(ctx context.Context, attempt string, presented, raw []byte) (by string, d attempts.Decision, err error) {
	k.mu.Lock() // also while it reads, so that no note comes after the notes were dropped
	defer k.mu.Unlock()
	now := k.Now()
	err = k.Published.Read(func(v *store.View) (err error) {
		r, dec, err := k.decide(context.WithoutCancel(ctx), v, attempt, presented, raw, now, true, 0)
		by, d = r.by, dec
		if r.Result != nil {
			delete(k.arrived, attempt)
		}
		return err
	})
	if err != nil || d.Message == nil || d.Message.Kind != attempts.Result || k.wrong(*d.Message) != "" {
		return by, d, err
	}
	if _, noted := k.first(attempt, d.Digest); !noted && len(k.arrived[attempt]) < remembered {
		if k.arrived == nil {
			k.arrived = map[string][]note{}
		}
		k.arrived[attempt] = append(k.arrived[attempt], note{d.Digest, now})
	}
	return by, d, nil
}

// first returns when a result first came, if that is noted. Its caller holds k.mu.
func (k *Keeper) first(attempt string, digest [sha256.Size]byte) (at time.Time, noted bool) {
	for _, n := range k.arrived[attempt] {
		if n.digest == digest {
			return n.at, true
		}
	}
	return at, false
}

// since is the time to judge a result by: that of its arrival, if it was noted.
func (k *Keeper) since(attempt string, digest [sha256.Size]byte) time.Time {
	now := k.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	if at, noted := k.first(attempt, digest); noted {
		return at
	}
	return now
}

// Accept answers the message raw, sent with the secret presented, for an attempt: a result, or
// progress with a size statement. running says whether the attempt runs, and progress is the latest
// progress number that is known. When ctx ends first, the outcome is unresolved if the message is
// saved, and ErrNotSaved if it isn't. A storage failure never rejects a result: it is judged by
// the moment it first arrived. why is the controller's own reason for a rejection.
func (k *Keeper) Accept(ctx context.Context, attempt string, presented, raw []byte, running bool, progress int64) (reply attempts.Reply, why attempts.Reason, err error) {
	defer k.Received(attempt)()
	by, d, err := k.arrive(ctx, attempt, presented, raw)
	if err != nil {
		return attempts.Reply{}, "", err
	}
	// Whether a message is authentic depends on its binding alone, which never changes. Every
	// other reason may be out of date: the same message can be pending.
	if d.Receipt.Reason == attempts.Refused {
		return attempts.Reply{Receipt: d.Receipt}, d.Why, nil
	}
	var m attempts.Message
	_ = json.Unmarshal(raw, &m) // without its length or its form it is refused below
	size, bad := results.ParseSize(m)
	if d.Receipt.Reason == attempts.TooLarge || d.Receipt.Reason == attempts.Malformed || bad != nil {
		if bad != nil {
			d.Why, d.Receipt = "size_statement", attempts.Receipt{Outcome: attempts.Rejected, Reason: attempts.Malformed}
		}
		var seq int64
		err := k.Published.Read(func(v *store.View) error { seq = v.Sequence(); return nil })
		return attempts.Reply{Receipt: d.Receipt, Sequence: &seq, Generation: k.Generation}, d.Why, err
	} else if m.Kind != attempts.Result && size == nil {
		return attempts.Reply{}, "", ErrNotResult
	}
	if size == nil && d.Message != nil {
		if wrong := k.wrong(*d.Message); wrong != "" {
			return k.misformed(ctx, attempt, by, presented, raw, m, wrong, running)
		}
	}
	typ, kind := AcceptType, "attempt_binding"
	if size != nil {
		typ, kind = SizeType, "attempt_report"
	}
	sum := sha256.Sum256(raw)
	c := store.Command{ID: m.CommandID, Type: typ, TypeVersion: 1, Actor: k.Actor, Attempt: attempt, Route: by, Correlation: m.Run, RequestDigest: hex.EncodeToString(sum[:])}
	a, err := k.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		r, d, err := k.decide(ctx, v, attempt, presented, raw, k.since(attempt, sum), running, progress)
		if err == nil && d.Message != nil && size != nil {
			d.Receipt.Reason = fits(r, size)
			if d.Why = d.Receipt.Reason; d.Why == "" {
				return written([][]byte{raw}, change{"attempt_report.size_stated", stated(r, size, c.RequestDigest, len(raw))})
			}
		}
		if err != nil {
			return store.Write{}, err
		} else if d.Message == nil || size != nil {
			why = d.Why
			return store.Write{Rejected: &store.Rejection{Reason: string(d.Receipt.Reason)}}, nil
		}
		if spent, err := used(ctx, v, attempt); err != nil {
			return store.Write{}, err
		} else if spent {
			why = attempts.NoRepairs
			return store.Write{Rejected: &store.Rejection{Reason: string(why)}}, nil
		}
		r.Revision, r.Result = 2, &result{ref{"command_result", m.CommandID}, c.RequestDigest, len(raw)}
		return written([][]byte{raw}, change{"attempt_binding.result_accepted", r})
	})
	// A result may have been published since arrive looked. If this can't tell, a later call will.
	_, _ = k.Ended(context.WithoutCancel(ctx), attempt)
	reply = attempts.Reply{Command: m.CommandID, Sequence: &a.Sequence, Generation: a.Generation}
	switch {
	case errors.Is(err, publication.ErrConflict):
		err = k.Published.Read(func(v *store.View) error { a.Sequence = v.Sequence(); return nil })
		reply.Receipt, reply.Generation = attempts.Receipt{Outcome: attempts.Rejected, Reason: attempts.Conflict}, k.Generation
		return reply, attempts.Conflict, err
	case err != nil:
		return attempts.Reply{}, "", err
	case a.Disposition == publication.Declined:
		reply.Receipt = attempts.Receipt{Outcome: attempts.Rejected, Reason: attempts.Reason(a.Rejection.Reason)}
		return reply, why, nil
	case a.Disposition == publication.Unresolved:
		if saved, err := k.Lane.Saved(context.WithoutCancel(ctx), c); err != nil {
			return attempts.Reply{}, "", err // nobody knows
		} else if !saved {
			return attempts.Reply{}, "", ErrNotSaved
		}
		reply.Receipt, reply.Next = attempts.Receipt{Outcome: attempts.Unresolved}, again
		return reply, "", nil
	}
	reply.Receipt = attempts.Receipt{Outcome: attempts.Released}
	for _, r := range a.Changed {
		if r.Kind == kind {
			reply.Changed = &attempts.Ref{Kind: r.Kind, ID: r.ID, Revision: r.Revision}
		}
	}
	return reply, "", nil
}

// Load returns the published binding of an attempt, and whether it has one. A secret whose
// binding is not published proves nothing.
func (k *Keeper) Load(ctx context.Context, attempt string) (b attempts.Binding, found bool, err error) {
	err = k.Published.Read(func(v *store.View) (err error) { _, b, found, err = load(ctx, v, attempt); return err })
	return b, found, err
}

// Taken returns the command ID of the attempt's saved result, published or not, or "".
func (k *Keeper) Taken(ctx context.Context, attempt string) (command string, err error) {
	group, _, _ := k.Lane.Pending() // first, or one that is published meanwhile is in neither
	var r record
	err = k.Published.Read(func(v *store.View) (err error) { r, _, _, err = load(ctx, v, attempt); return err })
	if r.Result != nil {
		return r.Result.Command.ID, err
	}
	for _, id := range group.Commands {
		var c struct{ Released struct{ Changed []ref } }
		s, _, e := k.Lane.Result(ctx, id) // if it isn't there, nobody knows yet whether it is saved
		err = errors.Join(err, e, json.Unmarshal(s.Result, &c))
		if err != nil || slices.Contains(c.Released.Changed, ref{r.Kind, r.ID}) { // only a result changes a published binding
			return id, err
		}
	}
	return "", err
}

// Status is the answer that a saved result has now, by its command ID, and whether it is known. The
// caller authenticates the sender first. Another attempt's command is not known.
func (k *Keeper) Status(ctx context.Context, attempt, command string) (reply attempts.Reply, known bool, err error) {
	if saved, err := k.Taken(ctx, attempt); err != nil || saved != command {
		return reply, false, err
	}
	err = k.Published.Read(func(v *store.View) error {
		r, _, _, err := load(ctx, v, attempt)
		seq := v.Sequence()
		reply = attempts.Reply{Command: command, Sequence: &seq, Generation: k.Generation}
		if r.Result != nil {
			reply.Outcome, reply.Changed = attempts.Released, &attempts.Ref{Kind: r.Kind, ID: r.ID, Revision: r.Revision}
		} else {
			reply.Outcome, reply.Next = attempts.Unresolved, again
		}
		return err
	})
	return reply, err == nil, err
}

// Ended reports whether the attempt has a published result. If so, it also drops the attempt's
// notes. The controller must call it for each attempt that ends: if no message comes after the
// result is published, nothing else drops them.
func (k *Keeper) Ended(ctx context.Context, attempt string) (ended bool, err error) {
	err = k.Published.Read(func(v *store.View) error { r, _, _, err := load(ctx, v, attempt); ended = r.Result != nil; return err })
	if ended {
		k.mu.Lock()
		defer k.mu.Unlock()
		delete(k.arrived, attempt)
	}
	return ended, err
}
