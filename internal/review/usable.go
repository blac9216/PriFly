//go:build linux

package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/store"
)

// ErrUnusable is wrapped by every reason why a certificate doesn't count now.
var ErrUnusable = errors.New("the certificate can't be used")

// Usable gives all that keeps a certificate from being used now, for exactly this commit and with the checklists that are
// asked now. Ask it anew each time, in the lane too: it saves nothing, and the certificate stays what was decided. An error
// that isn't ErrUnusable says that nobody knows.
func Usable(ctx context.Context, v *store.View, certificate, commit string, asked []store.Ref) error {
	var crt struct {
		store.Ref
		Commit    string
		Item      store.Ref `json:"work_item"`
		Candidate store.Ref
		Profiles  []store.Ref
	}
	raw, _, err := v.Record(ctx, certificate)
	if err = errors.Join(err, json.Unmarshal(raw, &crt)); err != nil {
		return fmt.Errorf("%s: %w", certificate, err)
	} else if crt.Kind != "acceptance_certificate" {
		return fmt.Errorf("%s is a %s", certificate, crt.Kind)
	}
	var why []string
	say := func(format string, args ...any) { why = append(why, fmt.Sprintf(format, args...)) }
	if crt.Commit != commit {
		say("it is for %s", crt.Commit)
	}
	item := crt.Item.ID
	last := func(read func(context.Context, string) ([]byte, bool, error)) (is store.Ref) {
		raw, _, e := read(ctx, item)
		err = errors.Join(err, e, json.Unmarshal(raw, &is))
		return is
	}
	if is := last(v.Certificate); is.ID != crt.ID {
		say("%s came after it", is.ID)
	}
	if is := last(v.Admitted); is.ID != crt.Candidate.ID {
		say("another candidate came after it: %s", is.ID)
	}
	raw, _, e := v.Record(ctx, item)
	now, state, e2 := task(raw, e)
	then, _, e := task(v.Revision(ctx, crt.Item))
	if state != "ACCEPTED" && state != "MERGE_PENDING" {
		say("%s is %v", item, state)
	}
	if !reflect.DeepEqual(now, then) {
		say("%s asks for something else since", item)
	}
	for _, p := range asked {
		if !slices.Contains(crt.Profiles, p) {
			say("%s in revision %d is asked now, and wasn't then", p.ID, p.Revision)
		}
	}
	blockers, e3 := v.ActiveBlockers(ctx, item)
	for _, id := range blockers {
		say("%s blocks it", id)
	}
	findings, e4 := v.Unsettled(ctx, item)
	for _, id := range findings {
		say("%s is open", id)
	}
	if err = errors.Join(err, e, e2, e3, e4); err != nil || len(why) == 0 {
		return err
	}
	return fmt.Errorf("%w: %s", ErrUnusable, strings.Join(why, "; "))
}

// task is what a revision of a Work Item asked for, and its state.
func task(raw []byte, err error) (rec map[string]any, state any, _ error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	err = errors.Join(err, d.Decode(&rec))
	state = rec["state"]
	for _, m := range []string{"provenance", "revision", "state", "returned"} {
		delete(rec, m)
	}
	return rec, state, err
}
