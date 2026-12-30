package publication

import (
	"context"
	"errors"
	"sync"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// PlanClient is the transport's client that lists the replica for the plan of a restore.
const PlanClient = "plan"

// Beside what a group writes, its publication sends at most groupWrites objects and groupReads other requests. One group
// can leave several positions behind, but at most positions.
const groupWrites, groupReads, positions = 64, 64, 32

// ErrNoPlan says that no restore has been planned, so the bound of a publication is unknown.
var ErrNoPlan = errors.New("no restore has been planned")

// Planner knows the most that a publication may use, before anything of it is committed.
type Planner struct {
	Plan     func(ctx context.Context, client string, at uint64) (files int, err error) // Litestream's
	Position func() uint64                                                              // what is published, which never falls
	Meter    *r2transport.Meter

	plans sync.Mutex // held while a plan is made: all plans share one client
	mu    sync.Mutex
	at    uint64 // the position of the last plan
	files int    // that a restore reads
	lists int    // the requests that the plan took
}

// Measure plans a restore of the published position, and charges part. It may run beside a publication.
func (p *Planner) Measure(ctx context.Context, part *r2transport.Account) error {
	if !p.plans.TryLock() {
		return errors.New("a restore is being planned already")
	}
	defer p.plans.Unlock()
	ctx, stop := context.WithTimeout(ctx, longestPause) // Plan has no limit of its own
	defer stop()
	p.Meter.Use(PlanClient, part)
	defer p.Meter.Use(PlanClient, nil)
	at := p.Position()
	files, err := p.Plan(ctx, PlanClient, at)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at, p.files, p.lists = at, files, len(part.Ends())
	return nil
}

// Whole is the most that one restore of the published position reads.
func (p *Planner) Whole() r2transport.Room {
	p.mu.Lock()
	defer p.mu.Unlock()
	return r2transport.Room{Requests: p.files + int(p.Position()-p.at) + 2*p.lists}
}

// Due reports whether the plan is so old that it should be made again: each position since then counts as a file, though
// Litestream has put many together.
func (p *Planner) Due() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.files == 0 || p.Position()-p.at >= 500
}

// Bound is the most that publishing the last of some groups uses, one after the other. writes has the most that each
// writes to the database that v shows. It counts what that group writes, one file with the whole database, which is what
// Litestream sends after a restart, and one full restore. A commit that isn't published yet changes nothing in it.
func (p *Planner) Bound(v *store.View, writes ...store.Size) (r2transport.Room, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.files == 0 {
		return r2transport.Room{}, ErrNoPlan
	}
	size, err := v.Size()
	if err != nil {
		return r2transport.Room{}, err
	}
	sent := int64(0)
	for _, w := range writes {
		sent = w.New + min(w.Old, size)
		size += w.New
	}
	since := int(p.Position()-p.at) + len(writes)*positions // each a file that is read for its proof, and by a restore
	return r2transport.Room{Bytes: size + sent, Writes: groupWrites, Requests: groupWrites + groupReads + p.files + 2*p.lists + 2*since}, nil
}
