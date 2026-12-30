package publication

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// Lane lets one group through at a time.
type Lane struct {
	*publisher
	types      map[string]Type
	generation int64
	tickets    Tickets

	turn    chan struct{} // held from the check of a command until its group is published
	mu      sync.Mutex
	pending *pending
	queue   []*caller // in the order in which they arrived
	arrived int64
}

// noRoom says that a group has no ticket, so nothing is sent for it. It is closed when it is worth
// asking again.
type noRoom <-chan struct{}

func (noRoom) Error() string { return "there is no room for the group's publication" }

// pending is the group that holds the lane.
type pending struct {
	group  Group
	ticket *r2transport.Ticket // nil after a restart, until there is one
	busy   bool                // a call to the port is running
	done   chan struct{}       // closed once it is published
	failed error               // the last attempt's error
}

// New returns a lane. snapshot serves the published position, from which dir's copies go on.
// Commands that were committed after it become the pending group: call Retry to publish them.
func New(ctx context.Context, db Local, port Port, snapshot *query.Snapshot, types map[string]Type, generation int64, dir string, tickets Tickets) (*Lane, error) {
	p, err := newPublisher(ctx, db, port, snapshot, dir)
	if err != nil {
		return nil, err
	}
	l := &Lane{publisher: p, types: types, generation: generation, tickets: tickets, turn: make(chan struct{}, 1)}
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

// Decide says what a command changes, from the published state alone. It returns the write
// without its command, or a rejection. It holds the lane, so it must end with its caller's context.
type Decide func(published *store.View) (store.Write, error)

// Submit runs one command. Its outcome is unresolved when ctx ends first, and the command may
// still be published later, or never have entered the lane. The same ID with the same request
// digest then gives the original outcome, and with another digest ErrConflict.
//
// A command commits only with a ticket for its publication. While there is no room for one, it
// waits outside the lane, and is decided again when it comes back.
func (l *Lane) Submit(ctx context.Context, c store.Command, decide Decide) (Answer, error) {
	return l.submit(ctx, c, decide, l.tickets.Take)
}

// take is the Take of Tickets, or a renewal's way to its own ticket.
type take func(context.Context, *store.View, store.Size, *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error)

// caller has a command that is ready, and waits for its turn.
type caller struct {
	command store.Command
	kind    Type
	arrived int64
	turn    chan struct{}
}

func (l *Lane) submit(ctx context.Context, c store.Command, decide Decide, take take) (Answer, error) {
	t, known := l.types[c.Type]
	if !known {
		return Answer{}, fmt.Errorf("unknown command type %q", c.Type)
	}
	l.mu.Lock()
	l.arrived++
	e := &caller{c, t, l.arrived, make(chan struct{}, 1)}
	l.mu.Unlock()
	for {
		a, err := l.enter(ctx, e, decide, take)
		var wait noRoom
		if !errors.As(err, &wait) || wait == nil {
			return a, err
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return l.unresolved(ctx, c)
		}
	}
}

// enter tries once to run a command. After a noRoom nothing has changed.
func (l *Lane) enter(ctx context.Context, e *caller, decide Decide, take take) (Answer, error) {
	c := e.command
	if a, found, err := l.settled(ctx, c); found || err != nil {
		return a, err
	}
	if p := l.holding(c.ID); p != nil {
		return l.wait(ctx, c, p)
	}
	l.queues(e)
	select {
	case <-e.turn:
	case <-ctx.Done():
		l.mu.Lock()
		at := slices.Index(l.queue, e)
		l.queue = slices.Delete(l.queue, max(at, 0), at+1)
		l.mu.Unlock()
		if at >= 0 {
			return l.unresolved(ctx, c)
		}
		<-e.turn
	}
	var ticket *r2transport.Ticket
	committed := false
	defer func() { // also when decide panics
		if !committed {
			if ticket != nil {
				l.tickets.Give(ticket)
			}
			<-l.turn
			l.next()
		}
	}()
	// The same command may have been published while this one waited.
	if a, found, err := l.settled(ctx, c); found || err != nil {
		return a, err
	}
	var w store.Write
	err := l.snapshot.Read(func(v *store.View) (err error) {
		if w, err = decide(v); err != nil || w.Rejected != nil && e.kind.ForgetsRejections {
			return err
		}
		w.Command = c
		writes, err := w.Most()
		if err == nil {
			ticket, err = take.ticket(ctx, v, writes, nil)
		}
		return err
	})
	if err != nil {
		return l.stopped(ctx, c, err)
	}
	if w.Rejected != nil && e.kind.ForgetsRejections {
		return Answer{Command: c.ID, Disposition: Declined, Rejection: w.Rejected, Sequence: l.published(), Generation: l.generation}, nil
	}
	_, err = l.db.Write(ctx, w)
	if w.Rejected != nil && errors.Is(err, store.ErrReference) { // perhaps because its target isn't stored
		w.Command.Target = nil
		_, err = l.db.Write(ctx, w)
	}
	// After an unclear commit the lane stays held, and Retry asks the database.
	if err != nil && !errors.Is(err, store.ErrUnclear) {
		return l.stopped(ctx, c, err)
	}
	committed = true
	p := &pending{group: Group{Commands: []string{c.ID}}, ticket: ticket, done: make(chan struct{})}
	l.mu.Lock()
	l.pending = p
	l.mu.Unlock()
	go func() { _ = l.Retry(context.WithoutCancel(ctx)) }()
	return l.wait(ctx, c, p)
}

// queues puts a command in its place by arrival.
func (l *Lane) queues(e *caller) {
	l.mu.Lock()
	at, _ := slices.BinarySearchFunc(l.queue, e.arrived, func(o *caller, n int64) int { return cmp.Compare(o.arrived, n) })
	l.queue = slices.Insert(l.queue, at, e)
	l.mu.Unlock()
	l.next()
}

// next gives the turn to the first in the queue, if the lane is free.
func (l *Lane) next() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.queue) == 0 {
		return
	}
	select {
	case l.turn <- struct{}{}:
	default:
		return
	}
	e := l.queue[0]
	l.queue = l.queue[1:]
	e.turn <- struct{}{}
}

// ticket returns a ticket, or an error. That is a noRoom if it is worth asking again later.
func (take take) ticket(ctx context.Context, v *store.View, writes store.Size, had *r2transport.Ticket) (*r2transport.Ticket, error) {
	t, wait, err := take(ctx, v, writes, had)
	if err == nil && t == nil {
		return nil, noRoom(wait)
	}
	return t, err
}

// holding is the pending group if the command is in it, else nil.
func (l *Lane) holding(command string) *pending {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending != nil && slices.Contains(l.pending.group.Commands, command) {
		return l.pending
	}
	return nil
}

// wait waits for the pending group's publication, or answers that the outcome is unresolved.
func (l *Lane) wait(ctx context.Context, c store.Command, p *pending) (Answer, error) {
	// Other bytes conflict, published or not.
	if s, found, err := l.db.Result(context.WithoutCancel(ctx), c.ID); err == nil && found {
		if _, err := published(c.ID, c.RequestDigest, s); err != nil {
			return Answer{}, err
		}
	}
	select {
	case <-p.done: // published, or an unclear commit that did not take effect
	case <-ctx.Done():
	}
	return l.unresolved(ctx, c)
}

// stopped answers a command that did not enter because of err. If the caller stopped waiting,
// that is why, and the outcome is unresolved.
func (l *Lane) stopped(ctx context.Context, c store.Command, err error) (Answer, error) {
	if ctx.Err() != nil {
		return l.unresolved(ctx, c)
	}
	return Answer{}, err
}

// unresolved answers that a command's outcome is unresolved, or gives the result if it is
// published by now.
func (l *Lane) unresolved(ctx context.Context, c store.Command) (Answer, error) {
	seq := l.published() // read first, so that it can't already hold a result that isn't found
	if a, found, err := l.settled(ctx, c); found {
		return a, err
	}
	return Answer{Command: c.ID, Disposition: Unresolved, Sequence: seq, Generation: l.generation}, nil
}

// settled answers a command whose result is published, also to a caller that is out of time.
func (l *Lane) settled(ctx context.Context, c store.Command) (a Answer, found bool, err error) {
	ctx = context.WithoutCancel(ctx)
	err = l.snapshot.Read(func(v *store.View) error {
		s, ok, err := v.Result(ctx, c.ID)
		if err != nil || !ok {
			return err
		}
		found = true
		if a, err = published(c.ID, c.RequestDigest, s); err == nil {
			a.Sequence, a.Generation = v.Sequence(), l.generation
		}
		return err
	})
	return a, found, err
}

// Saved reports whether this same command is saved here, published or not.
func (l *Lane) Saved(ctx context.Context, c store.Command) (bool, error) {
	s, found, err := l.db.Result(ctx, c.ID)
	if err != nil || !found {
		return false, err
	}
	if _, err = published(c.ID, c.RequestDigest, s); errors.Is(err, ErrConflict) {
		return false, nil
	}
	return err == nil, err
}

// Result returns a command's saved result, published or not. It is provisional, like Pending.
func (l *Lane) Result(ctx context.Context, command string) (store.Stored, bool, error) {
	return l.db.Result(ctx, command)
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
	if p.group.Last == 0 {
		g, err := l.committed(ctx)
		if err != nil {
			return err
		}
		if g.Last == 0 {
			l.release(p)
			return nil
		}
		l.mu.Lock()
		p.group = g
		l.mu.Unlock()
	}
	if p.ticket == nil {
		if err := l.snapshot.Read(func(v *store.View) error {
			writes, err := l.db.Wrote(ctx, v.Sequence())
			if err == nil {
				p.ticket, err = take(l.tickets.Take).ticket(ctx, v, writes, nil)
			}
			return err
		}); err != nil {
			return err
		}
	}
	if err := l.publish(ctx, p.group, p.ticket); err != nil {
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
	if p.ticket != nil {
		l.tickets.Give(p.ticket)
	}
	<-l.turn // first, so that whoever acts on the answer finds the lane free
	close(p.done)
	l.next()
}
