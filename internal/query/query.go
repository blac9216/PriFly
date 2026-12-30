package query

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/blac9216/PriFly/internal/store"
)

// most is how many records one page has.
const most = 50

// kinds are what can be asked for, with the states that each may be in.
var kinds = map[string][]string{
	"work_item":         {"PROPOSED", "READY", "IMPLEMENTING", "IN_REVIEW", "ACCEPTED", "MERGE_PENDING", "INTEGRATED", "CANCELLED"},
	"worker_attempt":    {"ADMITTED", "RUNNING", "DRAINING", "TERMINATED"},
	"attention_item":    {"OPEN", "CLOSED"},
	"validation_target": {"NOT_REQUIRED", "PENDING_VALIDATION", "VALIDATION_FAILED", "VALIDATED"},
}

// These errors are answers: asking the same again changes nothing.
var (
	ErrUnknown = errors.New("this can't be asked")
	ErrNone    = errors.New("nothing published of this kind has this ID")
	ErrRestart = errors.New("this list can't go on: start it again")
)

// Ask asks for one record by its ID, or else for a page of its kind.
type Ask struct {
	Kind  string `json:"kind"`
	ID    string `json:"id,omitempty"`
	State string `json:"state,omitempty"` // of a list, "" for all
	After string `json:"after,omitempty"` // the Next of the page before
}

// Answer is what published state says, and as of when. Next is "" on the last page.
type Answer struct {
	Sequence   int64           `json:"published_sequence"`
	Generation int64           `json:"generation"`
	Rows       []Row           `json:"rows"`
	Next       string          `json:"next,omitempty"`
	Record     json.RawMessage `json:"record,omitempty"` // whole, of one that was asked for by its ID
	Links      []Links         `json:"links,omitempty"`  // and what has to do with it
}

// Links are records of one sort: Total in all, and the last saved of them.
type Links struct {
	Relation string `json:"relation"`
	Total    int    `json:"total"`
	Rows     []Row  `json:"rows"`
}

// Row is one record in short.
type Row struct {
	Kind     string     `json:"kind"`
	ID       string     `json:"id"`
	Revision int64      `json:"revision"`
	State    string     `json:"state,omitempty"`
	What     string     `json:"what,omitempty"`   // its goal, role, condition, capability, claim or origin
	Reason   []string   `json:"reason,omitempty"` // for the state
	Source   string     `json:"source,omitempty"`
	Urgency  string     `json:"urgency,omitempty"`
	Scope    []Ref      `json:"scope,omitempty"`
	Raised   *time.Time `json:"first_raised_at,omitempty"`
	Age      *int64     `json:"age_seconds,omitempty"`
	Evidence []Ref      `json:"evidence,omitempty"`
}

// Ref names a record.
type Ref struct {
	Kind     string `json:"kind,omitempty"`
	ID       string `json:"id,omitempty"`
	Revision int64  `json:"revision,omitempty"`
}

// Reader answers from the published copy alone.
type Reader struct {
	Published  *Snapshot
	Generation int64
	Now        func() time.Time
}

// cursor is where a list goes on, and in which one.
type cursor struct {
	Sequence, Generation int64
	Kind, State, After   string
}

// Ask answers one question. A refusal too has the sequence and the generation, and nothing else.
func (r *Reader) Ask(ctx context.Context, ask Ask) (out Answer, err error) {
	err = r.Published.Read(func(v *store.View) (err error) {
		out = Answer{Sequence: v.Sequence(), Generation: r.Generation, Rows: []Row{}}
		states, is := kinds[ask.Kind]
		if !is || ask.State != "" && (ask.ID != "" || !slices.Contains(states, ask.State)) || ask.After != "" && ask.ID != "" {
			return fmt.Errorf("%w: kind %q, ID %q, state %q", ErrUnknown, ask.Kind, ask.ID, ask.State)
		}
		if ask.ID != "" {
			return r.detail(ctx, v, ask, &out)
		}
		return r.page(ctx, v, ask, &out)
	})
	if err != nil {
		out = Answer{Sequence: out.Sequence, Generation: out.Generation}
	}
	return out, err
}

func (r *Reader) page(ctx context.Context, v *store.View, ask Ask, out *Answer) error {
	at := cursor{out.Sequence, out.Generation, ask.Kind, ask.State, ""}
	if ask.After != "" {
		var c cursor
		raw, err := base64.RawURLEncoding.DecodeString(ask.After)
		if err != nil || json.Unmarshal(raw, &c) != nil {
			return fmt.Errorf("%w: this is no place in a list", ErrRestart)
		}
		at.After = c.After
		if _, found, err := v.Record(ctx, c.After); err != nil {
			return err
		} else if c != at || !found {
			return fmt.Errorf("%w: it began at sequence %d, generation %d, kind %q and state %q", ErrRestart, c.Sequence, c.Generation, c.Kind, c.State)
		}
	}
	list, err := v.List(ctx, ask.Kind, ask.State, at.After, most+1)
	if err != nil {
		return err
	}
	ids := []string{}
	for _, raw := range list[:min(len(list), most)] {
		one, err := r.row(raw)
		if err != nil {
			return err
		}
		out.Rows, ids = append(out.Rows, one), append(ids, one.ID)
	}
	if len(list) > most {
		at.After = ids[most-1]
		raw, _ := json.Marshal(at)
		out.Next = base64.RawURLEncoding.EncodeToString(raw)
	}
	links, err := v.Links(ctx, []string{"blocker", "evidence"}, ids, most)
	if err != nil {
		return err
	}
	for _, l := range links {
		if err := r.explain(&out.Rows[slices.Index(ids, l.Of)], l); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reader) detail(ctx context.Context, v *store.View, ask Ask, out *Answer) error {
	raw, found, err := v.Record(ctx, ask.ID)
	if err != nil {
		return err
	}
	var rec struct{ Kind string }
	if err = json.Unmarshal(raw, &rec); !found || err == nil && rec.Kind != ask.Kind { // before the rest is read, which has other forms in other kinds
		return fmt.Errorf("%w: %s %q", ErrNone, ask.Kind, ask.ID)
	}
	one, err := r.row(raw)
	if err != nil {
		return err
	}
	links, err := v.Links(ctx, []string{"blocker", "prerequisite", "attempt", "finding", "evidence", "earlier"}, []string{ask.ID}, most)
	if err != nil {
		return err
	}
	for _, l := range links {
		other, err := r.row(l.Record)
		if err := errors.Join(err, r.explain(&one, l)); err != nil {
			return err
		}
		if n := len(out.Links); n == 0 || out.Links[n-1].Relation != l.Relation {
			out.Links = append(out.Links, Links{Relation: l.Relation, Total: l.Total})
		}
		last := &out.Links[len(out.Links)-1]
		last.Rows = append(last.Rows, other)
	}
	out.Rows, out.Record = []Row{one}, raw
	return nil
}

// explain adds to a record's row why it waits and what proves it.
func (r *Reader) explain(one *Row, l store.Link) error {
	other, err := r.row(l.Record)
	switch l.Relation {
	case "blocker":
		one.Reason = append(one.Reason, other.What)
	case "evidence":
		if ref := (Ref{Kind: other.Kind, ID: other.ID, Revision: other.Revision}); !slices.Contains(one.Evidence, ref) { // an attempt names its own
			one.Evidence = append(one.Evidence, ref)
		}
	}
	return err
}

// row reads what is shown of a record. Members of the same name mean different things in different kinds.
func (r *Reader) row(raw []byte) (out Row, err error) {
	var rec struct {
		Kind, ID, State, Treatment, Source, Urgency      string
		Revision                                         int64
		Goal, Role, Condition, Capability, Claim, Origin string
		Reason, Basis                                    string
		Result                                           string `json:"terminal_result"`
		Closed, Cancellation, Deferral                   struct{ Reason string }
		Raised                                           time.Time `json:"first_raised_at"`
		Evidence                                         []Ref
		Scope                                            json.RawMessage // an attempt has text
		Parts                                            map[string]struct{ Evidence []Ref }
	}
	err = json.Unmarshal(raw, &rec)
	out = Row{Kind: rec.Kind, ID: rec.ID, Revision: rec.Revision, State: rec.State + rec.Treatment, What: rec.Goal + rec.Role + rec.Condition + rec.Capability + rec.Claim + rec.Origin, Evidence: rec.Evidence}
	switch rec.Kind {
	case "work_item_blocker":
		out.What = rec.Reason
	case "attention_item":
		age := max(0, int64(r.Now().Sub(rec.Raised).Seconds())) // the clock may be behind
		out.Source, out.Urgency, out.Raised, out.Age, out.Evidence = rec.Source, rec.Urgency, &rec.Raised, &age, rec.Parts["what_happened"].Evidence
		err = errors.Join(err, json.Unmarshal(rec.Scope, &out.Scope))
	}
	for _, why := range []string{rec.Result, rec.Cancellation.Reason, rec.Basis, rec.Deferral.Reason, rec.Closed.Reason} {
		if why != "" {
			out.Reason = append(out.Reason, why)
		}
	}
	if err != nil {
		err = fmt.Errorf("a published record can't be read: %w", err)
	}
	return out, err
}
