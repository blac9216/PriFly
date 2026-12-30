//go:build linux

package arms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	"github.com/blac9216/PriFly/internal/workspaces"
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
	l, _, _ := r.keeper.Launch(ctx, id)
	for p, user := range r.world.Places {
		if p == workspaces.View(id) || l.User != 0 && user == l.User {
			t.Errorf("%s: %v is left, and %d's", name, p, user)
		}
	}
}

// Whatever step a launch stopped at, nothing of the attempt is left once it is ended. One that runs is left alone.
func TestTheEndAfterEveryStep(t *testing.T) {
	r, n := begin(t), 3
	for _, c := range []struct{ step, refuse, lose, want string }{
		{"CREATE_ARMED", "", "", "RELEASED"}, {"", "make", "", "RELEASED"}, {"", "create", "", "CREATE_ARMED"}, {"", "", "create", "RELEASED"}, {"CREATE_OBSERVED", "", "", "RELEASED"}, {"START_ARMED", "", "", "RELEASED"},
		{"", "permit", "", "RELEASED"}, {"", "pane", "", "RELEASED"}, {"", "", "pane", ""}, {"", "", "", ""},
	} {
		for _, cancelled := range []bool{false, true} {
			r.Keeper, r.world.Refuse, r.world.Lose = stopping{r.keeper, r.db, c.step, "refused"}, c.refuse, c.lose
			_ = r.Launch(ctx, r.plan(t, n))
			r.Keeper, r.world.Refuse, r.world.Lose = r.keeper, "", ""
			r.restart(r.Given)
			r.Left = r.holds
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
				r.ended(t, name, n, max(c.want, map[bool]string{true: "RELEASED"}[c.want == ""]), result)
				had := map[bool]string{true: `"left":{"commit":"` + commit + `","uncommitted":true}`}[name != "CREATE_ARMED" && name != "make"] // those never had the folder
				if _, is, _ := strings.Cut(r.record(t, n), `"left"`); !strings.Contains(r.record(t, n), had) || had == "" && is != "" {
					t.Errorf("%s: its folder held %s", name, is)
				}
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

// holds is Arms.Left.
func (r *rig) holds(_ context.Context, item string) saved.Left {
	if user, there := r.world.Places[workspaces.Work(item)]; !strings.HasPrefix(item, "wi_") || user != 0 || !there {
		return saved.Left{Unread: "its folder isn't given back"}
	}
	more := true
	return saved.Left{Commit: commit, Uncommitted: &more}
}

func TestNobodyLookedAtItsFolder(t *testing.T) {
	r := begin(t)
	view := r.plan(t, 4)
	view.View = true // it had no Work Item's folder
	_, _ = r.Launch(ctx, r.plan(t, 3)), r.Launch(ctx, view)
	r.cancel(t, 3)
	r.cancel(t, 4)
	r.retire(t)
	if s, none := r.record(t, 3), r.record(t, 4); !strings.Contains(s, `"left":{"unread":"nobody looked"}`) || !strings.Contains(none, "TERMINATED") || strings.Contains(none, `"left"`) {
		t.Error(s, none)
	}
}

func (r *rig) record(t *testing.T, n int) (s string) {
	t.Helper()
	if err := r.db.Published.Read(func(v *store.View) error {
		b, _, err := v.Record(ctx, attempttest.ID("att", n))
		s = string(b)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// forgetful notes whose notes are dropped. It doesn't save the end of refuse, and loses the reply to that of lose.
type forgetful struct {
	*saved.Keeper
	of           []string
	refuse, lose string
}

func (k *forgetful) EndLeaving(ctx context.Context, c store.Command, attempt, removed string, left *saved.Left) (publication.Answer, error) {
	if attempt == k.refuse {
		return publication.Answer{}, lost
	}
	a, err := k.Keeper.EndLeaving(ctx, c, attempt, removed, left)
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
	for i, how := range [][2]string{{"list", ""}, {"remove", ""}, {"", "remove"}, {"panes", ""}, {"close", ""}, {"", ""}, {"back", ""}, {"", "back"}, {"delete", ""}} { // refused, its reply lost, and a secret that stays
		r.world.Refuse, r.world.Lose, r.Given = how[0], how[1], map[bool]string{true: "/dev/null", false: given}[how[0]+how[1] == ""]
		if err := r.Retire(ctx); err == nil || errors.Is(err, lost) == (how[0]+how[1] == "") {
			t.Error(how, err)
		}
		r.want(t, fmt.Sprint(how), 3, "SEEN_RUNNING DRAINING")
		if err := r.Launch(ctx, r.plan(t, 24)); !errors.Is(err, saved.ErrHeld) {
			t.Errorf("%s: its Work Item is free: %v", how, err)
		}
		if _, err := os.Stat(filepath.Join(given, attempttest.ID("att", 3))); os.IsNotExist(err) != (i > 5) {
			t.Error(how, err)
		}
		r.restart(given)
		r.world.Refuse, r.world.Lose = "", ""
		r.look(t) // also once it is gone, and that says nothing about how it ended
	}
	r.retire(t)
	r.ended(t, "proved", 3, "RELEASED", "CANCELLED")
	r.launch(t, 24)
}

func TestADropThatIsNotPublished(t *testing.T) {
	r := begin(t)
	ctx, leave := context.WithCancel(ctx)
	r.db.Port.Fail.Store(&leave)
	if err := r.Drop(ctx, attempttest.ID("att", 3)); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Error("it is taken for done:", err)
	}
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
	r.ended(t, "saved", 3, "RELEASED", "CANCELLED")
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
	r.Keeper = misread{r.keeper, func(h *saved.Held) { h.Keeps = []string{"home/x"} }}
	if err := r.Retire(ctx); err == nil || !strings.Contains(err.Error(), `it keeps "home/x"`) {
		t.Error(err)
	}
	r.want(t, "it keeps what nobody knows", 3, "PANE_LOST DRAINING")
	r = begin(t)
	r.world.Lose = "permit"
	_ = r.Launch(ctx, r.plan(t, 3))
	r.restart(r.Given)
	r.look(t)
	r.Keeper = misread{r.keeper, func(*saved.Held) { r.world.Containers[0].State = launcher.Running }}
	r.retire(t)
	r.want(t, "it runs once that is read", 3, "LAUNCH_UNKNOWN ADMITTED")
}

func TestWhatIsLeftAlone(t *testing.T) {
	// A launch that goes on stops at its next step once it is cancelled, and only then it is ended.
	r := begin(t)
	r.world.At = func(now string) {
		if now == "made" {
			r.world.At = nil
			r.retire(t)
			r.cancel(t, 3)
			r.retire(t)
			r.want(t, "its launch goes on", 3, "CREATE_ARMED DRAINING")
		}
	}
	if err := r.Launch(ctx, r.plan(t, 3)); !errors.Is(err, saved.ErrClosed) || len(r.world.Containers) != 1 {
		t.Error(err, r.world.Containers)
	}
	r.look(t)
	r.retire(t)
	r.ended(t, "its launch stopped", 3, "RELEASED", "CANCELLED")

	// One that was unknown and runs goes on. One that lost its pane doesn't, once its message is judged.
	r.world.Refuse = "list"
	r.launch(t, 4)
	r.now = r.now.Add(time.Hour)
	_ = r.Look(ctx)
	r.want(t, "the engine did not answer", 4, unknown)
	r.world.Refuse = ""
	r.retire(t)
	r.look(t)
	r.retire(t)
	r.want(t, "it ran all the time", 4, running)
	answered := r.keeper.Received(attempttest.ID("att", 4))
	r.world.Is = herdr.StateLost
	r.look(t)
	r.look(t)
	r.retire(t)
	r.want(t, "a message waits", 4, "PANE_LOST RUNNING")
	answered()
	r.retire(t)
	r.ended(t, "its pane is lost", 4, "RELEASED", "INTERRUPTED")

	// One that runs with other settings than were allowed is never saved as running, so it is ended.
	r.launch(t, 5)
	r.now = r.now.Add(time.Hour)
	r.world.Containers[0].HostConfig["Memory"] = 1
	r.look(t)
	r.want(t, "other settings", 5, unknown)
	r.retire(t)
	r.ended(t, "other settings", 5, "RELEASED", "INTERRUPTED")

	// One that exited has failed. One that nobody claimed is ended without any of this, and can't be claimed.
	r.look(t)
	r.launch(t, 6)
	r.look(t)
	r.world.Containers[0].State, r.world.Containers[0].Finished = launcher.Ended, seen.Add(time.Second)
	r.look(t)
	r.cancel(t, 7)
	r.retire(t)
	r.retire(t)
	r.ended(t, "it exited", 6, "RELEASED", "FAILED")
	r.ended(t, "never claimed", 7, "", "CANCELLED")
	// One that can never be launched is ended without the owner's word. One that is launched goes on.
	r.world.Is = herdr.StateRunning
	r.launch(t, 9)
	if err := errors.Join(r.Drop(ctx, attempttest.ID("att", 8)), r.Drop(ctx, attempttest.ID("att", 9))); !errors.Is(err, store.ErrStep) {
		t.Error("the launched one:", err)
	}
	r.look(t)
	r.retire(t)
	r.ended(t, "it can't be launched", 8, "", "INTERRUPTED")
	r.want(t, "it was launched", 9, running)
	if err := r.Launch(ctx, r.plan(t, 7)); !errors.Is(err, saved.ErrClaimed) {
		t.Error(err)
	}
}

// A create whose outcome is unknown frees the Work Item. Its container is removed when it appears, once its ID is saved.
// Only then its user is free.
func TestAContainerThatComesLate(t *testing.T) {
	for _, n := range []int{3, 25} {
		r := begin(t)
		r.world.Lose = "create"
		_ = r.Launch(ctx, r.plan(t, n))
		late := r.world.Containers
		r.world.Lose, r.world.Containers = "", nil
		r.retire(t)
		r.retire(t)
		r.ended(t, "it isn't there", n, "CREATE_ARMED", "INTERRUPTED")
		r.launch(t, 24)
		r.world.Containers = append(r.world.Containers, late...)
		has := maps.Clone(r.world.Places)
		r.retire(t)
		if r.want(t, "its ID isn't saved", n, "CREATE_ARMED TERMINATED"); len(r.world.Containers) != 2 {
			t.Error(r.world.Containers)
		}
		r.look(t)
		r.retire(t)
		if r.ended(t, "it came", n, "RELEASED", "INTERRUPTED"); !maps.Equal(r.world.Places, has) {
			t.Error("what the next attempt has was given back:", r.world.Places, has)
		}
	}
}

// There is one Linux user. It is given again once nothing of its attempt is left, and the next attempt for its Work Item
// gets the same folders.
func TestItsUserIsGivenAgain(t *testing.T) {
	r := begin(t)
	launch := func(n int, view bool) error {
		r.world.Refuse, r.Users.Last = "", r.Users.First
		r.look(t)
		p := r.plan(t, n)
		p.View = view
		return r.Launch(ctx, p)
	}
	taken := func(what string, n int) {
		t.Helper()
		r.restart(r.Given)
		if err := launch(n, false); !errors.Is(err, saved.ErrNoUser) {
			t.Errorf("%s: its user: %v", what, err)
		}
	}
	if err := launch(25, false); err != nil {
		t.Fatal(err)
	}
	r.cancel(t, 25)
	for _, how := range []string{"remove", "close"} {
		r.world.Refuse = how
		_ = r.Retire(ctx)
		taken(how, 26)
	}
	r.Keeper = keeping{r.keeper}
	if err := r.Retire(ctx); !errors.Is(err, lost) {
		t.Error("it isn't released, and that isn't said:", err)
	}
	r.ended(t, "not released", 25, "RETIRED", "CANCELLED")
	r.Keeper = r.keeper
	taken("not released", 26)
	r.retire(t)
	r.ended(t, "released", 25, "RELEASED", "CANCELLED")
	for _, view := range []bool{true, false} {
		if err := launch(3, view); err != nil {
			t.Error(err)
		}
		r.cancel(t, 3)
		r.retire(t)
		r.ended(t, "it had folders", 3, "RELEASED", "CANCELLED")
		made := len(r.world.Places)
		if err := launch(24, false); err != nil || (made == 0) != view || r.world.Places[workspaces.Work(attempttest.ID("wi", 3))] != 20001 {
			t.Error(err, made, r.world.Places)
		}
		r = begin(t)
	}
}

// keeping releases nobody.
type keeping struct{ *saved.Keeper }

func (keeping) Release(context.Context, store.Command, string) (publication.Answer, error) {
	return publication.Answer{}, lost
}

// Every pane of the attempt is closed, whatever runs in it, and no other one. A pane that can't be read holds the end up
// only while the attempt's own one isn't known.
func TestOnlyItsPanesAreClosed(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.look(t)
	own := r.world.Panes[0]
	shell, second, server, terminal, number := own, own, own, own, own
	shell.Attempt, shell.ID, shell.Argv = "", "", []string{"sh"} // its program ended, and a shell took its place
	second.PaneID, second.TerminalID = "w1:p9", "t9"
	server.Attempt, server.Server.PID = attempttest.ID("att", 4), 61
	terminal.Attempt, terminal.TerminalID, number.Attempt, number.PaneID = "", "t8", "", "w1:p5"
	hidden := herdr.Pane{Program: herdr.Program{PaneID: "w1:p7"}, Watched: herdr.Watched{Observation: herdr.Observation{State: herdr.StateUnknown}}}
	r.cancel(t, 3)
	for _, stays := range []herdr.Pane{shell, second} { // the other one is closed, and the attempt waits
		r.world.Refuse, r.world.Panes = stays.PaneID, []herdr.Pane{shell, second}
		if err := r.Retire(ctx); err == nil || fmt.Sprint(r.world.Panes) != fmt.Sprint([]herdr.Pane{stays}) {
			t.Error(stays.PaneID, err, r.world.Panes)
		}
		r.want(t, "a pane stays", 3, "SEEN_RUNNING DRAINING")
	}
	r.world.Refuse, r.world.Panes = "", []herdr.Pane{shell, server, second, terminal, number, hidden}
	r.retire(t)
	r.ended(t, "its own is known", 3, "RELEASED", "CANCELLED")
	if want := []herdr.Pane{server, terminal, number, hidden}; fmt.Sprint(r.world.Panes) != fmt.Sprint(want) {
		t.Errorf("%+v\nwant %+v", r.world.Panes, want)
	}
	r.world.Lose = "pane"
	_ = r.Launch(ctx, r.plan(t, 4))
	r.world.Lose, r.world.Panes = "", []herdr.Pane{hidden}
	r.cancel(t, 4)
	if err := r.Retire(ctx); err == nil || !strings.Contains(err.Error(), "may be its own") {
		t.Error(err)
	}
	r.want(t, "a pane can't be read", 4, "START_ARMED DRAINING")
	r.world.Panes = nil
	r.retire(t)
	r.ended(t, "no pane is left", 4, "RELEASED", "CANCELLED")
}

// A look between the stop of a container and the proof that it is gone doesn't make an end of its own out of it.
func TestALookBeforeTheProof(t *testing.T) {
	for n, result := range map[int]string{3: "INTERRUPTED", 4: "CANCELLED"} {
		r := begin(t)
		r.launch(t, n)
		r.look(t)
		if r.world.Is = herdr.StateLost; result == "CANCELLED" {
			r.cancel(t, n)
		}
		r.look(t)
		r.look(t)
		r.world.Refuse = "remove"
		_ = r.Retire(ctx)
		r.world.Containers[0].State, r.world.Containers[0].Finished, r.world.Refuse = launcher.Ended, seen.Add(time.Second), ""
		r.look(t)
		r.retire(t)
		r.ended(t, result, n, "RELEASED", result)
	}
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
	r.ended(t, "beside a look", 3, "RELEASED", "CANCELLED")
}
