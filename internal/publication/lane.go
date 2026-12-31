package publication

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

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
	// Replaced is what the next commit stores of the publication before it: a Frontier's. It may be nil.
	Replaced func() (*store.Receipt, error)
	// Audited is the last audit, which the next commit stores: an Auditor's. It may be nil.
	Audited func() *store.Audit
	// Helpless are errors of the port that no later round can help.
	Helpless []error
	// OnStop is told once why the pending group stops, and has to return soon. A Prover has to be silent then.
	OnStop func(error)

	admit   func(context.Context, *store.View) error // an Admitter's, or nil
	turn    chan struct{}                            // held from the check of a group's first command until the group is published
	mu      sync.Mutex
	pending *pending
	queue   []*caller // in the order in which they arrived
	arrived int64
	runs    bool          // a command has its turn, so nobody else gets one
	failed  chan struct{} // tells Keep
	ends    func(error)   // after a restart, until its renewal: this start is over if a group stops
	why     func() error  // whether another one can go on then
}

// groupMost is how many commands one group may have (D4).
const groupMost = 16

// noRoom says that a group has no ticket, so nothing is sent for it. It is closed when it is worth
// asking again.
type noRoom <-chan struct{}

func (noRoom) Error() string { return "there is no room for the group's publication" }

// pending is the group that holds the lane.
type pending struct {
	group  Group
	ticket *r2transport.Ticket // nil after a restart, until there is one
	open   bool                // it may still take commands: next closes it
	full   bool                // it may not take the next one
	types  []string            // of its commands
	writes store.Size          // the most that they write
	busy   bool                // it is open, or a call to the port is running
	done   chan struct{}       // closed once it is published
	failed error               // the last attempt's error
	stops  bool                // no later round starts by itself
	next   time.Time           // when one does
}

// New returns a lane. snapshot serves the published position, from which dir's copies go on.
// Commands that were committed after it become the pending group: call Retry to publish them.
func New(ctx context.Context, db Local, port Port, snapshot *query.Snapshot, types map[string]Type, generation int64, dir string, tickets Tickets) (*Lane, error) {
	p, err := newPublisher(ctx, db, port, snapshot, dir)
	if err != nil {
		return nil, err
	}
	l := &Lane{publisher: p, types: types, generation: generation, tickets: tickets, turn: make(chan struct{}, 1), failed: make(chan struct{}, 1)}
	if a, knows := tickets.(Admitter); knows {
		l.admit = a.Admit
	}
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

// resume gives the ticket t to what was committed before a restart, and tells ends if it stops, for why. If that is
// nothing, the lane is held until the storage is proved to hold the published position. Without a ticket that is over.
func (l *Lane) resume(t *r2transport.Ticket, why func() error, ends func(error)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.why, l.ends = why, ends; t == nil {
		return
	}
	if l.pending == nil {
		l.mu.Unlock()
		l.turn <- struct{}{} // whoever has it gets no ticket
		seq := l.published()
		l.mu.Lock()
		l.pending = &pending{group: Group{First: seq + 1, Last: seq}, done: make(chan struct{})}
	}
	l.pending.ticket = t
}

// Decide says what a command changes, from the published state alone. It returns the write
// without its command, or a rejection. It holds the lane, so it must end with its caller's context.
type Decide func(published *store.View) (store.Write, error)

// Submit runs one command. Its outcome is unresolved when ctx ends first, and the command may
// still be published later, or never have entered the lane. The same ID with the same request
// digest from the same actor then gives the original outcome, and any other ErrConflict.
//
// A command commits only with a ticket for its publication. While there is no room for one, it
// waits outside the lane, and is decided again when it comes back.
func (l *Lane) Submit(ctx context.Context, c store.Command, decide Decide) (Answer, error) {
	return l.submit(ctx, c, decide, func(ctx context.Context, v *store.View, writes store.Size, had *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error) {
		if err := l.admits(ctx, v, c); err != nil {
			return nil, nil, err
		}
		t, wait, err := l.tickets.Take(ctx, v, writes, had)
		// Another grant may have been opened since, and a group keeps the ticket of its own.
		if err == nil && t != nil && !l.types[c.Type].Control && t.Class() != r2transport.Ordinary {
			if t != had {
				l.tickets.Give(t)
			}
			return nil, nil, fmt.Errorf("%w: its ticket is for control work alone", ErrStorageFull)
		}
		return t, wait, err
	})
}

// admits refuses a command at the storage limit, unless it is control work. What is committed already is never refused.
func (l *Lane) admits(ctx context.Context, published *store.View, c store.Command) error {
	if l.admit == nil || l.types[c.Type].Control {
		return nil
	}
	return l.admit(ctx, published)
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

// errAgain says that a command didn't stay in a group of several. It goes back to its place in the queue.
var errAgain = errors.New("not in this group")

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
	for {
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
		a, p, later, err := l.run(ctx, e, decide, take)
		if err == errAgain {
			continue
		} else if p == nil {
			return a, err
		}
		a, err = l.wait(ctx, c, p)
		if !later || err != nil || a.Disposition != Unresolved {
			return a, err
		}
		l.queues(e) // its commit was unclear, and did not take effect
	}
}

// queues puts a command in its place by arrival.
func (l *Lane) queues(e *caller) {
	l.mu.Lock()
	at, _ := slices.BinarySearchFunc(l.queue, e.arrived, func(o *caller, n int64) int { return cmp.Compare(o.arrived, n) })
	l.queue = slices.Insert(l.queue, at, e)
	l.mu.Unlock()
	l.next()
}

// next gives the turn to the first in the queue, if nobody has it, and the lane is free or the open group may take it. Else that group is
// complete, and is published. It never waits for more.
func (l *Lane) next() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runs {
		return
	}
	if p := l.pending; p != nil && p.open {
		if p.full || len(l.queue) == 0 || len(p.types) == groupMost || !l.queue[0].kind.Shares(p.types...) {
			p.open, p.busy = false, false
			go func() { _ = l.Retry(context.Background()) }()
			return
		}
	} else if len(l.queue) == 0 {
		return
	} else {
		select {
		case l.turn <- struct{}{}:
		default:
			return
		}
	}
	e := l.queue[0]
	l.queue = l.queue[1:]
	l.runs = true
	e.turn <- struct{}{}
}

// run is a command's turn. It returns the group that the command is in, and whether others were in it before, or none.
func (l *Lane) run(ctx context.Context, e *caller, decide Decide, take take) (a Answer, in *pending, later bool, err error) {
	c := e.command
	l.mu.Lock()
	p := l.pending
	l.mu.Unlock()
	g := pending{}
	read := l.snapshot.Read
	if later = p != nil; later { // it sees what the members before it changed
		g = *p
		read = func(f func(*store.View) error) error { return l.db.Now(ctx, f) }
	}
	var ticket *r2transport.Ticket
	defer func() { // also when decide panics
		if err == errAgain {
			l.queues(e) // before the group is published
		} else if in == nil && !later {
			if ticket != nil {
				l.tickets.Give(ticket)
			}
			<-l.turn
		}
		l.mu.Lock()
		if l.runs = false; in == nil && later {
			p.full = true
		}
		l.mu.Unlock()
		l.next()
	}()
	// The same command may have been published while this one waited, or be in this group.
	if a, found, err := l.settled(ctx, c); found || err != nil {
		return a, nil, later, err
	}
	if p := l.holding(c.ID); p != nil {
		return a, p, false, nil
	}
	var w store.Write
	var writes store.Size
	err = read(func(v *store.View) (err error) {
		if w, err = decide(v); err != nil || w.Rejected != nil && e.kind.ForgetsRejections {
			return err
		}
		w.Command = c
		if l.Replaced != nil {
			if w.Receipt, err = l.Replaced(); err != nil {
				return err
			}
		}
		if l.Audited != nil {
			w.Audit = l.Audited()
		}
		writes, err = w.Most()
		return err
	})
	forgets := err == nil && w.Rejected != nil && e.kind.ForgetsRejections
	if err == nil && !forgets {
		writes = store.Size{New: g.writes.New + writes.New, Old: g.writes.Old + writes.Old}
		err = l.snapshot.Read(func(v *store.View) (err error) {
			ticket, err = take.ticket(ctx, v, writes, g.ticket)
			return err
		})
	}
	if err == nil && !forgets {
		_, err = l.db.Write(ctx, w)
		if w.Rejected != nil && errors.Is(err, store.ErrReference) { // perhaps because its target isn't stored
			w.Command.Target = nil
			_, err = l.db.Write(ctx, w)
		}
	}
	// After an unclear commit the lane stays held, and Retry asks the database.
	unclear := errors.Is(err, store.ErrUnclear)
	if later && (err != nil && !unclear || forgets) { // perhaps because of a member that isn't published
		return a, nil, later, errAgain
	} else if err != nil && !unclear {
		a, err = l.stopped(ctx, c, err)
		return a, nil, later, err
	} else if forgets {
		return Answer{Command: c.ID, Disposition: Declined, Rejection: w.Rejected, Sequence: l.published(), Generation: l.generation}, nil, later, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !later {
		p = &pending{ticket: ticket, open: true, busy: true, done: make(chan struct{})}
		l.pending = p
	}
	p.group.Commands, p.types, p.writes = append(p.group.Commands, c.ID), append(p.types, c.Type), writes
	p.full = unclear || e.kind.Needs == nil
	return a, p, later, nil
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
	// Another request conflicts, published or not.
	if s, found, err := l.db.Result(context.WithoutCancel(ctx), c.ID); err == nil && found {
		if _, err := published(c, s); err != nil {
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
		if a, err = published(c, s); err == nil {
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
	if _, err = published(c, s); errors.Is(err, ErrConflict) {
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
// the lane stays blocked with the same group, until Keep or a caller retries. A group that is
// proved published is not published again. It does nothing if none is pending or an attempt runs.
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
		if err != nil {
			select {
			case l.failed <- struct{}{}:
			default:
			}
		}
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
	if err := l.round(ctx, p); err != nil {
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
