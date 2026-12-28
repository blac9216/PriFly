// Package query serves canonical reads. They come from the published snapshot only: a copy of
// the database at the last published sequence, never the writer's own file.
package query

import (
	"errors"
	"sync"

	"github.com/blac9216/PriFly/internal/store"
)

// Snapshot holds the published copy, and changes it as a whole.
type Snapshot struct {
	mu  sync.Mutex
	now *held
}

// held is one copy, and how many reads use it.
type held struct {
	view    *store.View
	readers int
	old     bool
}

// New returns a snapshot that serves v.
func New(v *store.View) *Snapshot { return &Snapshot{now: &held{view: v}} }

// Read runs f on the published copy. The copy stays the same until f returns, and f must not
// keep it. A long read holds up nobody.
func (s *Snapshot) Read(f func(*store.View) error) error {
	s.mu.Lock()
	h := s.now
	h.readers++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		h.readers--
		last := h.old && h.readers == 0
		s.mu.Unlock()
		if last {
			_ = h.view.Discard()
		}
	}()
	return f(h.view)
}

// Swap serves v from now on. It refuses a copy that is not newer, which the caller then discards. It waits for no reader: the
// copy before it is deleted after its last one, and a file that can't be deleted is left behind.
// Only the publication lane may call it, after v's sequence was published.
func (s *Snapshot) Swap(v *store.View) error {
	s.mu.Lock()
	old := s.now
	if v.Sequence() <= old.view.Sequence() {
		s.mu.Unlock()
		return errors.New("the copy is not a later one")
	}
	s.now, old.old = &held{view: v}, true
	unused := old.readers == 0
	s.mu.Unlock()
	if unused {
		_ = old.view.Discard()
	}
	return nil
}
