//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"modernc.org/sqlite"
	lib "modernc.org/sqlite/lib"

	"github.com/blac9216/PriFly/internal/owner"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/recovery"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/store"
)

const (
	takeover     = "Only a recovery from the published state helps, which is a takeover. It is yours alone to ask for."
	repair       = "Repair that, and start PriFly again."
	otherVersion = "The local state may be sound, so don't take over for this. Start the PriFly that last ran here, or upgrade as its release says."
)

var errNotOurs = errors.New("the local database isn't the published one")

// be proves that the local state is this Factory's, and says why the program is not active. Nothing is sent, and nothing is made.
func (p *Program) be(ctx context.Context, shown *publication.Coordination) owner.Status {
	s := owner.Status{Factory: shown.Factory, Generation: shown.Generation, Sequence: shown.Sequence}
	if err := p.unmarked(shown); err != nil { // looked for before anything else is begun
		return stopped(s, "what the last run left stops it", err)
	}
	db, err := store.Open(ctx, p.database(shown.Generation))
	if engine, system := (*sqlite.Error)(nil), syscall.Errno(0); err != nil && !errors.As(err, &engine) && !errors.As(err, &system) && !errors.Is(err, store.ErrVersion) { // what it holds isn't right
		err = fmt.Errorf("%w: %w", errNotOurs, err)
	} else if err == nil {
		if err = db.Close(); err == nil && db.Factory() != shown.Factory {
			err = fmt.Errorf("%w: it is of the Factory %s", errNotOurs, db.Factory())
		}
	}
	if err != nil {
		return stopped(s, "the local state can't be opened as the published one", err)
	}
	s.State, s.Why, s.Next = owner.Hold, "this PriFly can't take up yet what the last run left.", "A newer one."
	return s
}

// plain fails if something is at path that isn't a plain file. Reading a pipe may never end.
func plain(path string) error {
	if i, err := os.Stat(path); err == nil && !i.Mode().IsRegular() {
		return errors.New(path + " isn't a plain file")
	}
	return nil
}

// unmarked fails if an audit found that what is published isn't what this machine has.
func (p *Program) unmarked(shown *publication.Coordination) error {
	a := &publication.Auditor{Dir: filepath.Join(recovery.Local(p.Dir, shown.Generation), "audits"), Published: func() (uint64, string, error) { return 0, "", nil }}
	if err := errors.Join(plain(filepath.Join(a.Dir, "mismatch")), plain(p.database(shown.Generation))); err != nil {
		return err
	} else if err := a.Begin(nil); err != nil {
		return err
	} else if err := a.Hold(); errors.Is(err, replica.ErrMismatch) {
		return err
	}
	return nil // a late audit is no reason yet
}

// stopped is why the local state can't be taken up: only a takeover helps, or the owner repairs something else.
func stopped(s owner.Status, what string, err error) owner.Status {
	s.State, s.Why, s.Next = owner.Broken, what+": "+err.Error(), repair
	engine := (*sqlite.Error)(nil)
	damaged := errors.As(err, &engine) && slices.Contains([]int{lib.SQLITE_CORRUPT, lib.SQLITE_NOTADB}, engine.Code()&0xff)
	if damaged || errors.Is(err, errNotOurs) || errors.Is(err, replica.ErrMismatch) {
		s.State, s.Next = owner.Hold, takeover
	} else if errors.Is(err, store.ErrVersion) {
		s.Next = otherVersion
	}
	return s
}
