//go:build linux

package workspaces

import (
	"fmt"
	"slices"
	"sync"

	"github.com/blac9216/PriFly/internal/launcher"
)

// Handover is what the launcher does with places. A place belongs to PriFly's own user, Keeper, whenever no attempt has it.
type Handover struct {
	Folders
	Keeper int

	mu   sync.Mutex
	back []string // the attempts that gave back. A request does not outlive this process, so neither must this.
}

// For gives the place to this attempt's user, and returns its mounts as Folders.For does. After Back it gives nothing:
// the request may have waited, and its attempt may be ended.
func (h *Handover) For(item, view, attempt string, user int) ([]launcher.Mount, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.Contains(h.back, attempt) {
		return nil, fmt.Errorf("attempt %s gave its folders back", attempt)
	}
	p, err := h.named(item, view, attempt)
	if err == nil && p != (Place{}) {
		err = h.Give(p, h.Keeper, user)
	}
	if err != nil {
		return nil, err
	}
	return h.Mounts(p, attempt, user)
}

// Back gives the place that this attempt had back to PriFly. No program of the attempt may run any more. After it, the
// place holds nothing of user's.
func (h *Handover) Back(item, view, attempt string, user int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.back = append(h.back, attempt)
	p, err := h.named(item, view, attempt)
	if err != nil || p == (Place{}) {
		return err
	}
	return h.Give(p, user, h.Keeper)
}
