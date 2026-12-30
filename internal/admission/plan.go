// Package admission saves an external, reviewed plan as proposed records. An import starts nothing
// and grants nothing.
package admission

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/store"
)

type object = map[string]any

// plan turns one bundle into records.
type plan struct {
	ctx     context.Context
	v       *store.View
	b       bundle.Bundle
	refs    map[string]store.Ref // of the record that a file became, by the file's ID
	records []map[string]any
	names   []store.Name
	bodies  [][]byte
	found   []bundle.Diagnostic // why the plan is refused
	err     error
}

func (p *plan) add(path, code, format string, args ...any) {
	p.found = append(p.found, bundle.Diagnostic{Path: path, Code: code, Detail: fmt.Sprintf(format, args...)})
}

// newID is an ID that says nothing (D3 C2). What a file became is found by its saved name.
func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return prefix + "_" + hex.EncodeToString(v[:])
}

// name is what the words together are saved under.
func name(words ...string) string {
	b, _ := json.Marshal(words)
	return string(b)
}

// newest is what a revision of a name became in an earlier import, and the name's newest revision.
func (p *plan) newest(name string, revision int64) (store.Name, int64) {
	n, newest, err := p.v.Named(p.ctx, name, revision)
	p.err = cmp.Or(p.err, err)
	return n, newest
}

func named(kind, id string) object { return object{"kind": kind, "id": id} }

func exact(r store.Ref) object {
	return object{"kind": r.Kind, "id": r.ID, "revision": json.Number(fmt.Sprint(r.Revision))}
}

func source(id string, revision int64, digest string) object {
	return object{"id": id, "revision": json.Number(fmt.Sprint(revision)), "digest": digest}
}

func text(v any) string { s, _ := v.(string); return s }

func same(a, b any) bool {
	x, err := store.Canonical(a)
	y, other := store.Canonical(b)
	return err == nil && other == nil && bytes.Equal(x, y)
}

// stored is the current revision of a record, without what the writer adds, and nil if there is none.
func (p *plan) stored(id string) (rec object, revision int64) {
	b, found, err := p.v.Record(p.ctx, id)
	if p.err = cmp.Or(p.err, err); !found || err != nil {
		return nil, 0
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if p.err = cmp.Or(p.err, d.Decode(&rec)); p.err != nil {
		return nil, 0
	}
	revision, _ = rec["revision"].(json.Number).Int64()
	delete(rec, "provenance")
	if of, ok := rec["project"].(object); ok && of["id"] != p.b.Project {
		p.add(id, "other-project", "Factory holds it for the project %s", bundle.Quote(of["id"]))
	}
	return rec, revision
}

// save adds rec as its record's next revision, unless the record already says the same. It says
// which revision that is, and whether it is new.
func (p *plan) save(kind, id string, rec object) (int64, bool) {
	old, revision := p.stored(id)
	rec["kind"], rec["schema_version"], rec["id"] = kind, json.Number("1"), id
	rec["project"] = named("project", p.b.Project)
	rec["revision"] = json.Number(fmt.Sprint(revision))
	if old != nil && same(old, rec) {
		return revision, false
	}
	rec["revision"] = json.Number(fmt.Sprint(revision + 1))
	p.records = append(p.records, rec)
	return revision + 1, true
}
