package routes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/store"
)

// Content is all that makes the Route what it is, as it is saved: its account's rules belong to it. When the sign-in ends isn't
// one, so a new sign-in makes no other Route.
func (t Table) Content(id string) []byte {
	under := t.Accounts[t.Routes[id].Account]
	under.Until = nil
	b, _ := json.Marshal(struct {
		Route
		Under Account `json:"under"`
	}{t.Routes[id], under}) // strings and numbers always become JSON
	return b
}

// ID is the Route's ID in PriFly's records.
func (t Table) ID(id string) string { return t.Routes[id].ID }

// Name ties the Route's ID to its content. The first attempt on the Route saves it, so other content under that ID shows.
func (t Table) Name(id string) store.Name {
	sum := sha256.Sum256(t.Content(id))
	return store.Name{Name: "route " + t.ID(id), Revision: 1, Digest: hex.EncodeToString(sum[:]), ID: t.ID(id)}
}

// Kept says that no Route has other content than the first attempt on it saved. ErrNotYet: the table has to be corrected.
func (t Table) Kept(ctx context.Context, v *store.View) error {
	for _, id := range slices.Sorted(maps.Keys(t.Routes)) {
		now := t.Name(id)
		if was, _, err := v.Named(ctx, now.Name, now.Revision); err != nil {
			return err
		} else if was.ID != "" && was != now {
			return fmt.Errorf("attempts ran on %s with other content, and other content needs another ID: %w", id, candidate.ErrNotYet)
		}
	}
	return nil
}

// Choice is a decision, as it is saved.
type Choice struct {
	Policy  string            `json:"policy"`
	Job     string            `json:"job"`
	At      time.Time         `json:"at"`
	Name    string            `json:"name"`
	Route   string            `json:"route"` // its ID
	Others  map[string]string `json:"others"`
	Quota   string            `json:"quota"` // what is known of the account's: never a guess
	Account string            `json:"account"`
}

// Chooser chooses.
type Chooser struct {
	Table Table
	Now   func() time.Time
	// Lasts says why an account's sign-in can't be given to an attempt that may run until then.
	Lasts func(account string, until time.Time) error
}

// held joins what keeps an account from being used, or is "". It passes by itself only if each of them does: after a reset the
// owner would still have to sign in.
func held(all ...error) (why string, passes bool) {
	passes = true
	for _, err := range all {
		if err != nil {
			why += "; " + err.Error()
			passes = passes && errors.Is(err, candidate.ErrBusy)
		}
	}
	return strings.TrimPrefix(why, "; "), passes
}

// Choose gives the first Route of the job that can run until then, as the records are in v. If there is none, the error is a
// candidate.ErrNotYet that says for each what would have to change, and an ErrBusy if one of them only has to be waited for.
func (c Chooser) Choose(ctx context.Context, v *store.View, project, job string, until time.Time) (Choice, error) {
	got := Choice{Policy: c.Table.Policy, Job: job, At: c.Now().UTC(), Others: map[string]string{}}
	rec, err := candidate.Record(ctx, v, project)
	if err != nil {
		return got, err
	}
	if err := c.Table.Kept(ctx, v); err != nil {
		return got, err
	}
	var allowed []string
	refs, _ := rec["allowed_routes"].([]any)
	for _, ref := range refs {
		allowed = append(allowed, candidate.ID(ref))
	}
	none := candidate.ErrNotYet
	for _, id := range c.Table.Jobs[job] {
		r := c.Table.Routes[id]
		quota, used, err := c.quota(ctx, v, r.Account)
		if err != nil {
			return got, err
		}
		if !slices.Contains(allowed, c.Table.ID(id)) {
			got.Others[id] = "the project doesn't allow it"
		} else if why, passes := held(used, c.Lasts(r.Account, until)); why != "" {
			got.Others[id] = why
			if passes {
				none = candidate.ErrBusy
			}
		} else if got.Name != "" {
			got.Others[id] = got.Name + " comes first"
		} else {
			got.Name, got.Route, got.Account, got.Quota = id, c.Table.ID(id), r.Account, quota
		}
	}
	if got.Name != "" {
		return got, nil
	}
	all := make([]string, 0, len(got.Others))
	for _, id := range slices.Sorted(maps.Keys(got.Others)) {
		all = append(all, id+": "+got.Others[id])
	}
	if len(all) == 0 {
		all = []string{"none is admitted for it"}
	}
	return got, fmt.Errorf("no Route can run %s now: %s: %w", job, strings.Join(all, "; "), none)
}
