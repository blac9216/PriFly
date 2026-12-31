package saved

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// statements is how many size statements one attempt may save. A Worker that learns more states
// the size again, and each statement is kept.
const statements = 8

// implementer is the role whose attempts state a size: no other one starts a Work Item's change.
const implementer = "implementer"

// Statement is attempt_report.1.json for a size statement, without what the writer adds.
type Statement struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Revision      int64  `json:"revision"`
	Type          string `json:"report_type"`
	Attempt       ref    `json:"worker_attempt"`
	Message       struct {
		Digest string `json:"digest"`
		Size   int    `json:"size"`
	} `json:"message"`
	WorkItem ref `json:"work_item"`
	Size     struct {
		NetLines int64    `json:"net_lines"`
		Files    int64    `json:"files"`
		Read     []string `json:"read"`
	} `json:"size"`
}

func stated(r record, s *results.SizeStatement, digest string, length int) (one Statement) {
	one = Statement{Kind: "attempt_report", SchemaVersion: 1, ID: newID("rpt"), Revision: 1, Type: "SIZE_STATEMENT", Attempt: r.Attempt, WorkItem: ref{"work_item", s.WorkItem}}
	one.Message.Digest, one.Message.Size = digest, length
	one.Size.NetLines, one.Size.Files, one.Size.Read = s.NetLines, s.Files, s.Read
	return one
}

// fits says why a statement that the rules accept can't be saved, or "".
func fits(ctx context.Context, v *store.View, r record, s *results.SizeStatement) (attempts.Reason, error) {
	if r.Role != implementer {
		return attempts.NotAllowed, nil
	} else if s.WorkItem != r.item {
		return attempts.Malformed, nil
	}
	saved, err := sizes(ctx, v, s.WorkItem, 0)
	n := 0
	for _, one := range saved {
		if one.Attempt == r.Attempt {
			n++
		}
	}
	if n >= statements {
		return attempts.TooMany, err
	}
	return "", err
}

func sizes(ctx context.Context, v *store.View, item string, since int64) ([]Statement, error) {
	raw, err := v.Sizes(ctx, item, since)
	out := make([]Statement, len(raw))
	for i := range raw {
		if err = whole(raw[i], err, &out[i]); err == nil && out[i].WorkItem.ID != item {
			err = fmt.Errorf("a size statement of %s is another record", item)
		}
	}
	return out, err
}

// Stated returns the last size statement that counts for a Work Item, whichever of its attempts made it, or nil. While
// there is none, the Worker may not change code. released is the sequence of the owner's last execution release that
// proposes the item, read from v too: a newer plan asks for a new size, so an attempt from before it states none.
func Stated(ctx context.Context, v *store.View, item string, released int64) (*Statement, error) {
	all, err := sizes(ctx, v, item, released)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	return &all[len(all)-1], nil
}

// sized is Status for a size statement.
func (k *Keeper) sized(ctx context.Context, attempt, command string) (reply attempts.Reply, known bool, err error) {
	var c struct {
		Type       string `json:"command_type"`
		Provenance struct {
			Attempt ref `json:"worker_attempt"`
		}
		Released struct{ Changed []attempts.Ref }
	}
	saved, found, err := k.Lane.Result(ctx, command)
	if err == nil && found {
		err = json.Unmarshal(saved.Result, &c)
	}
	if err != nil || c.Type != SizeType || c.Provenance.Attempt.ID != attempt || len(c.Released.Changed) == 0 {
		return reply, false, err
	}
	err = k.Published.Read(func(v *store.View) error {
		seq := v.Sequence()
		reply = attempts.Reply{Receipt: attempts.Receipt{Outcome: attempts.Released}, Command: command, Changed: &c.Released.Changed[0], // the event comes after it
			Sequence: &seq, Generation: k.Generation}
		if saved.Sequence > seq {
			reply.Outcome, reply.Changed, reply.Next = attempts.Unresolved, nil, again
		}
		return nil
	})
	return reply, err == nil, err
}

// NotJudged is what FirstCode says until the attempt's record has another value.
const NotJudged = "NOT_JUDGED"

// FirstCode says whether the attempt's first code checkpoint, or its frozen candidate if there was none, came
// after the item's size statement (AFTER_STATEMENT) or before it (BEFORE_STATEMENT), or that nobody judged it yet.
func (k *Keeper) FirstCode(ctx context.Context, attempt string) (is string, err error) {
	err = k.Published.Read(func(v *store.View) error {
		a, err := look(ctx, v, attempt)
		is = cmp.Or(a.FirstCode, NotJudged)
		return err
	})
	return is, err
}
