package publication

import (
	"context"
	"errors"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
)

// SeedClient is the transport's client that restores a published position.
const SeedClient = "seed"

const seedWait = 5 * time.Minute // for one restore

// ErrDamaged says that new files can't be proved, though the image was seeded anew from the published position. If that
// stays so, only explicit recovery from the published position goes on.
var ErrDamaged = errors.New("new files in the storage are damaged or missing, and if they stay so, the way out is an explicit recovery from the published position")

// seed restores the published position in place of the image, and charges round.
func (p *Prover) seed(ctx context.Context, round *r2transport.Account) error {
	at, recorded, err := p.Published()
	if err != nil {
		return err
	}
	return p.Image.Seed(ctx, p.restore(round), at, recorded)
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
