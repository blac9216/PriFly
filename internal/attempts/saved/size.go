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

// limitName is the name that a Delivery Baseline's thresholds have for the change size limit, one in each unit.
const limitName = "change size limit"

// tooLarge is the blocker for a statement over the change size limit, or none. The plan may name the item as an
// exception, and an item needs only one such blocker at a time. A plan without a limit blocks too, because nothing then says
// that the size is allowed.
func tooLarge(ctx context.Context, v *store.View, s Statement) ([]change, error) {
	var item struct {
		Baseline  attempts.Ref               `json:"delivery_baseline"`
		Predicted struct{ Exception string } `json:"predicted_size"`
	}
	var baseline struct {
		Thresholds []struct {
			Name, Unit string
			Value      int64
		}
	}
	if err := current(ctx, v, s.WorkItem.ID, &item); err != nil {
		return nil, err
	} else if err := current(ctx, v, item.Baseline.ID, &baseline); err != nil || item.Predicted.Exception != "" {
		return nil, err
	}
	most := map[string]int64{}
	for _, t := range baseline.Thresholds {
		if t.Name == limitName {
			most[t.Unit] = t.Value
		}
	}
	lines, ok := most["net lines"]
	files, ok2 := most["files"]
	reason := "The plan doesn't limit both the net lines and the files of a change"
	if ok && ok2 {
		if s.Size.NetLines <= lines && s.Size.Files <= files {
			return nil, nil
		}
		reason = fmt.Sprintf("The change size limit is %d net lines and %d files", lines, files)
	}
	active, err := v.Blockers(ctx, s.WorkItem.ID)
	for _, raw := range active {
		var b struct{ Cause attempts.Ref }
		var cause Statement
		if err = whole(raw, err, &b); err == nil && b.Cause.Kind == s.Kind {
			err = current(ctx, v, b.Cause.ID, &cause)
		}
		if err != nil || cause.Type == s.Type {
			return nil, err
		}
	}
	return []change{{"work_item_blocker.opened", map[string]any{"kind": "work_item_blocker", "schema_version": 1, "id": "", "revision": 1, "work_item": s.WorkItem, "state": "ACTIVE",
		"reason": fmt.Sprintf("%s, and an attempt expects %d net lines in %d files.", reason, s.Size.NetLines, s.Size.Files), "cause": attempts.Ref{Kind: s.Kind, ID: s.ID, Revision: 1},
		"clear_condition": "A newer released plan that divides the Work Item. A higher limit in it counts for the pieces, not for this item."}}}, err
}

// current reads the current revision of a record that must be there.
func current(ctx context.Context, v *store.View, id string, to any) error {
	b, _, err := v.Record(ctx, id)
	return whole(b, err, to) // no bytes are no record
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
