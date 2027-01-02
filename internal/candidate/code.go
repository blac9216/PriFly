//go:build linux

package candidate

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// CodeType is the command that saves whether an attempt's first code came after a size statement (PF-PLAN-12).
const CodeType = "candidate.first_code"

var errKnown = errors.New("it is saved already, or there is nothing to save")

// Coded saves whether a size was stated before an attempt's first code. It is asked before the attempt's first checkpoint is
// published, and before its result is judged. Only the first answer counts. What the attempt was told counts for it: if that
// was that its Work Item has a statement, it had no reason to make one. Nothing is saved of one without, if it surely changed no code.
func (j *Judge) Coded(ctx context.Context, attempt string) error {
	var a map[string]any
	if err := j.Published.Read(func(v *store.View) (err error) { a, err = Record(ctx, v, attempt); return err }); err != nil || a["first_code"] != nil {
		return err
	}
	done, err := j.Lane.Submit(ctx, store.Command{ID: NewID("cmd"), Type: CodeType, TypeVersion: 1, Actor: j.Actor, Correlation: attempt, RequestDigest: hash([]byte(attempt))},
		func(v *store.View) (w store.Write, err error) {
			a, err := Record(ctx, v, attempt)
			if err != nil {
				return w, err
			} else if a["first_code"] != nil {
				return w, errKnown
			}
			given, err := j.Given(ctx, v, attempt)
			stated := given.Stated
			if err == nil && !stated {
				stated, err = counts(ctx, v, attempt, ID(a["work_item"]))
			}
			if err == nil && !stated {
				if same, err := v.Untouched(ctx, attempt, cmp.Or(given.Commit.Before, given.Commit.Base)); err != nil || same {
					return w, cmp.Or(err, errKnown)
				}
			}
			a["first_code"] = map[bool]string{true: "AFTER_STATEMENT", false: "BEFORE_STATEMENT"}[stated]
			Save(&w, a)
			return w, err
		})
	if err == nil && done.Disposition != publication.Released {
		return fmt.Errorf("when the first code of %s came is not published: %w", attempt, ErrNotYet)
	} else if errors.Is(err, errKnown) { // by somebody else, at the same time
		return nil
	}
	return err
}

// counts says whether a size statement is there for what an attempt changes: under the plan that the attempt began with,
// whatever was released since. Once a candidate of its Work Item was admitted, one under any plan does. An attempt that
// ever stated a size which opened a blocker has none, also after the blocker is cleared.
func counts(ctx context.Context, v *store.View, attempt, item string) (bool, error) {
	began, admitted, err := v.Began(ctx, attempt)
	var plan store.Release
	if err == nil && !admitted {
		plan, err = v.ReleaseOf(ctx, item, began)
	}
	if err != nil {
		return false, err
	}
	last, err := saved.Stated(ctx, v, item, plan.Sequence)
	if err != nil || last == nil {
		return false, err
	}
	stopped, err := v.TooLarge(ctx, last.Attempt.ID)
	return !stopped, err
}

// early says why code that came before a size statement forbids every candidate of a Work Item, or "".
func early(ctx context.Context, v *store.View, item string) (string, error) {
	all, err := v.Early(ctx, item)
	if err != nil || len(all) == 0 {
		return "", err
	}
	return fmt.Sprintf("the code of %s came before a size statement that counts, so no attempt can finish this Work Item: only a plan that replaces it helps", all[0]), nil
}
