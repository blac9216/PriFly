// Package admission saves an external, reviewed plan as proposed records. An import starts nothing
// and grants nothing.
package admission

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/checklists"
	"github.com/blac9216/PriFly/internal/store"
)

type object = map[string]any

// plan turns one bundle into records.
type plan struct {
	ctx     context.Context
	v       *store.View
	b       bundle.Bundle
	graph   bundle.File
	about   map[string]object    // what the plan says under a key: a node of its graph, or an obligation
	refs    map[string]store.Ref // of the record that a file became, by the file's ID, or that words became, by its own
	ids     map[string]string    // of what words became, by their name
	left    []any                // what was checked and is not saved, beside whole files
	records []map[string]any
	names   []store.Name
	bodies  [][]byte
	found   []bundle.Diagnostic // why the plan is refused
	err     error
}

func (p *plan) add(path, code, format string, args ...any) {
	if one := (bundle.Diagnostic{Path: path, Code: code, Detail: fmt.Sprintf(format, args...)}); !slices.Contains(p.found, one) { // it can be found twice
		p.found = append(p.found, one)
	}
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

// cited is a bundle's reference as a record holds it.
func cited(v any) any {
	if m, ok := v.(object); ok {
		return object{"id": m["id"], "revision": m["revision"], "digest": m["sha256"]}
	}
	return nil
}

func itself(v any) any { return v }

// each applies f to every item of a list, and leaves out what it gave already.
func each(v any, f func(any) any) []any {
	out := []any{}
	for _, one := range v.([]any) {
		if got := f(one); !slices.ContainsFunc(out, func(o any) bool { return same(o, got) }) {
			out = append(out, got)
		}
	}
	return out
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

// save adds rec as its record's next revision, unless the record already says the same: in the members that
// says names, or in all of them if it names none. It says which revision that is, and whether it is new.
func (p *plan) save(kind, id string, rec object, says ...string) (int64, bool) {
	old, revision := p.stored(id)
	maps.DeleteFunc(rec, func(_ string, v any) bool { return v == nil })
	rec["kind"], rec["schema_version"], rec["id"] = kind, json.Number("1"), id
	if kind == "work_item" {
		rec["schema_version"] = json.Number("2")
	}
	if kind != "work_item_dependency" { // its Work Item says it
		rec["project"] = named("project", p.b.Project)
	}
	rec["revision"] = json.Number(fmt.Sprint(revision))
	if old != nil {
		now := rec
		if len(says) > 0 {
			now = maps.Clone(old)
			for _, name := range says {
				now[name] = rec[name]
			}
			maps.DeleteFunc(now, func(_ string, v any) bool { return v == nil })
		}
		if same(old, now) {
			return revision, false
		}
	}
	rec["revision"] = json.Number(fmt.Sprint(revision + 1))
	p.records = append(p.records, rec)
	return revision + 1, true
}

// prefixes are of the kinds that a file of one revision becomes for good. Each revision is a record of its own.
var prefixes = map[string]string{"review_package": "pkg", "phase_release": "phr", "design_baseline": "dsb", "delivery_baseline": "dbl"}

// place names the record that a file becomes, and gives that record if an earlier import brought the same file. id is of
// a record that the plan itself names, which later revisions of the file revise. An older revision of such a file is
// refused, and one of a delivery baseline, whose obligations are such records. Both files stay with the Planning Record of the
// plan that brought them, because another one's plan would take them over.
func (p *plan) place(f bundle.File, kind, id string) object {
	if _, err := store.Canonical(f.Content); err != nil {
		p.add(f.ID, "unsaved-record", "Factory can't save what it says: %v", err)
	}
	n, newest := p.newest(name("file", f.ID), f.Revision)
	held, revised := n.ID != "", id != "" || kind == "delivery_baseline"
	if newest > f.Revision && revised {
		p.add(f.ID, "older-file", "Factory holds revision %d of it", newest)
	}
	if of, _ := p.newest(name("plan", f.ID), 1); revised && of.ID == "" {
		of.ID = p.refs[p.graph.ID].ID
		p.names = append(p.names, of)
	} else if revised && of.ID != p.refs[p.graph.ID].ID {
		p.add(f.ID, "other-record", "Factory holds it for the Planning Record %s", of.ID)
	}
	if !held {
		n.Digest, n.ID = f.Digest, cmp.Or(id, newID(prefixes[kind]))
		p.names = append(p.names, n)
	}
	rec, revision := p.stored(n.ID)
	p.refs[f.ID] = store.Ref{Kind: kind, ID: n.ID, Revision: max(revision, 1)}
	if !held {
		return nil
	}
	return rec
}

// body is a reference to bytes that the database is to hold.
func (p *plan) body(b []byte, media string) object {
	digest := fmt.Sprintf("%x", sha256.Sum256(b))
	p.bodies = append(p.bodies, b)
	return object{"digest": digest, "size": json.Number(fmt.Sprint(len(b))), "media_type": media, "location": "sqlite:artifact_blob/" + digest,
		"access": "Factory", "requirement": "REQUIRED", "retention": "for as long as the plan's records"}
}

// id is the ID that stands for the words together. They get a new one if they have none.
func (p *plan) id(prefix string, words ...string) string {
	n, _ := p.newest(name(append([]string{prefix}, words...)...), 1)
	if id := p.ids[n.Name]; id != "" {
		return id
	} else if n.ID == "" {
		n.ID = newID(prefix)
		p.names = append(p.names, n)
	}
	p.ids[n.Name] = n.ID
	return n.ID
}

// words saves one statement that the plan makes in words, and names its record. The same words are the same record: a policy
// in the project, found by its statement because another plan's keys are others, and the rest in the Planning Record. Words
// that are the key of a node or an obligation stand for its statement.
func (p *plan) words(kind, prefix string, v any) any {
	about, of := p.about[text(v)], p.refs[p.graph.ID]
	rec, says := object{"statement": cmp.Or(text(about["statement"]), text(v))}, []string{"statement"}
	scope, key := p.b.Project, text(rec["statement"])
	if kind != "policy" {
		scope, key, rec["planning_record"] = of.ID, text(v), exact(of)
	}
	if kind == "requirement" {
		rec["phase"], rec["scope"], rec["edges"] = p.graph.Content["phase"], p.graph.Content["scope"], []any{}
		rec["applicability"], says = cmp.Or(text(about["applicability"]), "APPLICABLE"), append(says, "applicability")
	}
	id := p.id(prefix, scope, key)
	if p.refs[id].ID == "" {
		revision, _ := p.save(kind, id, rec, says...)
		p.refs[id] = store.Ref{Kind: kind, ID: id, Revision: revision}
	}
	return exact(p.refs[id])
}

func (p *plan) policy(v any) any      { return p.words("policy", "pol", v) }
func (p *plan) constraint(v any) any  { return p.words("constraint", "cst", v) }
func (p *plan) requirement(v any) any { return p.words("requirement", "req", v) }

// profile is a version of a checklist, under the ID that the checklists give it.
func (p *plan) profile(v any) any {
	id := checklists.IDs[text(v)]
	if id == "" {
		p.add("$.profiles", "unknown-profile", "Factory has no checklist %s", bundle.Quote(v))
	}
	return exact(store.Ref{Kind: "rubric_profile", ID: id, Revision: 1})
}

// find is the record of the exact file that ref names, and the bytes of one in this bundle. An earlier import's record is
// given only if it is the file's for good.
func (p *plan) find(ref object) (store.Ref, []byte) {
	for _, f := range p.b.Files {
		if same(cited(ref), source(f.ID, f.Revision, f.Digest)) {
			return p.refs[f.ID], f.Raw
		}
	}
	revision, _ := ref["revision"].(json.Number).Int64()
	if n, _ := p.newest(name("file", text(ref["id"])), revision); n.ID != "" && n.Digest == ref["sha256"] {
		rec, revision := p.stored(n.ID)
		if kind := text(rec["kind"]); prefixes[kind] != "" {
			return store.Ref{Kind: kind, ID: n.ID, Revision: revision}, nil
		}
	}
	return store.Ref{}, nil
}

// refer names the record of the file that ref names, which must be of this kind. A plan may leave ref out.
func (p *plan) refer(path, kind string, ref any) any {
	m, ok := ref.(object)
	if !ok {
		return nil
	}
	r, _ := p.find(m)
	if r.Kind != kind {
		p.add(path, "unknown-record", "neither this bundle nor Factory has a %s with the ID, revision and digest of %s", strings.ReplaceAll(kind, "_", " "), bundle.Quote(m["id"]))
	}
	return exact(r)
}
