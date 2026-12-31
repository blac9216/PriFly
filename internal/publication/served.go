package publication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/blac9216/PriFly/internal/store"
)

// copies are the names of the copies for readers.
var copies = regexp.MustCompile(`^published-[0-9]+\.db(-journal)?$`)

// serve makes the readers' copy of the published position seq in dir from image, which was restored from there, and opens
// it. A copy that a crash left is never used, whatever its name says: SQLite's own check doesn't notice a page that is
// empty inside a long record. All of them are deleted first, and left is told of one that stays.
func serve(ctx context.Context, dir, image string, seq int64, left func(error)) (*store.View, error) {
	files, err := os.ReadDir(dir)
	for _, f := range files {
		if copies.MatchString(f.Name()) {
			err = errors.Join(err, os.Remove(filepath.Join(dir, f.Name())))
		}
	}
	if err != nil {
		left(err)
	}
	from, err := store.OpenImage(ctx, image)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("published-%d.db", seq))
	if from.Sequence() != seq {
		err = fmt.Errorf("the image is at sequence %d, and %d is published", from.Sequence(), seq)
	} else {
		err = from.Copy(ctx, path)
	}
	if err = errors.Join(err, from.Close()); err != nil {
		return nil, err
	}
	return store.OpenView(ctx, path)
}
