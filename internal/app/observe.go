//go:build linux

package app

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/launcher"
)

// word is what a Worker said of its progress.
type word struct {
	body json.RawMessage
	at   time.Time
}

// heard keeps the last progress of an attempt until its socket is closed. It is lost with the controller, and proves
// nothing.
func (a *Attempts) heard(attempt string, m attempts.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if m.Kind != attempts.Progress || a.sockets[attempt] == nil {
		return
	}
	if a.last == nil {
		a.last = map[string]word{}
	}
	a.last[attempt] = word{m.Body, a.Keeper.Now()}
}

// Observe shows one attempt. Whoever stops asking changes nothing.
func (a *Attempts) Observe(ctx context.Context, attempt string) (o saved.Observed, err error) {
	s, found, err := a.Keeper.Seen(ctx, attempt)
	if err != nil {
		return o, err
	} else if !found {
		return o, saved.ErrNoAttempt
	}
	o = saved.Observed{Attempt: attempt, Item: s.WorkItem, Role: s.Role, State: s.State, Step: s.Step, Cancelled: s.Cancelled, Result: s.Result, Started: s.Started}
	if s.Step == "" || s.Over() {
		return o, nil // nothing of it is there
	}
	w := a.Arms.Watch(ctx, s.Held)
	switch {
	case w.Unseen != nil:
		o.Container = "not known: " + w.Unseen.Error()
	case w.Container == nil:
		o.Container = "there is none"
	default:
		o.Container = string(w.Container.State)
	}
	if o.Pane = string(w.Pane); w.PaneWhy != "" {
		o.Pane += ": " + w.PaneWhy
	}
	o.Shows, o.Cut, o.Waits = a.shown(ctx, string(w.Shows)), w.Cut, w.Waits
	if w.Container != nil && w.Container.State == launcher.Running && a.Saving != nil {
		o.Saving = a.shown(ctx, a.Saving(attempt)) // it can name the Worker's files
	}
	a.mu.Lock()
	last := a.last[attempt]
	a.mu.Unlock()
	o.Told = last.at
	var said any
	if json.Unmarshal(last.body, &said) != nil {
		return o, nil
	}
	var plain strings.Builder // without an escape that hides a secret, and with a line for each value
	e := json.NewEncoder(&plain)
	e.SetEscapeHTML(false)
	e.SetIndent("", " ")
	if err := e.Encode(said); err != nil {
		return o, err
	}
	o.Progress = json.RawMessage(plain.String())
	if safe := a.shown(ctx, plain.String()); safe != plain.String() {
		o.Progress, err = json.Marshal(safe)
	}
	return o, err
}

// shown is a text that a Worker had a part in, without its secrets.
func (a *Attempts) shown(ctx context.Context, text string) string {
	if text == "" {
		return ""
	}
	safe, err := a.Hide(ctx, text)
	if err != nil {
		return "[" + err.Error() + "]"
	}
	return safe
}
