//go:build linux

package workerdocker

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// again is s after a restart of this process.
func (s *Doors) again() *Doors { return &Doors{Engine: s.Engine, Keep: s.Keep, Given: s.Given} }

// A cleanup that fails for too long makes the engine DIRTY, for every process, until all of it is proved.
func TestDirty(t *testing.T) {
	s, e := doors(t, begin(t).Keeper)
	defer func() { now = time.Now }()
	at := time.Now()
	now = func() time.Time { return at }
	s.fill(t, 3)
	s.fill(t, 4)
	e.change(func() { e.stays = true })
	for i, c := range []struct {
		later time.Duration
		off   bool
		dirty bool
	}{{0, false, false}, {time.Hour, false, false}, {time.Hour, true, false}, {Patience/2 - time.Minute, false, false}, {time.Minute - 1, false, false}, {1, false, true}} { // the first hour counts as half of Patience, the second not at all
		at = at.Add(c.later)
		if c.off {
			s = s.again() // what was tried isn't forgotten
		}
		if err := s.Clean(); i > 0 && !errors.Is(err, ErrDirty) || s.Retire(ctx, att(3)) == nil || i > 2 && s.Retire(ctx, att(4)) == nil || (s.Dirty() != "") != c.dirty { // the other one fails for a minute too
			t.Error(i, err, s.Dirty())
		}
	}
	for _, s := range []*Doors{s, s.again()} {
		if got, err := s.Affected(ctx); err != nil || !slices.Equal(got, []string{att(3), att(4)}) || !strings.Contains(s.Dirty(), att(3)) || !strings.Contains(s.Dirty(), "5m0s") || !strings.Contains(s.Dirty(), "remove its two volumes") {
			t.Error(got, err, s.Dirty())
		}
	}
	e.change(func() { e.refuse = map[string]int{"GET /info": 500} })
	if got, err := s.Affected(ctx); err != nil || len(got) != 2 {
		t.Error("they are affected whatever the engine says now: ", got, err)
	}
	e.change(func() { e.refuse, e.stays = nil, false })
	must(t, s.Retire(ctx, att(3)))
	for _, s := range []*Doors{s, s.again()} {
		if s.Clean() == nil || strings.Contains(s.Dirty(), att(3)) || !strings.Contains(s.Dirty(), att(4)+" had there can't be proved gone, after 1m0s of tries: /containers/") {
			t.Error("another attempt's cleanup says nothing about this one: ", s.Dirty())
		}
	}
	must(t, errors.Join(s.Retire(ctx, att(4)), s.Clean()))
	e.change(func() { e.id = "engine-2" }) // that is nothing to an attempt that is over
	for _, s := range []*Doors{s, s.again()} {
		if got, err := s.Affected(ctx); len(got) != 0 || err != nil || s.Dirty() != "" {
			t.Error(got, err, s.Dirty())
		}
	}
}

// An attempt stays with its engine. One that doesn't answer isn't another one, and what the first had ended with it.
func TestAnotherEngine(t *testing.T) {
	r := begin(t)
	s, e := doors(t, r.Keeper)
	s.fill(t, 3)
	d := s.mine(t, 4)
	e.change(func() { e.id, e.boxes, e.calls = "engine-2", nil, nil })
	s.begins(t, 3, "took the place")
	s = s.again()
	if got, err := s.Affected(ctx); !slices.Equal(got, []string{att(3), att(4)}) || err != nil || s.Dirty() != "" || len(e.calls) != 0 {
		t.Error(got, err, s.Dirty(), e.calls)
	}
	if err := s.begin(&Door{Access: d.Access, id: "engine-2"}); !errors.Is(err, ErrReplaced) {
		t.Error("it goes on with half of what it had: ", err)
	}
	e.change(func() { e.refuse = map[string]int{"GET /info": 500} })
	if got, err := s.Affected(ctx); len(got) != 0 || err == nil {
		t.Error(got, err)
	}
	s.want(t, 4, "POST /networks/create", object{"Name": "x"}, 500, "refused")
	must(t, errors.Join(s.Retire(ctx, att(3)), s.Retire(ctx, att(4))))
	if got, err := s.Affected(ctx); len(got) != 0 || err != nil || r.steps(t) != "" {
		t.Error("without an attempt, nobody asks: ", got, err, r.steps(t))
	}
}

// Without its file nothing is known, so new work waits. What the engine shows still ends an attempt, and after the last
// one the file is written anew.
func TestAStateThatCantBeRead(t *testing.T) {
	s, e := doors(t, begin(t).Keeper)
	d := s.mine(t, 3)
	must(t, os.WriteFile(s.file(), []byte("{"), 0o600))
	s = s.again()
	held := map[string][]string{att(3): nil}
	settle := func() error { return s.Settle(ctx, func() (map[string][]string, error) { return held, nil }) }
	retire := func() error { return s.Retire(ctx, att(3)) }
	for i, c := range []struct {
		lose string
		do   func() error
		ok   bool
	}{{"GET /containers", retire, false}, {"", retire, true}, {"", settle, true}, {"GET /volumes", func() error { clear(held); return settle() }, false}} {
		e.change(func() { e.lose = c.lose })
		got, err := s.Affected(ctx)
		if (c.do() == nil) != c.ok || err == nil || s.Clean() == nil || s.begin(&Door{Access: d.Access}) == nil || !strings.Contains(s.Dirty(), "by itself") {
			t.Error(i, got, err, s.Dirty())
		}
	}
	e.change(func() { e.lose = "" })
	must(t, errors.Join(settle(), s.again().Clean())) // also after a restart
	s.mine(t, 4)
	must(t, settle()) // what can be read stays
	for _, s := range []*Doors{s, s.again()} {
		if s.Clean() != nil || s.Dirty() != "" || len(s.state.Engines) != 1 {
			t.Error(s.Clean(), s.Dirty(), s.state)
		}
	}
	if e.change(func() { e.lose = "GET /containers" }); s.Retire(ctx, att(4)) == nil || !errors.Is(s.Clean(), ErrDirty) {
		t.Error("a failure counts again: ", s.Clean())
	}
}

// If the state can't be written, no attempt begins, and what failed is known all the same.
func TestAStateThatCantBeWritten(t *testing.T) {
	s, e := doors(t, begin(t).Keeper)
	d := s.mine(t, 3)
	must(t, errors.Join(os.Mkdir(s.file()+".new", 0o700), os.Mkdir(filepath.Join(s.Given, att(4)), 0o755)))
	for range 2 {
		if err := s.begin(&Door{Access: Access{Attempt: att(4)}, id: "engine-1"}); err == nil || s.open[att(4)] != nil {
			t.Error("its engine would be forgotten")
		}
	}
	e.change(func() { e.refuse = map[string]int{"GET": 500} })
	if s.Retire(ctx, d.Attempt) == nil || !errors.Is(s.Clean(), ErrDirty) {
		t.Error(s.Clean())
	}
	e.change(func() { e.refuse = nil })
	if s.Retire(ctx, d.Attempt) == nil {
		t.Error("after a restart it would still be known as failed")
	}
	must(t, os.Remove(s.file()+".new"))
	must(t, errors.Join(s.Retire(ctx, d.Attempt), s.again().Clean()))
}
