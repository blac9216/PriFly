//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
)

func TestWhatComesNextIsStarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log, did []string
		var down error
		waits := fmt.Errorf("not now: %w", candidate.ErrNotYet)
		unlaunched := []string{"later", "old", "older"} // since before the restart
		f := &Following{Every: time.Minute, Log: func(s string) { log = append(log, s) },
			Going: func(context.Context) ([]string, error) { return []string{"a", "b", "c"}, down },
			Start: func(_ context.Context, item string) (string, error) {
				did = append(did, "start "+item)
				if item == "c" && down == nil {
					unlaunched = append(unlaunched, "new")
				}
				return "", map[string]error{"a": waits, "b": errors.New("no Route")}[item]
			},
			Unlaunched: func(context.Context) ([]string, error) { return unlaunched, down },
			Launch: func(_ context.Context, attempt string) error {
				if did = append(did, "launch "+attempt); attempt == "new" { // the last one of the first look
					unlaunched, down = nil, errors.New("no database")
				}
				return map[string]error{"later": waits, "old": errors.New("no user is free")}[attempt]
			}}
		ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
		defer stop()
		f.Run(ctx) // it looks twice
		starts := []string{"start a", "start b", "start c"}
		if want := slices.Concat(starts, []string{"launch later", "launch old", "launch older", "launch new"}, starts); !slices.Equal(did, want) {
			t.Errorf("%q", did)
		}
		if want := []string{"what b needs next: no Route\nthe launch of old: no user is free", "no database\nwhat b needs next: no Route\nno database"}; !slices.Equal(log, want) {
			t.Errorf("%q", log)
		}
	})
}
