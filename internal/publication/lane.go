package publication

import (
	"context"
	"sync"

	"github.com/blac9216/PriFly/internal/query"
)

// Lane lets one group through at a time.
type Lane struct {
	*publisher

	turn    chan struct{} // held while a group is pending
	mu      sync.Mutex
	pending *pending
}

// pending is the group that holds the lane.
type pending struct {
	group  Group
	busy   bool          // a call to the port is running
	done   chan struct{} // closed once it is published
	failed error         // the last attempt's error
}

// New returns a lane. snapshot serves the published position, from which dir's copies go on.
// Commands that were committed after it become the pending group: call Retry to publish them.
func New(ctx context.Context, db Local, port Port, snapshot *query.Snapshot, dir string) (*Lane, error) {
	p, err := newPublisher(ctx, db, port, snapshot, dir)
	if err != nil {
		return nil, err
	}
	l := &Lane{publisher: p, turn: make(chan struct{}, 1)}
	g, err := l.committed(ctx)
	if err != nil {
		return nil, err
	}
	if g.Last != 0 {
		l.turn <- struct{}{}
		l.pending = &pending{group: g, done: make(chan struct{})}
	}
	return l, nil
}

// Pending returns the group that holds the lane, if any, and why its last attempt failed. It
// is provisional: nothing in it may be shown as done.
func (l *Lane) Pending() (g Group, failed error, holds bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending == nil {
		return Group{}, nil, false
	}
	return l.pending.group, l.pending.failed, true
}

// Retry tries to publish the pending group, and releases it once readers see it. After an error
// the lane stays blocked with the same group, and the caller retries: the lane does not by
// itself. A group that is proved published is not published again. It does nothing if none is
// pending or an attempt runs.
func (l *Lane) Retry(ctx context.Context) (err error) {
	l.mu.Lock()
	p := l.pending
	if p == nil || p.busy {
		l.mu.Unlock()
		return nil
	}
	p.busy = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		p.busy, p.failed = false, err
		l.mu.Unlock()
	}()
	if err := l.publish(ctx, p.group); err != nil {
		return err
	}
	l.release(p)
	return nil
}

// release opens the lane again.
func (l *Lane) release(p *pending) {
	l.mu.Lock()
	l.pending = nil
	l.mu.Unlock()
	close(p.done)
	<-l.turn
}
