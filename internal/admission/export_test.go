package admission

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
)

// Begin is a published database to import into, whether its storage is down, a plan's folder, the folder of a later one whose files
// have nearly 8 MiB in all, and what state the plan's Work Items are in.
func Begin(t *testing.T) (i *Importer, down *atomic.Bool, small, large string, states func() []any) {
	db, v := begin(t)
	r := importer(t, db, v)
	small, _ = bundletest.Plan(t).Put(t)
	d := next(bundletest.Plan(t))
	bundletest.Set("rpk4", "split_rule", strings.Repeat("x", 8<<20-32<<10))(d)
	large, _ = d.Put(t)
	return r.Importer, r.down, small, large, func() []any {
		return []any{r.published(t, bundletest.ID("wi", 1))["state"], r.published(t, bundletest.ID("wi", 2))["state"]}
	}
}

// Ready is a published database with an imported plan, and its package.
func Ready(t *testing.T) (*Releaser, string) {
	r, pkg := ready(t)
	return r.Releaser, pkg
}
