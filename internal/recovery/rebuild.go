// Package recovery builds the published database again from what the storage holds (persistence-and-durability.md, "Recovery and repair").
package recovery

import (
	"context"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/storage"
)

var (
	// ErrNoMatch says that no way gives the recorded state, and that trying again won't change that.
	ErrNoMatch = errors.New("the recorded state can't be built from what is stored")
	// ErrUnsettled says that some way ended without an answer, so a later try may succeed.
	ErrUnsettled = errors.New("the recorded state was not built, and not every way was tried to its end")
)

// Stock is the stock tool, which restores from the storage by a plan of its own.
type Stock interface {
	Restore(ctx context.Context, client string, at uint64, path string) error
	Files(ctx context.Context, client string, at uint64) ([]replica.Part, error)
}

// Rebuild builds a published position again. It needs the storage alone, and changes nothing there.
type Rebuild struct {
	Stock   Stock
	Client  string // who that reads as
	Files   storage.Transport
	Lineage string // where the database's files are
}

// To puts position at, whose recorded digest is given, in the place of im. It tries the stock restore, then every file
// from the first one. how says what gave the state. After an error there is no image: no other state is ever left there.
func (r *Rebuild) To(ctx context.Context, im *replica.Image, at uint64, recorded string) (how string, err error) {
	lost := true
	for _, way := range []struct {
		name  string
		build func() error
	}{
		{"the stock restore", func() error { return r.restore(ctx, im, at, recorded) }},
		{"every file from the first", func() error { return im.Follow(ctx, r.Files, r.Lineage, at) }},
	} {
		e := way.build()
		if e == nil && im.SHA256 == recorded {
			return way.name, nil
		} else if e == nil {
			e = fmt.Errorf("%w: position %d has the digest %s, not %s", replica.ErrMismatch, at, im.SHA256, recorded)
		}
		// Only what the storage gave proves something. A failure of this machine doesn't.
		lost = lost && (errors.Is(e, replica.ErrMismatch) || errors.As(e, new(*replica.Broken)))
		err = errors.Join(err, fmt.Errorf("%s: %w", way.name, errors.Join(e, im.Discard())))
	}
	if lost {
		return "", fmt.Errorf("%w: %w", ErrNoMatch, err)
	}
	return "", fmt.Errorf("%w: %w", ErrUnsettled, err)
}

// restore is a stock restore that has the given digest. The tool doesn't say why it failed, so the files that it would
// read are read here then.
func (r *Rebuild) restore(ctx context.Context, im *replica.Image, at uint64, recorded string) error {
	err := im.Seed(ctx, func(ctx context.Context, at uint64, path string) error {
		return r.Stock.Restore(ctx, r.Client, at, path)
	}, at, recorded)
	if err == nil || errors.Is(err, replica.ErrMismatch) {
		return err
	}
	files, why := r.Stock.Files(ctx, r.Client, at)
	if why == nil {
		why = replica.Check(ctx, r.Files, r.Lineage, files)
	}
	return errors.Join(err, why)
}
