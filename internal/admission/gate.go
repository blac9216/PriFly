package admission

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"syscall"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

// gate is a package that passed every check of a bundle again, just now.
type gate struct {
	rec     object // the package, as it is saved
	b       bundle.Bundle
	refusal error // nothing can be released of it
	failed  error // it no longer passes the checks of an import
}

// gate reads the package's exact files back from the database, and checks them as an import does, with
// whom the owner trusts now.
func (r *Releaser) gate(ctx context.Context, id string) (g *gate, err error) {
	const bring = "Import a corrected package."
	g = &gate{}
	files, all := map[string][]byte{}, []bundle.File{}
	err = r.Published.Read(func(v *store.View) (err error) {
		if g.rec, err = current(ctx, v, id); err != nil || g.rec["kind"] != "review_package" {
			g.rec = nil
			return err
		}
		body := func(name, digest string) {
			if err != nil || g.refusal != nil {
				return
			}
			if files[name], err = v.Body(ctx, digest); errors.Is(err, sql.ErrNoRows) {
				g.refusal, err = problem("the package can't be put together whole", fmt.Sprintf("Factory no longer holds %s, SHA-256 %s", bundle.Quote(name), digest), "Import a new package with this file, or restore Factory's database.", "package_refused"), nil
			}
		}
		defer func() {
			if err == nil && g.refusal != nil { // its files may not say it any more, and a release that runs has to be found
				g.b.Initiative, err = initiativeOf(ctx, v, id)
			}
		}()
		if body("bundle.json", text(at(g.rec, "manifest", "digest"))); err != nil || g.refusal != nil {
			return err
		}
		var manifest struct {
			Artifacts []struct {
				ID, Schema, Path, SHA256 string
				Revision                 int64
			}
		}
		if err := json.Unmarshal(files["bundle.json"], &manifest); err != nil {
			return err
		}
		for _, a := range manifest.Artifacts {
			body(a.Path, a.SHA256)
			f := bundle.File{ID: a.ID, Revision: a.Revision, Type: a.Schema}
			_ = json.Unmarshal(files[a.Path], &f.Content) // it could be read when it was imported
			all = append(all, f)
		}
		return err
	})
	if g.rec == nil {
		g.refusal = invalid("Factory holds no package %s", bundle.Quote(id))
	}
	if err != nil || g.refusal != nil {
		return g, err
	}
	dir, err := os.MkdirTemp(r.Folder, "release-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := Unpack(dir, files); err != nil {
		return nil, err
	}
	b, found, _ := bundle.Read(dir, r.Trusted)
	if g.b = b; len(found) > 0 {
		g.b.Files = all // Read gives none then
	}
	if own := brought(g.b); len(own) > 0 && own[0].ID != at(g.rec, "source", "id") {
		g.refusal = invalid("the package is only the history of %s", own[0].ID)
	} else if len(found) > 0 {
		g.failed = problem("the package no longer passes its checks", said(found), bring, "package_refused")
	} else if g.question() == nil {
		g.failed = problem("the package can't be confirmed", "its question offers nothing that a confirmation chooses", bring, "package_refused")
	}
	return g, nil
}

// initiativeOf is that of a package which the owner was asked about, as each one was that is released. It is empty for another.
func initiativeOf(ctx context.Context, v *store.View, pkg string) (string, error) {
	for after := ""; ; {
		items, err := v.List(ctx, "attention_item", "", after, 100)
		if err != nil || len(items) == 0 {
			return "", err
		}
		for _, b := range items {
			var i attention.Item
			if err := json.Unmarshal(b, &i); err != nil {
				return "", err
			}
			if after = i.ID; i.Condition == question(pkg) && i.OwnerAction != nil {
				action, err := current(ctx, v, i.OwnerAction.Action.ID)
				return text(action["initiative"]), err
			}
		}
	}
}

// check fails unless the package can still be relied on, as things are in v: nothing of it has changed, its maker is
// known, and no Finding blocks it. If its release is running, and only its budget is to change, the package needn't pass
// again: more or less budget decides nothing about the plan. It returns the planning record that the package holds.
func (g *gate) check(ctx context.Context, v *store.View, running bool) (graph object, err error) {
	if g.refusal != nil {
		return nil, g.refusal
	}
	p := &plan{ctx: ctx, v: v}
	id := text(g.rec["id"])
	now, _ := p.stored(id)
	was := maps.Clone(g.rec)
	delete(was, "provenance")
	if p.err != nil {
		return nil, p.err
	} else if !same(now, was) {
		return nil, stale("package %s has changed", id)
	}
	subjects := []any{}
	for _, one := range g.rec["files"].([]any) {
		if ref, ok := one.(object)["record"].(object); ok {
			subjects = append(subjects, ref)
			if ref["kind"] == "planning_record" {
				graph = ref
			}
		}
	}
	if running {
		return graph, nil
	}
	for _, f := range g.b.Files { // a newer revision of any of its files is another package
		if _, newest := p.newest(name("file", f.ID), f.Revision); newest > f.Revision {
			return nil, stale("Factory holds revision %d of %s, and the package has %d", newest, f.ID, f.Revision)
		}
	}
	if p.err != nil {
		return nil, p.err
	} else if g.failed != nil {
		return nil, g.failed
	}
	if g.rec["producer"] == nil {
		return nil, problem("who made the package isn't known", text(g.rec["unknown_producer"]), "Import an evaluation of exactly this package, or a new package if its evaluations name different producers.", "unknown_producer")
	}
	if open, err := v.Blocking(ctx, subjects); err != nil {
		return nil, err
	} else if open != "" {
		return nil, problem("a Finding that blocks the package isn't resolved", open, "Resolve it, or import a corrected plan.", "")
	}
	return graph, nil
}

// Unpack writes a bundle's files into dir, and nowhere else.
func Unpack(dir string, files map[string][]byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for name, b := range files {
		if !fs.ValidPath(name) {
			return fmt.Errorf("%q is no path in a bundle: %w", name, syscall.EINVAL)
		}
		if err := errors.Join(root.MkdirAll(path.Dir(name), 0o700), root.WriteFile(name, b, 0o600)); err != nil {
			return err
		}
	}
	return nil
}

// problem is a refusal that nothing but a message of its own tells the owner.
func problem(what, fact, next, tell string) error {
	return &refusal{"INVALID_CONTENT", what + ": " + fact, next, tell, fact}
}

func stale(format string, args ...any) error {
	return &refusal{reason: "STALE_REVISION", detail: fmt.Sprintf(format, args...), next: "ask for the release again, and read what it shows then"}
}

func invalid(format string, args ...any) error {
	return &refusal{reason: "INVALID_CONTENT", detail: fmt.Sprintf(format, args...), next: "correct the plan or what is asked for"}
}

// current is a record as it is saved, or nil.
func current(ctx context.Context, v *store.View, id string) (rec object, err error) {
	b, found, err := v.Record(ctx, id)
	if !found || err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return rec, d.Decode(&rec)
}

// at is the value at a path of a record, or nil.
func at(v any, path ...string) any {
	for _, name := range path {
		m, _ := v.(object)
		v = m[name]
	}
	return v
}
