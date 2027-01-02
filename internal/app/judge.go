//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
)

// Results judges what Workers hand in, once their attempts are over.
type Results[Verdict any] struct {
	By interface { // a candidate.Judge, or a review.Judge
		Waiting(context.Context) ([]string, error)
		Judge(ctx context.Context, attempt string) (Verdict, error)
		GiveUp(ctx context.Context, attempt string, why error) (Verdict, error)
	}
	Every time.Duration
	Log   func(string)
	tried map[string]failures
}

type failures struct {
	n    int
	next time.Time // it isn't asked for before
	said string    // why it isn't ready yet, as it was logged
}

// waits is how long a result waits after its first and its second failure. The third is the last.
var waits = [...]time.Duration{10 * time.Minute, time.Hour}

// Run judges at once and then at intervals, until ctx ends. What was handed in before a restart is found again.
func (c *Results[Verdict]) Run(ctx context.Context) {
	c.tried = map[string]failures{}
	tick := time.NewTicker(c.Every)
	defer tick.Stop()
	for ctx.Err() == nil {
		if err := c.look(ctx); err != nil && ctx.Err() == nil {
			c.Log(err.Error())
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// look judges each result that waits. One that can't be checked three times is given up, and that is saved: the owner
// learns of it from there (#965). It judges one after the other: a folder that makes Git wait until its limit holds up the
// others for five minutes at each of its three tries.
func (c *Results[Verdict]) look(ctx context.Context) error {
	waiting, err := c.By.Waiting(ctx)
	for _, attempt := range waiting {
		f := c.tried[attempt]
		if time.Now().Before(f.next) {
			continue
		}
		_, e := c.By.Judge(ctx, attempt)
		if e == nil {
			delete(c.tried, attempt)
			continue
		}
		early := errors.Is(e, candidate.ErrNotYet)
		if early && f.said == e.Error() {
			continue
		}
		err = errors.Join(err, fmt.Errorf("the result of %s: %w", attempt, e))
		switch {
		case ctx.Err() != nil:
		case early:
			f.said = e.Error()
			c.tried[attempt] = f
		case f.n < len(waits):
			c.tried[attempt] = failures{n: f.n + 1, next: time.Now().Add(waits[f.n])}
		default:
			if _, e = c.By.GiveUp(ctx, attempt, errors.New(strings.ToValidUTF8(e.Error(), "\ufffd"))); e == nil {
				delete(c.tried, attempt)
			}
			err = errors.Join(err, e)
		}
	}
	return err
}
