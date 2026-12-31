//go:build linux

package app

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/publication"
)

// stale is how long something may wait to be saved before no attempt is launched any more (P9b).
const stale = 60 * time.Second

// Health says whether what happens is saved outside this machine.
type Health struct {
	Lane interface {
		Pending() (publication.Group, error, bool)
	}
	Held func() string // why saving is held now, and since when: an audit is overdue, or a stored file is damaged. Empty if it isn't
	Now  func() time.Time

	mu    sync.Mutex
	group publication.Group
	since time.Time // since when group waits, or a little longer
	seen  time.Time // the last look
}

// Bad says why no attempt may be launched, or nothing. It is asked at intervals, since it counts from one look to the next.
func (h *Health) Bad() string {
	held := h.Held()
	group, failed, waits := h.Lane.Pending()
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.Now()
	if last := h.seen; !waits || h.since.IsZero() || group.First != h.group.First || !slices.Equal(group.Commands, h.group.Commands) {
		if h.group, h.since = group, last; last.IsZero() { // it may have begun right after the last look
			h.since = now
		}
	}
	h.seen = now
	switch {
	case held != "":
		return "saving is held: " + held
	case !waits || now.Sub(h.since) <= stale:
		return ""
	case failed == nil:
		return fmt.Sprintf("nothing is saved since %s, and the try goes on", h.since.UTC().Format(time.TimeOnly))
	}
	return fmt.Sprintf("nothing is saved since %s: %v", h.since.UTC().Format(time.TimeOnly), failed)
}
