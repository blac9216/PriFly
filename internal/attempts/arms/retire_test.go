//go:build linux

package arms

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/store"
)

func (r *rig) retire(t *testing.T) {
	t.Helper()
	if err := r.Retire(ctx); err != nil {
		t.Error(err)
	}
}

func (r *rig) cancel(t *testing.T, n int) {
	t.Helper()
	if err := r.Cancel(ctx, attempttest.ID("att", n), "why"); err != nil {
		t.Error(err)
	}
}

// ended checks that attempt n is at the step want and over with this result, and that nothing of it is left.
func (r *rig) ended(t *testing.T, name string, n int, want, result string) {
	t.Helper()
	id := attempttest.ID("att", n)
	r.want(t, name, n, want+" TERMINATED")
	var a struct {
		Result string `json:"terminal_result"`
	}
	if err := r.db.Published.Read(func(v *store.View) error {
		b, _, err := v.Record(ctx, id)
		return errors.Join(err, json.Unmarshal(b, &a))
	}); err != nil || a.Result != result {
		t.Errorf("%s: %q, want %q %v", name, a.Result, result, err)
	}
	if _, err := os.Stat(filepath.Join(r.Given, id)); !os.IsNotExist(err) || slices.ContainsFunc(r.world.Containers, func(c launcher.Container) bool { return c.Label(launcher.AttemptLabel) == id }) {
		t.Errorf("%s: its folder: %v, and the containers %v", name, err, r.world.Containers)
	}
}

// Whatever step a launch stopped at, nothing of the attempt is left once it is ended. One that runs is left alone.
func TestTheEndAfterEveryStep(t *testing.T) {
	r, n := begin(t), 3
	for _, c := range []struct{ step, refuse, lose, want string }{
		{"CREATE_ARMED", "", "", "RETIRED"}, {"", "create", "", "CREATE_ARMED"}, {"", "", "create", "RETIRED"}, {"CREATE_OBSERVED", "", "", "RETIRED"}, {"START_ARMED", "", "", "RETIRED"},
		{"", "permit", "", "RETIRED"}, {"", "pane", "", "RETIRED"}, {"", "", "pane", ""}, {"", "", "", ""},
	} {
		for _, cancelled := range []bool{false, true} {
			r.Keeper, r.world.Refuse, r.world.Lose = stopping{r.keeper, r.db, c.step, "refused"}, c.refuse, c.lose
			_ = r.Launch(ctx, r.plan(t, n))
			r.Keeper, r.world.Refuse, r.world.Lose = r.keeper, "", ""
			r.restart(r.Given)
			result := "INTERRUPTED"
			if cancelled {
				r.cancel(t, n)
				result = "CANCELLED"
			}
			for range 2 {
				r.look(t)
				r.retire(t)
			}
			if name := c.step + c.refuse + c.lose; c.want != "" || cancelled {
				r.ended(t, name, n, max(c.want, map[bool]string{true: "RETIRED"}[c.want == ""]), result)
			} else {
				r.want(t, name, n, running)
			}
			n++
		}
	}
	if len(r.world.Containers) != 2 {
		t.Error(r.world.Containers)
	}
}

// forgetful notes whose notes are dropped.
type forgetful struct {
	*saved.Keeper
	of []string
}

func (k *forgetful) Forget(attempt string) { k.of = append(k.of, attempt) }

// Nothing is given back before the container is proved gone. What it waits for is said, also after a restart.
func TestWhatIsNotProvedKeepsEverything(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.look(t)
	r.cancel(t, 3)
	defer r.keeper.Received(attempttest.ID("att", 3))() // a message of a cancelled one holds nothing up
	for _, how := range []string{"list", "remove"} {
		if r.world.Refuse = how; !errors.Is(r.Retire(ctx), lost) {
			t.Error(how)
		}
		r.want(t, how, 3, "SEEN_RUNNING DRAINING")
		if err := r.Launch(ctx, r.plan(t, 24)); !errors.Is(err, saved.ErrHeld) {
			t.Errorf("%s: its Work Item is free: %v", how, err)
		}
		if _, err := os.Stat(filepath.Join(r.Given, attempttest.ID("att", 3))); err != nil {
			t.Error(err)
		}
		r.restart(r.Given)
		r.world.Refuse = ""
		r.look(t)
	}
	r.world.Lose = "remove"
	if err := r.Retire(ctx); err == nil || !strings.Contains(err.Error(), "the cleanup of "+attempttest.ID("att", 3)+" waits: ") {
		t.Error(err)
	}
	r.look(t) // it is gone, and that says nothing about how it ended
	r.world.Lose = ""
	notes := &forgetful{Keeper: r.keeper}
	r.Keeper = notes
	r.retire(t)
	r.ended(t, "proved", 3, "RETIRED", "CANCELLED")
	if !slices.Equal(notes.of, []string{attempttest.ID("att", 3)}) {
		t.Errorf("the notes of %q were dropped", notes.of)
	}
	r.launch(t, 24)
}

// misread is a keeper whose Launches says something else than what is saved.
type misread struct {
	*saved.Keeper
	how func(*saved.Held)
}

func (k misread) Launches(ctx context.Context) ([]saved.Held, error) {
	all, err := k.Keeper.Launches(ctx)
	for i := range all {
		k.how(&all[i])
	}
	return all, err
}

// unlisted can't say which attempts nobody claimed.
type unlisted struct{ *saved.Keeper }

func (unlisted) Unclaimed(context.Context) ([]string, error) { return nil, lost }

func TestNothingIsTakenOfWhatCannotBeRead(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.look(t)
	r.restart(r.Given) // the launch doesn't count as one that goes on any more
	for name, k := range map[string]Keeper{"a failed read": unread{r.keeper}, "the unclaimed": unlisted{r.keeper}, "half a record": misread{r.keeper, func(h *saved.Held) { h.State = "" }}, "an old one": misread{r.keeper, func(h *saved.Held) { h.Step = "CREATE_OBSERVED" }}} {
		r.Keeper = k
		if err := r.Retire(ctx); (err == nil) != (name == "an old one") || len(r.world.Containers) != 1 {
			t.Error(name, err, r.world.Containers)
		}
		r.want(t, name, 3, running)
	}
	r.Keeper, r.world.Is = r.keeper, herdr.StateLost
	r.look(t)
	r.look(t)
	r.cancel(t, 3) // it was read before that, so the next time ends it
	r.Keeper = misread{r.keeper, func(h *saved.Held) { h.State = "RUNNING" }}
	r.retire(t)
	r.want(t, "cancelled since", 3, "PANE_LOST DRAINING")
}

// A create whose outcome is unknown frees the Work Item. Its container is removed when it appears, once its ID is saved.
func TestAContainerThatComesLate(t *testing.T) {
	r := begin(t)
	r.world.Lose = "create"
	_ = r.Launch(ctx, r.plan(t, 3))
	late := r.world.Containers
	r.world.Lose, r.world.Containers = "", nil
	r.retire(t)
	r.ended(t, "it isn't there", 3, "CREATE_ARMED", "INTERRUPTED")
	r.launch(t, 24)
	r.world.Containers = append(r.world.Containers, late...)
	r.retire(t)
	if r.want(t, "its ID isn't saved", 3, "CREATE_ARMED TERMINATED"); len(r.world.Containers) != 2 {
		t.Error(r.world.Containers)
	}
	r.look(t)
	r.retire(t)
	r.ended(t, "it came", 3, "RETIRED", "INTERRUPTED")
}

// A look that read the containers before one was removed still finds the attempt that it was allowed for.
func TestALookDuringARemoval(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.look(t)
	r.cancel(t, 3)
	done := make(chan error, 1)
	r.world.At = func(now string) {
		if now == "listed" {
			r.world.At = nil
			go func() { done <- r.Retire(ctx) }()
			time.Sleep(300 * time.Millisecond)
		}
	}
	r.look(t)
	if err := <-done; err != nil || r.Stopped() != "" {
		t.Error(err, r.Stopped())
	}
	r.ended(t, "beside a look", 3, "RETIRED", "CANCELLED")
}
