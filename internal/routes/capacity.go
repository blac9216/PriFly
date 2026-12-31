package routes

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// ObserveType is the command that saves what was seen of an account.
const ObserveType = "capacity.observe"

// Types is what the lane has to know of it.
func Types() map[string]publication.Type {
	return map[string]publication.Type{ObserveType: {Needs: []string{ObserveType}}}
}

// Seen is what somebody saw of an account at one moment.
type Seen struct {
	Account string
	State   string // "AVAILABLE" or "EXHAUSTED"
	Source  string // "OWNER" or "HARNESS"
	At      time.Time
	Until   time.Time // when it is reset, or zero: nobody knows
	Detail  string
}

// Observe adds s to w, which the caller saves under ObserveType. It refuses a look that isn't later than the one that is saved.
func Observe(ctx context.Context, v *store.View, w *store.Write, s Seen) error {
	n, rec, err := saved(ctx, v, s.Account)
	if err != nil {
		return err
	}
	revision := json.Number("0")
	if rec == nil {
		n.ID = candidate.NewID("cap")
		w.Names = append(w.Names, n)
	} else if revision = rec["revision"].(json.Number); !s.At.After(moment(rec, "observed_at")) {
		return fmt.Errorf("something as late is known of %s already: it was seen at %s", s.Account, rec["observed_at"])
	}
	rec = map[string]any{"kind": "capacity", "schema_version": 1, "id": n.ID, "revision": revision, "account": s.Account, "state": s.State,
		"source": s.Source, "observed_at": s.At.UTC().Format(time.RFC3339Nano), "detail": s.Detail}
	if !s.Until.IsZero() {
		rec["until"] = s.Until.UTC().Format(time.RFC3339Nano)
	}
	candidate.Save(w, rec)
	return nil
}

// saved finds an account's record by the account's name. It is nil if nobody has looked.
func saved(ctx context.Context, v *store.View, account string) (n store.Name, rec map[string]any, err error) {
	if n, _, err = v.Named(ctx, "capacity "+account, 1); err == nil && n.ID != "" {
		rec, err = candidate.Record(ctx, v, n.ID)
	}
	return n, rec, err
}

// moment is a time of a record, or zero if it has none.
func moment(rec map[string]any, key string) time.Time {
	s, _ := rec[key].(string)
	t, _ := time.Parse(time.RFC3339, s) // its schema has checked the form
	return t
}

// quota says what is known of an account now. Its error says that it is used up: a candidate.ErrBusy, or an ErrNotYet if nobody
// knows until when. After its reset nothing is known.
func (c Chooser) quota(ctx context.Context, v *store.View, account string) (is string, used, err error) {
	_, rec, err := saved(ctx, v, account)
	if err != nil || rec == nil {
		return "UNKNOWN: nobody has looked", nil, err
	}
	until, seen := moment(rec, "until"), fmt.Sprintf("at %s, says %s", rec["observed_at"], rec["source"])
	switch {
	case !until.IsZero() && !c.Now().Before(until):
		return fmt.Sprintf("UNKNOWN: it was reset at %s", rec["until"]), nil, nil
	case rec["state"] != "EXHAUSTED":
		return "AVAILABLE " + seen, nil, nil
	case until.IsZero():
		return "", fmt.Errorf("%s was used up %s, and nobody knows until when: %w", account, seen, candidate.ErrNotYet), nil
	}
	return "", fmt.Errorf("%s is used up until %s: %w", account, rec["until"], candidate.ErrBusy), nil
}
