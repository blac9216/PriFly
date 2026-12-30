package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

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

// ErrUnknown is an answer: asking the same again changes nothing.
var ErrUnknown = errors.New("this can't be asked")

// Ask asks for the first records of a kind.
type Ask struct {
	Kind  string `json:"kind"`
	State string `json:"state,omitempty"` // of a list, "" for all
}

// Answer is what published state says, and as of when. Without More, Rows are all.
type Answer struct {
	Sequence   int64 `json:"published_sequence"`
	Generation int64 `json:"generation"`
	Rows       []Row `json:"rows"`
	More       bool  `json:"more,omitempty"`
}

// Row is one record in short.
type Row struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	State    string `json:"state,omitempty"`
	What     string `json:"what,omitempty"` // its goal, role, condition, or capability
}

// Reader answers from the published copy alone.
type Reader struct {
	Published  *Snapshot
	Generation int64
}

// Ask answers one question. A refusal too has the sequence and the generation, and nothing else.
func (r *Reader) Ask(ctx context.Context, ask Ask) (out Answer, err error) {
	err = r.Published.Read(func(v *store.View) (err error) {
		out = Answer{Sequence: v.Sequence(), Generation: r.Generation, Rows: []Row{}}
		states, is := kinds[ask.Kind]
		if !is || ask.State != "" && !slices.Contains(states, ask.State) {
			return fmt.Errorf("%w: kind %q, state %q", ErrUnknown, ask.Kind, ask.State)
		}
		return r.page(ctx, v, ask, &out)
	})
	if err != nil {
		out = Answer{Sequence: out.Sequence, Generation: out.Generation}
	}
	return out, err
}

func (r *Reader) page(ctx context.Context, v *store.View, ask Ask, out *Answer) error {
	list, err := v.List(ctx, ask.Kind, ask.State, "", most+1)
	if err != nil {
		return err
	}
	for _, raw := range list[:min(len(list), most)] {
		one, err := row(raw)
		if err != nil {
			return err
		}
		out.Rows = append(out.Rows, one)
	}
	out.More = len(list) > most
	return nil
}

// row reads what every list shows of a record. Members of the same name mean different things in different kinds.
func row(raw []byte) (out Row, err error) {
	var rec struct {
		Kind, ID, State                   string
		Revision                          int64
		Goal, Role, Condition, Capability string
	}
	err = json.Unmarshal(raw, &rec)
	out = Row{Kind: rec.Kind, ID: rec.ID, Revision: rec.Revision, State: rec.State, What: rec.Goal + rec.Role + rec.Condition + rec.Capability}
	if err != nil {
		err = fmt.Errorf("a published record can't be read: %w", err)
	}
	return out, err
}
