//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

func (r *rig) see(t *testing.T, n int) saved.Observed {
	t.Helper()
	o, err := r.Observe(ctx, att(n))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestObserve(t *testing.T) {
	r := begin(t)
	r.Hide = func(_ context.Context, s string) (string, error) { return strings.ReplaceAll(s, "k&y", "***"), nil }
	r.Saving = func(attempt string) string { return "k&y.txt of " + attempt }
	stop := r.run(t)
	defer func() { stop() }()
	for _, id := range []string{att(1)[:30], attempttest.ID("wi", 1)} {
		if _, err := r.Observe(ctx, id); !errors.Is(err, saved.ErrNoAttempt) {
			t.Error(id, err)
		}
	}
	if o := r.see(t, 1); o.State != "ADMITTED" || o.Container != "" || o.Role == "" {
		t.Errorf("never launched: %+v", o)
	}
	if err := errors.Join(r.Launch(ctx, r.plan(t, 1)), r.Launch(ctx, r.plan(t, 2))); err != nil {
		t.Fatal(err)
	}
	until(t, "it is seen", func() bool { return r.send(t, 1, 1, 10, attempts.Progress) == "released" })
	r.heard(att(2), attempts.Message{Kind: attempts.Blocker, Body: json.RawMessage("2")})  // only progress is shown
	r.heard(att(3), attempts.Message{Kind: attempts.Progress, Body: json.RawMessage("3")}) // its socket is closed by now
	until(t, "its pane is saved", func() bool { return r.see(t, 1).Pane != "" && !r.see(t, 1).Started.IsZero() })
	r.Change(func() { r.Shows = "a k&y" })
	if o := r.see(t, 1); o.State != "RUNNING" || o.Container != "running" || o.Pane != "running" || o.Shows != "a ***" || !o.Cut || strings.TrimSpace(string(o.Progress)) != "1" ||
		o.Told.IsZero() || o.Saving != "***.txt of "+att(1) || o.Item == "" || o.Attempt != att(1) || o.Result+o.Waits+o.Cancelled != "" {
		t.Errorf("%+v", o)
	}
	if o := r.see(t, 2); o.Progress != nil || len(r.last) != 1 {
		t.Errorf("another one's progress: %+v", o)
	}
	none := saved.Held{Launch: saved.Launch{Pane: &saved.Pane{None: true}}} // no create is saved, and its pane is lost
	if w := r.Arms.Watch(ctx, none); w.Container != nil || w.Pane != "" {
		t.Errorf("%+v", w)
	}
	r.heard(att(1), attempts.Message{Kind: attempts.Progress, Body: json.RawMessage(`{"a":"x","b":"\u006b\u0026y"}`)})
	var said string
	if o := r.see(t, 1); json.Unmarshal(o.Progress, &said) != nil || said != "{\n \"a\": \"x\",\n \"b\": \"***\"\n}\n" {
		t.Errorf("a secret in its progress: %s", o.Progress)
	}
	r.Hide = func(context.Context, string) (string, error) { return "a k&y", errors.New("no scanner") }
	if o := r.see(t, 1); o.Shows != "[no scanner]" || string(o.Progress) != `"[no scanner]"` || o.Saving != "[no scanner]" {
		t.Errorf("%+v", o)
	}
	r.Saving = nil // nobody knows
	r.Change(func() { r.Refuse = "list" })
	if o := r.see(t, 1); !strings.HasPrefix(o.Container, "not known: ") || o.Saving != "" || o.State != "RUNNING" {
		t.Errorf("%+v", o)
	}
	r.Change(func() { r.Refuse = "look" })
	if o := r.see(t, 1); !strings.HasPrefix(o.Pane, "unknown: ") || o.Shows != "" || o.Container != "running" {
		t.Errorf("%+v", o)
	}
}

// Its container and its pane have ended, or are gone. That is no proof, and it isn't called ended for it.
func TestWhatIsSeenIsNoEnd(t *testing.T) {
	r := two(t)
	r.Saving = func(string) string { return "saved" }
	r.Hide = func(_ context.Context, s string) (string, error) { return s, nil }
	until(t, "its pane is saved", func() bool { return r.see(t, 1).Pane != "" })
	r.Change(func() {
		r.Refuse, r.Is, r.Why, r.Containers[0].State = "remove", herdr.StateEnded, "it exited", launcher.Ended
	})
	if o := r.see(t, 1); o.Pane != "ended: it exited" || o.Container != "ended" || o.Saving+o.Result != "" || o.State == "TERMINATED" {
		t.Errorf("%+v", o)
	}
	if o := r.see(t, 2); o.Container != "running" || o.Saving != "saved" {
		t.Errorf("another one: %+v", o)
	}
	r.Change(func() { r.Containers = r.Containers[1:] })
	if o := r.see(t, 1); o.Container != "there is none" || o.Result != "" || o.State == "TERMINATED" {
		t.Errorf("%+v", o)
	}
}

func TestTheOwnerCancels(t *testing.T) {
	r := two(t)
	r.Hide = func(_ context.Context, s string) (string, error) { return s, nil }
	r.Change(func() { r.Refuse = "remove" })
	c := store.Command{ID: attempttest.ID("cmd", 77), Actor: attempttest.ID("act", 2), Correlation: "x"}
	first, err := r.Keeper.Cancel(ctx, c, att(1), "not needed")
	if err != nil || first.Disposition != publication.Released {
		t.Fatal(first, err)
	}
	// Its reply was lost: the same command again gets the same answer. Another one finds it closed.
	if again, err := r.Keeper.Cancel(ctx, c, att(1), "not needed"); err != nil || again.Disposition != first.Disposition || again.Sequence != first.Sequence {
		t.Error(again, err)
	}
	for _, other := range [][2]string{{att(1), "another reason"}, {att(2), "not needed"}} {
		if _, err := r.Keeper.Cancel(ctx, c, other[0], other[1]); !errors.Is(err, publication.ErrConflict) {
			t.Error(other, err)
		}
	}
	c.ID = attempttest.ID("cmd", 78)
	for _, none := range []string{att(1)[:30], attempttest.ID("wi", 1)} {
		if _, err := r.Keeper.Cancel(ctx, c, none, "not needed"); !errors.Is(err, saved.ErrNoAttempt) {
			t.Error(none, err)
		}
	}
	if _, err := r.Keeper.Cancel(ctx, c, att(1), "not needed"); !errors.Is(err, saved.ErrClosed) {
		t.Error("cancelled twice:", err)
	}
	until(t, "it says why its end isn't proved", func() bool { return r.see(t, 1).Waits != "" })
	if o := r.see(t, 1); o.State != "DRAINING" || o.Cancelled != "not needed" || o.Result != "" {
		t.Errorf("%+v", o)
	}
	if o := r.see(t, 2); o.State != "RUNNING" || o.Waits+o.Cancelled != "" {
		t.Errorf("another one: %+v", o)
	}
	r.Change(func() { r.Refuse = "" })
	until(t, "it is ended", func() bool { return r.see(t, 1).Result == "CANCELLED" })
	if o := r.see(t, 1); o.State != "TERMINATED" || o.Waits+o.Container+o.Pane != "" || o.Cancelled != "not needed" {
		t.Errorf("%+v", o)
	}
	until(t, "only the other one's progress is kept", func() bool { r.Attempts.mu.Lock(); defer r.Attempts.mu.Unlock(); return len(r.last) == 1 })
}
