package admission

import (
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/query"
)

// Releaser saves the owner's phase releases. Only the owner's own door may reach it.
type Releaser struct {
	Published *query.Snapshot
	Trusted   bundle.Profile
	Folder    string // for a package's files while they are checked
}
