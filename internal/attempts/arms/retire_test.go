//go:build linux

package arms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/blac9216/PriFly/internal/publication"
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

// forgetful notes whose notes are dropped. It doesn't save the end of refuse, and loses the reply to that of lose.
type forgetful struct {
	*saved.Keeper
	of           []string
	refuse, lose string
}

func (k *forgetful) End(ctx context.Context, c store.Command, attempt, removed string) (publication.Answer, error) {
	if attempt == k.refuse {
		return publication.Answer{}, lost
	}
	a, err := k.Keeper.End(ctx, c, attempt, removed)
	return a, errors.Join(err, map[string]error{k.lose: lost}[attempt])
}

func (k *forgetful) Forget(attempt string) { k.of = append(k.of, attempt) }

// Nothing is given back before the container is proved gone. What it waits for is said, also after a restart.
func TestWhatIsNotProvedKeepsEverything(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.look(t)
	r.cancel(t, 3)
	defer r.keeper.Received(attempttest.ID("att", 3))() // a message of a cancelled one holds nothing up
	given := r.Given
	for _, how := range [][2]string{{"list", ""}, {"remove", ""}, {"", "remove"}, {"", ""}} { // refused, its reply lost, and at last a secret that stays
		r.world.Refuse, r.world.Lose, r.Given = how[0], how[1], map[bool]string{true: "/dev/null", false: given}[how[0]+how[1] == ""]
		if err := r.Retire(ctx); err == nil || errors.Is(err, lost) == (how[0]+how[1] == "") {
			t.Error(how, err)
		}
		r.want(t, fmt.Sprint(how), 3, "SEEN_RUNNING DRAINING")
		if err := r.Launch(ctx, r.plan(t, 24)); !errors.Is(err, saved.ErrHeld) {
			t.Errorf("%s: its Work Item is free: %v", how, err)
		}
		if _, err := os.Stat(filepath.Join(given, attempttest.ID("att", 3))); err != nil {
			t.Error(err)
		}
		r.restart(given)
		r.world.Refuse, r.world.Lose = "", ""
		r.look(t) // also once it is gone, and that says nothing about how it ended
	}
	r.retire(t)
	r.ended(t, "proved", 3, "RETIRED", "CANCELLED")
	r.launch(t, 24)
}

// A cleanup that fails holds up no other one. An end whose reply was lost is over, and nothing is removed twice for it.
func TestAnEndThatFails(t *testing.T) {
	r, one, other := begin(t), attempttest.ID("att", 3), attempttest.ID("att", 4)
	r.launch(t, 3)
	r.launch(t, 4)
	r.cancel(t, 3)
	r.cancel(t, 4)
	notes := &forgetful{Keeper: r.keeper, refuse: one, lose: other}
	r.Keeper, r.world.Calls = notes, nil
	if err := fmt.Sprint(r.Retire(ctx)); !strings.Contains(err, one+" waits: ") || !strings.Contains(err, other+" waits: ") || notes.of != nil {
		t.Error(err, notes.of)
	}
	r.ended(t, "its reply was lost", 4, "RETIRED", "CANCELLED")
	notes.refuse, notes.lose = "", ""
	r.retire(t)
	r.ended(t, "saved", 3, "RETIRED", "CANCELLED")
	if slices.Sort(notes.of); !slices.Equal(notes.of, []string{one, other}) || strings.Count(fmt.Sprint(r.world.Calls), " remove ") != 3 {
		t.Error(notes.of, r.world.Calls)
	}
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
	r = begin(t)
	r.world.Lose = "permit"
	_ = r.Launch(ctx, r.plan(t, 3))
	r.restart(r.Given)
	r.look(t)
	r.Keeper = misread{r.keeper, func(*saved.Held) { r.world.Containers[0].State = launcher.Running }}
	r.retire(t)
	r.want(t, "it runs once that is read", 3, "LAUNCH_UNKNOWN ADMITTED")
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
