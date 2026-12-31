package publication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// SeedClient is the transport's client that restores a published position.
const SeedClient = "seed"

const seedWait = 5 * time.Minute // for one restore

// ErrDamaged says that new files can't be proved, though the image was seeded anew from the published position. If that
// stays so, only explicit recovery from the published position goes on.
var ErrDamaged = errors.New("new files in the storage are damaged or missing, and if they stay so, the way out is an explicit recovery from the published position")

// ErrNoRestore says that the ticket has no room for one more whole restore, so no later round can help.
var ErrNoRestore = errors.New("no room is left for another restore of the published position")

// seed restores the published position in place of the image, and charges a. It begins only if a has room for all of it.
func (p *Prover) seed(ctx context.Context, a *r2transport.Account) error {
	at, recorded, err := p.Published()
	if err != nil {
		return err
	}
	room := func() bool { return p.Whole == nil || a.Holds(p.Whole()) }
	if !room() {
		return ErrNoRestore
	}
	err = p.Image.Seed(ctx, p.restore(a), at, recorded)
	if p.Restored != nil { // and never of a restore that didn't begin
		p.Restored(at, recorded, err)
	}
	if err != nil && !room() {
		err = fmt.Errorf("%w: %w", ErrNoRestore, err)
	}
	return err
}

func (p *Prover) restore(round *r2transport.Account) func(context.Context, uint64, string) error {
	return func(ctx context.Context, at uint64, path string) error {
		ctx, stop := context.WithTimeout(ctx, seedWait) // Restore has no limit of its own
		defer stop()
		p.Meter.Use(SeedClient, round)
		defer p.Meter.Use(SeedClient, nil)
		return p.Replica.Restore(ctx, SeedClient, at, path)
	}
}

// Discard implements Proof: the next proof begins with a new image and a new sync. What can't be removed now fails its seed.
func (p *Prover) Discard() {
	p.Image.Discard()
	p.at = 0
}

// Start proves a new lineage before anything else is written to it, and charges part. No digest was recorded for it yet.
// So a stock restore and a rebuild from its single files must be the same, and have every row of source: a separate file
// that the writer of this lineage never opened. The receipt is the lineage's first.
func (p *Prover) Start(ctx context.Context, part *r2transport.Account, writer, source string) (_ *Receipt, err error) {
	w, err := os.Stat(writer)
	if err != nil {
		return nil, err
	}
	if s, err := os.Stat(source); err != nil {
		return nil, err
	} else if os.SameFile(w, s) {
		return nil, errors.New("the writer's own file says nothing about a new lineage")
	}
	p.Discard() // the position of the last sync too
	defer func() {
		if err != nil {
			p.Discard()
		}
	}()
	for _, c := range []string{LitestreamClient, ReaderClient} {
		p.Meter.Use(c, part)
		defer p.Meter.Use(c, nil)
	}
	at, err := p.Replica.Sync(ctx)
	if err != nil {
		return nil, err
	}
	stock := p.Image.Path + ".new"
	clear := func() { os.Remove(stock); os.Remove(stock + ".tmp") } // as Image.Seed does
	clear()
	defer clear()
	if err := p.restore(part)(ctx, at, stock); err != nil {
		return nil, err
	}
	first := int64(0)
	if err := p.Image.Rebuild(ctx, p.Reader, p.Lineage, at, func(v *store.View) error {
		o, err := store.OpenImage(ctx, source)
		if err != nil {
			return err
		}
		defer o.Close()
		if first = v.Sequence(); v.Factory() != p.Factory {
			return fmt.Errorf("it is Factory %s, not %s", v.Factory(), p.Factory)
		}
		return v.SameRows(ctx, o)
	}); err != nil {
		return nil, err
	}
	if err := p.Image.Is(stock); err != nil {
		return nil, fmt.Errorf("the lineage's restore is not what its files make: %w", err)
	}
	program, config := p.Replica.Digests()
	return &Receipt{Kind: "FULL", Lineage: p.Lineage, TXID: fmt.Sprintf("%016x", at), First: first, Last: first, Members: []Member{}, Image: p.Image.SHA256, Tools: Tools{program, config, reader()}}, nil
}
