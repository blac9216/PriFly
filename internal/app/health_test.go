//go:build linux

package app

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/publication"
)

type lately struct {
	group  publication.Group
	failed error
	held   string
	now    time.Time
}

func (w *lately) Pending() (publication.Group, error, bool) {
	return w.group, w.failed, w.group.Commands != nil
}

func (w *lately) health() *Health {
	return &Health{Lane: w, Held: func() string { return w.held }, Now: func() time.Time { return w.now }}
}

var noon = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func TestSavingIsHealthy(t *testing.T) {
	a, b := publication.Group{First: 5, Last: 6, Commands: []string{"a"}}, publication.Group{First: 5, Last: 5, Commands: []string{"b"}}
	next := publication.Group{First: 7, Last: 7, Commands: []string{"a"}}
	for name, looks := range map[string][]struct {
		at    int // seconds
		group publication.Group
		held  string
		want  string
	}{
		"nothing to save for long":       {{0, publication.Group{}, "", ""}, {900, publication.Group{}, "", ""}, {905, a, "", ""}},
		"one that waits":                 {{0, publication.Group{}, "", ""}, {5, a, "", ""}, {60, a, "", ""}, {61, a, "", "since 12:00:00: no network"}, {500, a, "", "since 12:00:00"}, {505, publication.Group{}, "", ""}},
		"it waits at the first look":     {{0, a, "", ""}, {60, a, "", ""}, {61, a, "", "since 12:00:00"}},
		"one after another":              {{0, a, "", ""}, {40, a, "", ""}, {50, b, "", ""}, {100, b, "", ""}, {101, b, "", "since 12:00:40"}},
		"the same command in a new one":  {{0, a, "", ""}, {40, a, "", ""}, {50, next, "", ""}, {100, next, "", ""}, {101, next, "", "since 12:00:40"}},
		"a hold counts at once and ends": {{0, a, "the audit is late", "saving is held: the audit is late"}, {1, a, "", ""}},
	} {
		w := &lately{failed: errors.New("no network")}
		h := w.health()
		for _, l := range looks {
			w.now, w.group, w.held = noon.Add(time.Duration(l.at)*time.Second), l.group, l.held
			if got := h.Bad(); (got == "") != (l.want == "") || !strings.Contains(got, l.want) {
				t.Errorf("%s, after %d s: %q, want %q", name, l.at, got, l.want)
			}
		}
	}
}

func TestNothingIsLaunchedWhileSavingIsBad(t *testing.T) {
	r := begin(t)
	var open atomic.Bool
	open.Store(true)
	r.Bad = (&Health{Lane: &lately{}, Now: time.Now, Held: func() string { return map[bool]string{true: "a stored file is damaged"}[open.Load()] }}).Bad
	stop := r.run(t)
	defer func() { stop() }()
	if err := r.Launch(ctx, r.plan(t, 1)); !errors.Is(err, ErrMissing) || !strings.Contains(err.Error(), "saving is held: a stored file is damaged") || r.claimed(t, 1) {
		t.Error(err)
	}
	open.Store(false)
	if err := r.Launch(ctx, r.plan(t, 1)); err != nil {
		t.Error(err)
	}
}
