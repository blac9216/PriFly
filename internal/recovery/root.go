package recovery

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

const (
	// RootType is the command that records a recovery root.
	RootType = "recovery_root.record"
	// RootsPrefix is the folder of the roots' manifests, in every generation and version: an empty machine knows no more
	// than the bucket. Every ordinary grant has to cover it. A renewal takes over the folders of the grant before.
	RootsPrefix = "roots/"
	// Every is how many files are added before the next root (O1).
	Every = 4096
)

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

// Lane is where a root's command goes: a *publication.Lane that knows RootType.
type Lane interface {
	SubmitStored(ctx context.Context, c store.Command, bodies map[string]publication.Body, up publication.Uploads, decide publication.Decide) (publication.Answer, error)
}

// List lists RootsPrefix, as r2transport's List does.
type List func(ctx context.Context, each func(key string, size int64) error) error

// Roots records recovery roots.
type Roots struct {
	Read    func(func(*store.View) error) error // the published state
	Lane    Lane
	Uploads publication.Uploads // to RootsPrefix
	List    List                // as the client that uploads
	Actor   string
	Keys    []Key
	Every   uint64      // 0 is Every. 1 is for the next audited position, whatever was added
	early   store.Audit // the last one that came too early for a root
}

// Refresh records the last audited position as a root, if Every files or more were added since the last root. It is called
// after each publication, and by one caller at a time. After an error, the next call tries again. ctx has to end.
func (r *Roots) Refresh(ctx context.Context) error {
	var m *Manifest
	err := r.Read(func(v *store.View) (err error) {
		m, err = r.due(ctx, v)
		return err
	})
	if err != nil || m == nil {
		return err
	}
	// An upload that its grant doesn't allow would wait for ever, so the folder is asked for first. A recovery lists it too.
	if err := r.List(ctx, func(string, int64) error { return nil }); err != nil {
		return fmt.Errorf("no recovery root can be stored in %s: %w", RootsPrefix, err)
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	digest, id, command := hex.EncodeToString(sum[:]), name("rrm"), name("cmd")
	c := store.Command{ID: command, Type: RootType, TypeVersion: 1, Actor: r.Actor, Correlation: "recovery root", RequestDigest: digest}
	a, err := r.Lane.SubmitStored(ctx, c, map[string]publication.Body{digest: {MediaType: "application/json", Bytes: body}}, r.Uploads, func(v *store.View) (store.Write, error) {
		if roots, err := v.Roots(ctx, m.Lineage); err != nil {
			return store.Write{}, err
		} else if len(roots) > 0 && roots[0].Position >= m.Position {
			return store.Write{}, fmt.Errorf("position %d is a recovery root already", roots[0].Position) // by an earlier try
		}
		return store.Write{Records: []map[string]any{{"kind": "recovery_root", "schema_version": 1, "id": id, "revision": 1, "lineage": m.Lineage,
			"position": int64(m.Position), "application_sequence": m.Sequence, "image_digest": m.Image, "manifest": map[string]any{"location": "r2:" + RootsPrefix + digest, "digest": digest,
				"size": int64(len(body)), "media_type": "application/json", "access": "Factory replica credentials", "requirement": "REQUIRED", "retention": "Recovery root"}}},
			Events: []store.Event{{ID: name("evt"), Type: "recovery_root.recorded", TypeVersion: 1, Subject: store.Ref{Kind: "recovery_root", ID: id, Revision: 1}}}}, nil
	})
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("recording a recovery root ended as %s", a.Disposition)
	}
	return err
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

// name is a new random ID.
func name(prefix string) string {
	b := make([]byte, 16)
	rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}
