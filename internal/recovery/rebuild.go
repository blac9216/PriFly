// Package recovery builds the published database again from what the storage holds, and records the recovery roots that
// keep this short (persistence-and-durability.md, "Recovery and repair").
package recovery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/storage"
)

var (
	// ErrNoMatch says that no way gives the recorded state, and that trying again won't change that.
	ErrNoMatch = errors.New("the recorded state can't be built from what is stored")
	// ErrUnsettled says that some way ended without an answer, so a later try may succeed.
	ErrUnsettled = errors.New("the recorded state was not built, and not every way was tried to its end")
)

// Local is where a generation's local state is, in the folder of the program's.
func Local(dir string, generation int64) string {
	return filepath.Join(dir, fmt.Sprintf("generation-%d", generation))
}

// Stock is the stock tool, which restores from the storage by a plan of its own.
type Stock interface {
	Restore(ctx context.Context, client string, at uint64, path string) error
	Files(ctx context.Context, client string, at uint64) ([]replica.Part, error)
}

// Rebuild builds a published position again. It needs the storage alone, and changes nothing there.
type Rebuild struct {
	Stock     Stock
	Client    string // who that reads as
	Files     storage.Transport
	Lineage   string            // where the database's files are
	Manifests storage.Transport // of RootsPrefix, which is another client's folder
	List      List
}

// To puts position at, whose recorded digest is given, in the place of im. It tries the stock restore, then each recovery
// root before at with every file after it, the newest first, and then every file from the first one. how says what gave
// the state. After an error there is no image: no other state is ever left there.
func (r *Rebuild) To(ctx context.Context, im *replica.Image, at uint64, recorded string) (how string, err error) {
	lost, ended := true, false
	fail := func(name string, e error) {
		// Only what the storage gave proves something. A failure of this machine doesn't.
		lost = lost && (errors.Is(e, replica.ErrMismatch) || errors.As(e, new(*replica.Broken)))
		err = errors.Join(err, fmt.Errorf("%s: %w", name, e))
	}
	try := func(name string, build func() error) bool {
		e := build()
		if e == nil && im.SHA256 == recorded {
			how = name
			return true
		} else if e == nil {
			e = fmt.Errorf("%w: position %d has the digest %s, not %s", replica.ErrMismatch, at, im.SHA256, recorded)
		}
		fail(name, errors.Join(e, im.Discard()))
		return false
	}
	// A file that is proven damaged or missing here ends the rebuild, because every older way needs it too.
	follow := func() error {
		e := im.Follow(ctx, r.Files, r.Lineage, at)
		ended = errors.As(e, new(*replica.Broken))
		return e
	}
	if try("the stock restore", func() error { return r.restore(ctx, im, at, recorded) }) {
		return how, nil
	}
	roots, unread := r.roots(ctx, at)
	for _, e := range unread {
		fail("the recovery roots", e)
	}
	for _, m := range append(roots, Manifest{}) {
		name, build := "every file from the first", follow
		if m.Position > 0 {
			name, build = fmt.Sprintf("the recovery root at %d", m.Position), func() error {
				if e := r.restore(ctx, im, m.Position, m.Image); e != nil {
					return e
				}
				return follow()
			}
		}
		if try(name, build) {
			return how, nil
		} else if ended {
			break
		}
	}
	if lost {
		return "", fmt.Errorf("%w: %w", ErrNoMatch, err)
	}
	return "", fmt.Errorf("%w: %w", ErrUnsettled, err)
}

// roots reads the manifests of the lineage's roots before position at, the newest first. unread says which others there
// are that can't be used.
func (r *Rebuild) roots(ctx context.Context, at uint64) (out []Manifest, unread []error) {
	var keys []string
	if err := r.List(ctx, func(key string, _ int64) error { keys = append(keys, key); return nil }); err != nil {
		unread = append(unread, err)
	}
	for _, key := range keys {
		b, err := storage.Read(ctx, r.Manifests, key, r2transport.Largest)
		var m Manifest
		if sum := sha256.Sum256(b); err == nil && (key != RootsPrefix+hex.EncodeToString(sum[:]) || json.Unmarshal(b, &m) != nil || m.Position == 0) {
			err = fmt.Errorf("%w: %s is no manifest", replica.ErrMismatch, key)
		}
		if err != nil {
			unread = append(unread, err)
		} else if m.Lineage == r.Lineage && m.Position < at {
			out = append(out, m)
		}
	}
	slices.SortStableFunc(out, func(a, b Manifest) int { return cmp.Compare(b.Position, a.Position) })
	return out, unread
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
