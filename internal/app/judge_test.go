//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/review"
)

// judge is a stand-in: what waits and what it says of each. It notes when it is asked, but for "early" only how often.
type judge struct {
	waiting      map[string]error
	fails        error // of the list, and of giving up
	changes      map[int]func()
	asked        []string
	looks, early int // one look a minute
}

func (j *judge) Waiting(context.Context) (out []string, _ error) {
	if change := j.changes[j.looks]; change != nil {
		change()
	}
	j.looks++
	return slices.Sorted(maps.Keys(j.waiting)), j.fails
}

func (j *judge) Judge(_ context.Context, attempt string) (c candidate.Candidate, _ error) {
	err := j.waiting[attempt]
	if attempt == "early" {
		j.early++
	} else if j.asked = append(j.asked, fmt.Sprint(attempt, j.looks-1)); err == nil {
		delete(j.waiting, attempt)
	}
	return c, err
}

func (j *judge) GiveUp(_ context.Context, attempt string, why error) (c candidate.Candidate, _ error) {
	if j.asked = append(j.asked, "give up "+attempt+": "+why.Error()); j.fails == nil {
		delete(j.waiting, attempt)
	}
	return c, j.fails
}

var _ = Results[review.Verdict]{By: (*review.Judge)(nil)}

func TestResultsAreJudged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bad, down, log := errors.New("no disk\xff"), errors.New("no database"), []string{}
		j := &judge{waiting: map[string]error{"a": nil, "b": bad, "early": fmt.Errorf("x: %w", candidate.ErrNotYet)}}
		j.changes = map[int]func(){70: func() { j.fails = down }, 72: func() { j.fails = nil },
			100: func() { j.waiting["b"] = bad }, 105: func() { j.waiting["b"] = nil }, // what was given up, or worked, begins anew
			120: func() { j.waiting["b"] = bad; j.waiting["early"] = fmt.Errorf("y: %w", candidate.ErrNotYet) },
			125: func() { j.waiting["b"] = fmt.Errorf("z: %w", candidate.ErrNotYet) }, 131: func() { j.waiting["b"] = bad }} // which forgets no failure
		ctx, stop := context.WithTimeout(t.Context(), 200*time.Minute+time.Second)
		defer stop()
		(&Results[candidate.Candidate]{By: j, Every: time.Minute, Log: func(s string) { log = append(log, s) }}).Run(ctx)
		up := "give up b: no disk\ufffd"
		if want := []string{"a0", "b0", "b10", "b70", up, "b71", up, "b72", up, "b100", "b110", "b120", "b130", "b131", "b191", up}; !slices.Equal(j.asked, want) {
			t.Errorf("%q, want %q", j.asked, want)
		}
		if j.looks != 201 || j.early != j.looks {
			t.Errorf("%d looks, and what isn't ready was asked for %d times", j.looks, j.early)
		}
		failed, early := "the result of b: "+bad.Error(), ": "+candidate.ErrNotYet.Error()
		want := []string{failed + "\nthe result of early: x" + early, failed, "no database\n" + failed + "\nno database", "no database\n" + failed + "\nno database", failed, failed, failed + "\nthe result of early: y" + early, "the result of b: z" + early, failed, failed}
		if !slices.Equal(log, want) {
			t.Errorf("%q", log)
		}
	})
}
