// Package publication makes commands authoritative one group at a time: a command is committed
// locally, proved durable elsewhere, and only then released.
package publication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// Group is the commands published together, and their first and last application sequences.
type Group struct {
	First, Last int64
	Commands    []string
}

// Port makes a group durable outside this machine.
type Port interface {
	// Publish returns nil only with proof that the group is published: its exact success, or
	// a later read that shows it. Any error leaves the outcome unknown. It is called again
	// with the same group until it returns nil, also after a restart. What it sends is charged to
	// t alone.
	Publish(ctx context.Context, g Group, t *r2transport.Ticket) error
}

// Tickets sets aside what a publication may use, before anything is committed.
type Tickets interface {
	// Take returns a ticket for the next group, which writes at most so much, from the published state. With had, that is
	// the group's ticket made larger, or else had stays as it was. If there is no room yet, it returns a channel that is
	// closed when it is worth asking again. It must not wait itself.
	Take(ctx context.Context, published *store.View, writes store.Size, had *r2transport.Ticket) (t *r2transport.Ticket, wait <-chan struct{}, err error)
	// Give takes a ticket back, for what it did not use.
	Give(t *r2transport.Ticket)
}

// Admitter is what Tickets also are if they know the storage limit: *Grants. Tickets around such ones must pass it on.
type Admitter interface {
	// Admit refuses work that isn't control work, before anything is stored for it. It must not wait.
	Admit(ctx context.Context, published *store.View) error
}

// Local is the database that groups are committed to: *store.DB.
type Local interface {
	Write(context.Context, store.Write) (store.Stored, error)
	Result(ctx context.Context, command string) (store.Stored, bool, error)
	After(ctx context.Context, sequence int64) ([]store.Pending, error)
	Now(ctx context.Context, f func(*store.View) error) error
	Wrote(ctx context.Context, sequence int64) (store.Size, error)
	Copy(ctx context.Context, path string) error
}

// ErrBehind is returned for a database that lacks published commands. Only recovery can help.
var ErrBehind = errors.New("the database is behind the published sequence")

// publisher publishes one group after another, and shows each to readers once it is published.
type publisher struct {
	db       Local
	port     Port
	snapshot *query.Snapshot
	dir      string // where the copies go. Only PriFly's own user may enter it
	proved   int64  // the last sequence of the last group that the port proved
}

// newPublisher returns a publisher. snapshot serves the published position.
func newPublisher(ctx context.Context, db Local, port Port, snapshot *query.Snapshot, dir string) (*publisher, error) {
	p := &publisher{db: db, port: port, snapshot: snapshot, dir: dir}
	seq := p.published()
	if local, err := db.After(ctx, seq-1); err != nil {
		return nil, err
	} else if len(local) == 0 && seq > 0 {
		return nil, ErrBehind
	}
	return p, nil
}

// committed is the group of every command that is committed but not published.
func (p *publisher) committed(ctx context.Context) (g Group, err error) {
	seq := p.published()
	after, err := p.db.After(ctx, seq)
	for _, c := range after {
		g.First, g.Last, g.Commands = seq+1, c.Sequence, append(g.Commands, c.Command)
	}
	return g, err
}

// published is the published sequence.
func (p *publisher) published() (seq int64) {
	_ = p.snapshot.Read(func(v *store.View) error { seq = v.Sequence(); return nil })
	return seq
}

// publish publishes g, and then shows it to readers. After an error it is called again with the
// same group, by its caller, and does only what is left: a group that is proved published is not
// published again, and one that is shown needs nothing. A group that leaves a command out is
// refused. Only the lane may call it, one call at a time, and nothing may be committed meanwhile:
// a copy that is not at the group's last sequence is not shown.
func (p *publisher) publish(ctx context.Context, g Group, t *r2transport.Ticket) error {
	if seq := p.published(); g.Last <= seq && g.First <= g.Last {
		return nil
	} else if g.First != seq+1 || int64(len(g.Commands)) != g.Last-seq {
		return fmt.Errorf("the group %+v is not every command after sequence %d", g, seq)
	}
	if p.proved != g.Last {
		if err := p.port.Publish(ctx, g, t); err != nil {
			return fmt.Errorf("publish sequences %d to %d: %w", g.First, g.Last, err)
		}
		p.proved = g.Last
	}
	if len(g.Commands) == 0 { // after a restart with nothing pending, readers see it already
		return nil
	}
	path := filepath.Join(p.dir, fmt.Sprintf("published-%d.db", g.Last))
	_ = os.Remove(path) // a failed try or a crash may have left it. Copy refuses one that stays
	if err := p.db.Copy(ctx, path); err != nil {
		return err
	}
	v, err := store.OpenView(ctx, path)
	if err != nil {
		return err
	}
	if v.Sequence() != g.Last {
		err = fmt.Errorf("the copy is at sequence %d, not %d", v.Sequence(), g.Last)
	} else {
		err = p.snapshot.Swap(v)
	}
	if err != nil {
		return errors.Join(err, v.Discard())
	}
	return nil
}
