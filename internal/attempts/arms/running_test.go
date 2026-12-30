//go:build linux

package arms

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
)

// send sends message n of the attempt that was launched last, with this secret or its own, to the controller's server.
func (r *rig) send(t *testing.T, kind attempts.Kind, n int, secret ...byte) string {
	t.Helper()
	c, err := channel.ReadCredentials(filepath.Join(r.Given, r.attempt, "credentials"))
	m := attempts.Message{SchemaVersion: 1, Kind: kind, CommandID: attempttest.ID("cmd", n), Identity: c.Identity, Body: json.RawMessage(`1`)}
	if m.Number = 1; kind == attempts.Result {
		m.Number, m.Status = 0, "completed"
	}
	if secret == nil {
		secret = c.Secret
	}
	raw, err2 := json.Marshal(m)
	s := &channel.Server{Attempt: r.attempt, Generation: 7, Keeper: hears{r.keeper, r}, Now: r.keeper.Now, Deliver: func(attempts.Message) {},
		Running: func(ctx context.Context) (bool, bool) { return r.Running(ctx, r.attempt) }}
	got, ok := s.Answer(ctx, channel.Request{Secret: secret, Message: raw})
	if err := errors.Join(err, err2); err != nil || !ok {
		t.Fatal("no answer:", err)
	} else if got.NotKnown {
		return "not known"
	}
	return strings.TrimSpace(string(got.Outcome) + " " + string(got.Reason))
}

// hears notes the attempts of which a message was received.
type hears struct {
	*saved.Keeper
	r *rig
}

func (k hears) Received(attempt string) func() {
	k.r.heard = append(k.r.heard, attempt)
	return k.Keeper.Received(attempt)
}

// A message can come before anybody saw the container run. It is looked for only if it is authentic.
func TestAnEarlyMessage(t *testing.T) {
	r := begin(t)
	check := func(what, got, want string, calls int) {
		t.Helper()
		if got != want || len(r.world.Calls) != calls {
			t.Errorf("%s: %s after %q, want %s", what, got, r.world.Calls, want)
		}
		r.world.Calls = nil
	}
	r.launch(t, 3)
	r.world.Calls = nil
	check("a wrong secret", r.send(t, attempts.Result, 50, 'x'), "rejected refused", 0)
	if len(r.heard) != 0 {
		t.Error("whoever has the wrong secret holds up the end of", r.heard)
	}
	r.world.Refuse = "list"
	check("the engine can't be asked", r.send(t, attempts.Result, 50), "not known", 2)
	r.want(t, "nothing was seen", 3, "START_ARMED ADMITTED")
	r.world.Refuse, r.Keeper = "", stopping{r.keeper, r.db, "SEEN_RUNNING", "refused"}
	check("what was seen can't be saved", r.send(t, attempts.Result, 50), "not known", 2)
	r.Keeper = r.keeper
	check("progress", r.send(t, attempts.Progress, 51), "released", 3) // its new pane is looked at too
	r.want(t, "seen for the message", 3, running)
	check("the same result again", r.send(t, attempts.Result, 50), "released", 0)
	r.launch(t, 4)
	r.world.Calls = nil
	r.Keeper = unread{r.keeper}
	check("the launches can't be read", r.send(t, attempts.Progress, 52), "not known", 2)
	r.Keeper = r.keeper
	r.want(t, "only one is settled", 4, "START_ARMED ADMITTED")
	r.attempt = attempttest.ID("att", 3)
	r.looking.Lock() // another look goes on, and doesn't end
	defer r.looking.Unlock()
	brief, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if isRunning, known := r.Running(brief, attempttest.ID("att", 4)); isRunning || known {
		t.Error("known without a look")
	}
	if isRunning, known := r.Running(ctx, r.attempt); !isRunning || !known {
		t.Error("a look, though it was seen running")
	}
}

// ends lets the last container end.
func (r *rig) ends() {
	c := &r.world.Containers[len(r.world.Containers)-1]
	c.State, c.Finished, c.Code = launcher.Ended, start.Add(time.Minute), 3
}

// What came before the end is judged before the end is saved, and "not known" ends its wait.
func TestAMessageAndTheEnd(t *testing.T) {
	r := begin(t)
	r.launch(t, 3)
	r.launch(t, 4)
	r.launch(t, 5)
	r.ends()
	if got := r.send(t, attempts.Result, 50); got != "released" {
		t.Error(got)
	}
	r.want(t, "judged as from one that ran", 5, running)
	r.want(t, "another one is left to the next look", 4, "START_ARMED ADMITTED")
	r.look(t)
	if l := r.want(t, "after the result", 5, "ENDED DRAINING"); l.Exit == nil || l.Exit.Code != 3 {
		t.Errorf("%+v", l.Exit)
	}
	if isRunning, known := r.Running(ctx, r.attempt); isRunning || !known {
		t.Error("it runs after its end")
	}
	r.launch(t, 6)
	r.world.Refuse = "list"
	if got := r.send(t, attempts.Result, 60); got != "not known" {
		t.Error(got)
	}
	r.world.Refuse = ""
	r.ends()
	r.look(t)
	r.want(t, "nobody waits", 6, "ENDED DRAINING")
	if got := r.send(t, attempts.Result, 60); got != "rejected not_running" {
		t.Error("the same result, sent later:", got)
	}
	r.launch(t, 7)
	r.ends()
	if got := r.send(t, attempts.Progress, 70); got != "released" {
		t.Error("a message that is not a result:", got)
	}
	r.want(t, "judged as from one that ran, too", 7, running)
	r.look(t)
	r.want(t, "after the progress", 7, "ENDED DRAINING")
	r.launch(t, 8)
	r.world.Refuse = "panes"
	_ = r.Look(ctx)
	r.world.Refuse = ""
	r.look(t)
	r.want(t, "its pane was found later", 8, "PANE_KNOWN RUNNING")
	pane, _ := r.Running(ctx, r.attempt)
	r.world.Is = herdr.StateLost
	r.look(t)
	r.want(t, "its pane was lost", 8, "PANE_LOST RUNNING")
	if without, _ := r.Running(ctx, r.attempt); !pane || !without {
		t.Error("it runs, whatever became of its pane:", pane, without)
	}
}

func TestAContainerThatNoStepAllows(t *testing.T) {
	r := begin(t)
	stranger := strings.Repeat("e", 64)
	config := func(c launcher.Container, key string, value any) launcher.Container {
		c.Config = maps.Clone(c.Config)
		c.Config[key] = value
		return c
	}
	n := 3
	for name, change := range map[string]func(c launcher.Container) []launcher.Container{
		"a second one": func(c launcher.Container) []launcher.Container {
			two := c
			two.ID, two.Name = stranger, "other"
			return []launcher.Container{c, two}
		},
		"another ID": func(c launcher.Container) []launcher.Container { c.ID = stranger; return []launcher.Container{c} },
		"another user": func(c launcher.Container) []launcher.Container {
			return []launcher.Container{config(c, "User", "20009:20009")}
		},
		"another label": func(c launcher.Container) []launcher.Container {
			return []launcher.Container{config(c, "Labels", map[string]any{launcher.AttemptLabel: r.attempt, "more": "x"})}
		},
		"of no attempt": func(c launcher.Container) []launcher.Container {
			return []launcher.Container{c, {ID: stranger, Name: "x"}}
		},
		"of an attempt that was not claimed": func(c launcher.Container) []launcher.Container {
			other := launcher.Spec{Name: "prifly-" + attempttest.ID("att", 26), Labels: map[string]string{launcher.AttemptLabel: attempttest.ID("att", 26)}}.Made()
			other.ID = stranger
			return []launcher.Container{c, other}
		},
	} {
		r.launch(t, n)
		was := slices.Clone(r.world.Containers)
		r.world.Containers = append(was[:len(was)-1:len(was)-1], change(was[len(was)-1])...)
		strange := r.world.Containers[len(r.world.Containers)-1].ID
		r.look(t)
		if err := r.Launch(ctx, r.plan(t, n+1)); !errors.Is(err, ErrStopped) || !strings.Contains(err.Error(), strange) || strings.Contains(err.Error(), ", ") {
			t.Errorf("%s: %v", name, err)
		}
		r.world.Containers, r.world.Refuse = was, "list"
		if err := r.Look(ctx); !errors.Is(err, lost) || r.Stopped() == "" {
			t.Errorf("%s: a list that failed ended the stop: %v", name, err)
		}
		r.world.Refuse, r.Keeper = "", unread{r.keeper}
		if err := r.Look(ctx); !errors.Is(err, lost) || !strings.Contains(r.Stopped(), strange) {
			t.Errorf("%s: launches that can't be read changed the stop: %v", name, err)
		}
		r.Keeper = r.keeper
		if r.look(t); r.Stopped() != "" {
			t.Errorf("%s: it goes on: %s", name, r.Stopped())
		}
		n++
	}
	r.Keeper = stopping{r.keeper, r.db, "START_ARMED", "refused"}
	if err := r.Launch(ctx, r.plan(t, n)); err == nil {
		t.Error("launched")
	}
	r.world.Containers[len(r.world.Containers)-1].State = launcher.Running
	if r.look(t); !strings.Contains(r.Stopped(), attempttest.Container(r.attempt)) {
		t.Error("a start that no step allows goes unnoticed")
	}
}
