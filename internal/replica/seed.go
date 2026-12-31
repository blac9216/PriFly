package replica

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// ErrMismatch says that what the storage gives back for a published position is not what was recorded for it. That is
// never settled by trying again.
var ErrMismatch = errors.New("the stored copy of a published position is not the recorded one")

// Seed puts a new image in place of this one: a stock restore of a published position, whose digest was recorded there.
func (im *Image) Seed(ctx context.Context, restore func(ctx context.Context, at uint64, path string) error, at uint64, recorded string) error {
	path := im.Path + ".new"
	clear := func() { os.Remove(path); os.Remove(path + ".tmp") } // Litestream's own name until it is whole
	clear()
	defer clear()
	if err := restore(ctx, at, path); err != nil {
		return err
	}
	got, err := plain(path)
	if err != nil {
		return err
	} else if got != recorded {
		return fmt.Errorf("%w: position %d has the digest %s, not %s", ErrMismatch, at, got, recorded)
	}
	if err := errors.Join(im.Discard(), os.Rename(path, im.Path)); err != nil {
		return err
	}
	im.At, im.SHA256 = at, got
	return nil
}

// Is reports whether a file has the image's bytes.
func (im *Image) Is(path string) error {
	if got, err := plain(path); err != nil || got != im.SHA256 {
		return fmt.Errorf("its digest is %q, and the image's %s (%v)", got, im.SHA256, err)
	}
	return nil
}

// batch is how many files Follow holds in memory.
const batch = 64

// Follow brings the image to position to for a recovery: by every file after it, also one that holds the whole database.
// Nothing looks at the image, so it counts for nothing until its digest is the recorded one. One without a position begins
// as an empty file. A file that is Broken, or that can't be read now, ends it, and the image keeps what it has till then.
func (im *Image) Follow(ctx context.Context, t storage.Transport, prefix string, to uint64) (err error) {
	if im.At == 0 {
		err = im.empty()
	}
	im.whole = true
	for more := true; more && err == nil; more = im.At < to {
		err = im.Advance(ctx, t, prefix, min(to, im.At+batch), nil)
	}
	im.whole, im.files = false, nil // Advance would take a file from there without asking what it holds
	return err
}

func (im *Image) empty() (err error) {
	if err = errors.Join(im.Discard(), os.WriteFile(im.Path, nil, 0o600)); err == nil {
		im.SHA256, err = plain(im.Path)
	}
	return err
}

// Rebuild puts a new image in place of this one: an empty file, and every file of a new lineage up to position to.
func (im *Image) Rebuild(ctx context.Context, t storage.Transport, prefix string, to uint64, check func(*store.View) error) error {
	if err := im.empty(); err != nil {
		return err
	}
	return im.Advance(ctx, t, prefix, to, check)
}
