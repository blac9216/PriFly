package publication

import (
	"context"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/store"
)

// storageMost is what may ever count against the storage, and keptBack the part of it for control
// and recovery (P12). Work that is expensive to store stops at 32 GiB, which is the same line.
const storageMost, keptBack = 40 << 30, 8 << 30

// ErrStorageFull says that no more may be stored, or that nobody knows how much is.
var ErrStorageFull = errors.New("the storage limit leaves no room")

// Admit refuses to store more bytes when they do not fit beside what counts already.
func Admit(ctx context.Context, published *store.View, more int64) error {
	return admit(ctx, published, more, keptBack, 0, nil)
}

// admit is Admit for a renewal, whose own command frees some of what is open, and may bring an inventory. It leaves kept free.
func admit(ctx context.Context, published *store.View, more, kept, freed int64, found *inventory) error {
	stored, open, err := published.Storage(ctx)
	if err != nil {
		return fmt.Errorf("%w, because what counts against it can't be read: %w", ErrStorageFull, err)
	}
	open -= freed
	if found != nil {
		stored = found.sum
	}
	left := storageMost - kept
	for _, n := range []int64{stored, open, more} { // one by one, because their sum may pass an int64
		if n < 0 || n > left {
			return fmt.Errorf("%w: %d bytes stored at most, %d in open grants, %d more", ErrStorageFull, stored, open, more)
		}
		left -= n
	}
	return nil
}
