package replica

import (
	"context"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
)

// lacks is what the pinned program says if it listed the whole replica, and no files there lead to the position.
const lacks = "transaction not available"

// Part is one file of a restore's plan.
type Part struct {
	Level int    `json:"level"`
	Name  string `json:"name"`
}

// Check reads every file of a restore's plan. It is ErrMismatch if one is missing or damaged. Any other error, or none,
// says that the stored files are not known to be at fault.
func Check(ctx context.Context, t storage.Transport, prefix string, files []Part) error {
	for _, p := range files {
		key := fmt.Sprintf("%s%04x/%s", prefix, p.Level, p.Name)
		b, err := storage.Read(ctx, t, key, r2transport.Largest)
		if err == nil {
			var f *file
			if f, err = decode(b); err == nil && fmt.Sprintf("%s-%s.ltx", f.MinTXID, f.MaxTXID) == p.Name {
				continue
			}
		} else if !errors.Is(err, storage.ErrMissing) {
			return err
		}
		return fmt.Errorf("%w: %s is missing, damaged or another file (%v)", ErrMismatch, key, err)
	}
	return nil
}
