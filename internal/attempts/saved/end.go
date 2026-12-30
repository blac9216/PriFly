package saved

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// The command types of an attempt's end.
const CancelType, EndType = "attempt.cancel", "attempt.end"

var ErrOpen = errors.New("the attempt isn't closed: it was not cancelled, and its launch didn't end or stop")

// Cancel saves that an attempt is cancelled. From then on nothing is created or started for it, and its new messages
// are refused. It holds its Work Item until it is ended.
func (k *Keeper) Cancel(ctx context.Context, c store.Command, attempt, reason string) (publication.Answer, error) {
	return k.end(ctx, c, CancelType, attempt, reason, func(_ *store.View, _ Launch, a looked) (string, map[string]any, error) {
		if a.State == "TERMINATED" || a.Cancellation != nil {
			return "", nil, ErrClosed
		}
		return "", map[string]any{"state": "DRAINING", "cancellation": map[string]any{"command": ref{"command_result", c.ID}, "reason": reason}}, nil
	})
}

// stopped are the steps from which a launch doesn't go on by itself, once nobody works on it any more.
var stopped = []string{"CLAIMED", "CREATE_ARMED", "CREATE_OBSERVED", "LAUNCH_UNKNOWN", "PANE_LOST"}

// Close closes an attempt that nobody cancelled, because its launch stopped at this step, one of stopped. It is refused
// if the launch is at another one by now, because then the attempt may run, and while a message of it is judged. The
// step "" is that of an attempt which nobody has claimed.
func (k *Keeper) Close(ctx context.Context, c store.Command, attempt, step string) (publication.Answer, error) {
	return k.close(ctx, c, attempt, "close at "+step, func(l Launch) bool { return l.Step == step && (step == "" || slices.Contains(stopped, step)) })
}

// Interrupt closes an open attempt that can't go on, through no fault of its own and at nobody's word. It is refused
// while a message of it is judged, since that can be its result.
func (k *Keeper) Interrupt(ctx context.Context, c store.Command, attempt string) (publication.Answer, error) {
	return k.close(ctx, c, attempt, "interrupt", func(Launch) bool { return true })
}

func (k *Keeper) close(ctx context.Context, c store.Command, attempt, request string, may func(Launch) bool) (publication.Answer, error) {
	return k.end(ctx, c, EndType, attempt, request, func(_ *store.View, l Launch, a looked) (string, map[string]any, error) {
		if !may(l) {
			return "", nil, store.ErrStep
		} else if a.State != "ADMITTED" && a.State != "RUNNING" {
			return "", nil, ErrClosed
		} else if k.waits(attempt) {
			return "", nil, ErrWaiting
		}
		return "", map[string]any{"state": "DRAINING"}, nil
	})
}

// Left is what an attempt's folder held when it was given back (C4). The next attempt for its Work Item gets that folder.
type Left struct {
	Commit      string `json:"commit,omitempty"`
	Uncommitted *bool  `json:"uncommitted,omitempty"` // it held more than the commit
	Unread      string `json:"unread,omitempty"`      // why nobody can say
}

// End ends a closed attempt for good, and frees its Work Item. The caller has proved that its container removed is gone,
// that its secret's file is too, and that its folders were given back. removed is empty if no container of the attempt is
// saved. After CREATE_ARMED one can still be made, so the launch stays there. Once that container was saved and removed,
// End is called again.
func (k *Keeper) End(ctx context.Context, c store.Command, attempt, removed string) (publication.Answer, error) {
	return k.EndLeaving(ctx, c, attempt, removed, nil)
}

// EndLeaving is End for an attempt that had its Work Item's folder, with what that held. left is nil for any other.
func (k *Keeper) EndLeaving(ctx context.Context, c store.Command, attempt, removed string, left *Left) (publication.Answer, error) {
	return k.end(ctx, c, EndType, attempt, "end without "+removed, func(v *store.View, l Launch, a looked) (step string, set map[string]any, err error) {
		if l.Container != removed {
			return "", nil, store.ErrStep
		} else if a.State != "DRAINING" && a.State != "TERMINATED" {
			return "", nil, ErrOpen
		}
		if a.State == "DRAINING" {
			var b record
			b, _, _, err = load(ctx, v, attempt)
			set = map[string]any{"state": "TERMINATED", "terminal_result": became(b, l, a)}
			if left != nil {
				set["left"] = left
			}
		}
		if l.Step != "" && l.Step != "CREATE_ARMED" {
			step = "RETIRED"
		} else if set == nil {
			err = store.ErrStep
		}
		return step, set, err
	})
}

// became is an attempt's terminal result. An accepted result counts, whatever came after it. An attempt that exited
// without one has failed, and one that wasn't seen to exit while it was open was interrupted.
func became(b record, l Launch, a looked) string {
	if b.Result != nil {
		return "COMPLETED"
	} else if a.Cancellation != nil {
		return "CANCELLED"
	} else if l.Exit != nil && !l.Exit.Gone {
		return "FAILED"
	}
	return "INTERRUPTED"
}

// Release frees the Linux user of an attempt whose launch is retired: its folders were given back by then.
func (k *Keeper) Release(ctx context.Context, c store.Command, attempt string) (publication.Answer, error) {
	return k.end(ctx, c, EndType, attempt, "release", func(_ *store.View, l Launch, _ looked) (string, map[string]any, error) {
		if l.Step != "RETIRED" {
			return "", nil, store.ErrStep
		}
		return "RELEASED", nil, nil
	})
}

// end saves what how decides in one write: the launch's next step, if it names one, and what it sets in the attempt's
// record, if anything. The launch is empty if nobody claimed the attempt. An earlier generation than the one that did
// saves nothing. A repeated command is as in Bind.
func (k *Keeper) end(ctx context.Context, c store.Command, kind, attempt, request string, how func(*store.View, Launch, looked) (step string, set map[string]any, err error)) (publication.Answer, error) {
	c.Type, c.TypeVersion, c.RequestDigest = kind, 1, digest(attempt, request)
	return k.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		l, _, err := launched(ctx, v, attempt)
		a, err2 := look(ctx, v, attempt)
		if err := errors.Join(err, err2); err != nil {
			return store.Write{}, err
		} else if k.Generation < l.Generation {
			return store.Write{}, ErrGeneration
		}
		step, set, err := how(v, l, a)
		if err != nil {
			return store.Write{}, err
		}
		var changes []change
		if set != nil {
			rec, err := next(ctx, v, attempt)
			if err != nil {
				return store.Write{}, err
			}
			maps.Copy(rec, set)
			changes = append(changes, change{"worker_attempt." + strings.ToLower(set["state"].(string)), rec})
		}
		if step != "" {
			l.Step, l.Revision = step, l.Revision+1
			changes = append(changes, change{"attempt_launch." + strings.ToLower(step), l})
		}
		return written(nil, changes...)
	})
}

// Unclaimed names the attempts that were closed before anybody claimed them, and aren't ended yet.
func (k *Keeper) Unclaimed(ctx context.Context) (all []string, err error) {
	err = k.Published.Read(func(v *store.View) error {
		closed, err := v.List(ctx, "worker_attempt", "DRAINING", "", math.MaxInt)
		for _, b := range closed {
			var a looked
			if err := whole(b, nil, &a); err != nil {
				return err
			} else if _, claimed, err := launched(ctx, v, a.ID); err != nil {
				return err
			} else if !claimed {
				all = append(all, a.ID)
			}
		}
		return err
	})
	return all, err
}
