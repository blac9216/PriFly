package replica

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// ErrMismatch says that what the storage gives back for a published position is not what was recorded for it. That is
// never settled by trying again.
var ErrMismatch = errors.New("the stored copy of a published position is not the recorded one")

// Seed puts a new image in place of this one: a stock restore of a published position, whose digest was recorded there.
func (im *Image) Seed(ctx context.Context, restore func(ctx context.Context, at uint64, path string) error, at uint64, recorded string) error {
	path := im.Path + ".new"
	os.Remove(path)
	defer os.Remove(path)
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
