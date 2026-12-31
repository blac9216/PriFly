package recovery

import (
	"cmp"
	"context"
	"errors"

	"github.com/blac9216/PriFly/internal/store"
)

// Every is how many files are added before the next root (O1).
const Every = 4096

// Manifest is what the storage holds of a recovery root, because on an empty machine the database that records the root
// is what is missing. Nothing has to trust it: a rebuild counts only if its end has the recorded digest.
type Manifest struct {
	Version   int    `json:"version"`
	Lineage   string `json:"lineage"`
	Position  uint64 `json:"position"`
	Sequence  int64  `json:"application_sequence"`
	Image     string `json:"image_sha256"`
	Git       []Git  `json:"git"`       // every commit that its records name
	Keys      []Key  `json:"keys"`      // what reading the parts takes
	Artifacts []Part `json:"artifacts"` // everything outside the database that its records need: evidence and bodies
}

// Key names a key. Its value is never written down.
type Key struct {
	Identity   string `json:"identity"`
	Generation int    `json:"generation"`
}

// Git is a commit in one of the project's repositories, by the record's ID.
type Git struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
}

// Part is one stored artifact.
type Part struct {
	Location string `json:"location"`
	Digest   string `json:"sha256"`
	Size     int64  `json:"size"`
}

// Roots records recovery roots.
type Roots struct {
	Keys  []Key
	Every uint64      // 0 is Every. 1 is for the next audited position, whatever was added
	early store.Audit // the last one that came too early for a root
}

// due is the manifest of the root to record now, or nil.
func (r *Roots) due(ctx context.Context, v *store.View) (*Manifest, error) {
	audit, err := v.LastAudit(ctx)
	if err != nil || audit == nil || *audit == r.early {
		return nil, err
	}
	lineage, sequence, found, err := v.Published(ctx, audit.Position, audit.Image)
	if err != nil || !found {
		return nil, err
	}
	roots, err := v.Roots(ctx, lineage)
	if err != nil {
		return nil, err
	}
	last := uint64(0)
	if len(roots) > 0 {
		last = roots[0].Position
	}
	if audit.Position < last+cmp.Or(r.Every, Every) {
		r.early = *audit
		return nil, nil
	} else if len(r.Keys) == 0 {
		return nil, errors.New("a recovery root can't be recorded: no key is named that reads what it needs")
	}
	m := &Manifest{Version: 1, Lineage: lineage, Position: audit.Position, Sequence: sequence, Image: audit.Image, Keys: r.Keys, Git: []Git{}, Artifacts: []Part{}}
	needed, err := v.Artifacts(ctx, sequence)
	for _, a := range needed {
		m.Artifacts = append(m.Artifacts, Part{a.Location, a.Digest, a.Size})
	}
	commits, err2 := v.Commits(ctx, sequence)
	for _, c := range commits {
		m.Git = append(m.Git, Git{c.Repository, c.Name})
	}
	return m, errors.Join(err, err2)
}
