package publication

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// The pauses before the later rounds of a step that failed (D4 amendment 1, R4).
const firstPause, longestPause = 30 * time.Second, 5 * time.Minute

// ErrStops says that the lane stays blocked until PriFly is started again: no later round starts by itself.
var ErrStops = errors.New("the group can't go on by itself: once the storage works again, start PriFly again")

// round is one more try to publish p. A later one pays from the ticket's reserve.
func (l *Lane) round(ctx context.Context, p *pending) error {
	if p.stops {
		return p.failed
	}
	ticket, end, err := p.ticket.Round()
	if err != nil {
		return l.stop(p, err)
	}
	err = l.publish(ctx, p.group, ticket)
	over := end()
	if err == nil {
		return nil
	}
	helpless := over != nil || ticket.Refused()
	for _, e := range l.Helpless {
		helpless = helpless || errors.Is(err, e)
	}
	if helpless {
		return l.stop(p, errors.Join(err, over))
	}
	return err
}

func (l *Lane) stop(p *pending, err error) error {
	l.mu.Lock()
	p.stops, p.next = true, time.Time{}
	l.mu.Unlock()
	err = fmt.Errorf("%w: %w", ErrStops, err)
	if l.OnStop != nil {
		l.OnStop(err)
	}
	return err
}

// Next says when the pending group is tried again by itself. It is zero if none is pending, one is being tried, or it stops.
func (l *Lane) Next() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.pending; p != nil && !p.busy {
		return p.next
	}
	return time.Time{}
}

// Keep tries a pending group again after each failure, until ctx ends.
func (l *Lane) Keep(ctx context.Context) {
	var last *pending
	pause := firstPause
	for {
		select {
		case <-l.failed:
		case <-ctx.Done():
			return
		}
		l.mu.Lock()
		p := l.pending
		if p == nil || p.busy || p.stops {
			l.mu.Unlock()
			continue
		}
		if p != last {
			last, pause = p, firstPause
		}
		p.next = time.Now().Add(pause)
		l.mu.Unlock()
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return
		}
		pause = min(2*pause, longestPause)
		_ = l.Retry(ctx)
	}
}
