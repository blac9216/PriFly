//go:build linux

package arms

import (
	"context"
	"slices"

	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
)

// Watched is what one look at an attempt shows. It proves nothing: an attempt has ended once that is saved, whatever its
// container or its pane look like.
type Watched struct {
	Container *launcher.Container // nil if there is none
	Unseen    error               // why that isn't known
	Pane      herdr.State         // empty if no pane is saved
	PaneWhy   string
	Shows     herdr.Untrusted // the end of what the pane shows
	Cut       bool            // there is more before it
	Waits     string          // why its cleanup wasn't proved at the last try
}

// Watch looks at one attempt. It changes and saves nothing.
func (a *Arms) Watch(ctx context.Context, h saved.Held) (w Watched) {
	all, err := a.Launcher.List(ctx)
	w.Unseen = err
	if i := slices.IndexFunc(all, func(c launcher.Container) bool { return h.Create != nil && mine(c, held{Held: h}) }); i >= 0 {
		w.Container = &all[i]
	}
	if h.Pane != nil && !h.Pane.None {
		now, text, cut, err := a.Panes.Look(ctx, program(h.Pane))
		if w.Pane, w.PaneWhy, w.Shows, w.Cut = now.State, now.Reason, text, cut; err != nil {
			w.Pane, w.PaneWhy, w.Shows = herdr.StateUnknown, err.Error(), ""
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	w.Waits = a.waits[h.Attempt.ID]
	return w
}
