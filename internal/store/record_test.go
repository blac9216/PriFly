package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// A fixture file, testdata/records/<kind>.json, or <kind>.<version>.json from version 2 on, holds positive records and adverse cases for
// one family. An adverse case patches the positive record "base" names, the first by
// default. Besides the listed adverse cases, every positive record is swept: each object
// refuses an unknown property, each property refuses deletion unless "optional" lists it,
// each string refuses "", each reference a record of another kind unless anyKind lists it,
// each Git object a name that is none, each integer refuses 0 unless "zero" lists it, and each value
// refuses replacement by true. Each value "accepted" lists for a pointer must be accepted
// there, so every enum value is used. The sweeps read the record, not the schema, so a schema that
// loses a rule fails them. "*" in a listed path matches any array index.
//
// A later version of a family keeps the earlier schema and its fixture file, which show that
// records of the earlier version still validate under the schema they were written under.
type fixture struct {
	Valid    []json.RawMessage            `json:"valid"`
	Optional []string                     `json:"optional"`
	Zero     []string                     `json:"zero"`
	Accepted map[string][]json.RawMessage `json:"accepted"`
	Adverse  []struct {
		Name   string          `json:"name"`
		Base   int             `json:"base"`
		Set    *string         `json:"set"`
		Delete *string         `json:"delete"`
		Value  json.RawMessage `json:"value"`
		At     string          `json:"at"`
	} `json:"adverse"`
}

// versioned is the kind and the schema version of the fixture file name.
func versioned(name string) (kind, version string) {
	kind, version, later := strings.Cut(name, ".")
	if !later {
		version = "1"
	}
	return kind, version
}

func decode(t *testing.T, b []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func schemas(t *testing.T) *Schemas {
	t.Helper()
	s, err := RecordSchemas()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func fixtures(t *testing.T) map[string]fixture {
	t.Helper()
	files, err := filepath.Glob("testdata/records/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	out := map[string]fixture{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx fixture
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		if err := d.Decode(&fx); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if len(fx.Valid) == 0 {
			t.Fatalf("%s: no positive record", f)
		}
		out[strings.TrimSuffix(filepath.Base(f), ".json")] = fx
	}
	return out
}

func canonical(t *testing.T, v any) []byte {
	t.Helper()
	b, err := Canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// clone copies a decoded value so a patch does not reach the original.
func clone(v any) any {
	switch t := v.(type) {
	case map[string]any:
		m := map[string]any{}
		for k, x := range t {
			m[k] = clone(x)
		}
		return m
	case []any:
		a := make([]any, len(t))
		for i, x := range t {
			a[i] = clone(x)
		}
		return a
	}
	return v
}

// patch sets (or, with del, deletes) the value at a JSON pointer. Setting an array index
// one past the end appends.
func patch(t *testing.T, root any, ptr string, val any, del bool) any {
	t.Helper()
	root = clone(root)
	parts := strings.Split(ptr, "/")[1:]
	parent := root
	for _, p := range parts[:len(parts)-1] {
		switch c := parent.(type) {
		case map[string]any:
			parent = c[p]
		case []any:
			i, _ := strconv.Atoi(p)
			parent = c[i]
		}
	}
	last := parts[len(parts)-1]
	switch c := parent.(type) {
	case map[string]any:
		if _, ok := c[last]; !ok && del {
			t.Fatalf("delete %s: no such property", ptr)
		}
		if del {
			delete(c, last)
		} else {
			c[last] = val
		}
	case []any:
		i, err := strconv.Atoi(last)
		if err != nil || i > len(c) || del {
			t.Fatalf("patch %s: bad array index", ptr)
		}
		if i == len(c) {
			c = append(c, val)
			return patch(t, root, strings.Join(append([]string{""}, parts[:len(parts)-1]...), "/"), c, false)
		}
		c[i] = val
	default:
		t.Fatalf("patch %s: no such container", ptr)
	}
	return root
}

func get(root any, ptr string) any {
	for _, p := range strings.Split(ptr, "/")[1:] {
		switch c := root.(type) {
		case map[string]any:
			root = c[p]
		case []any:
			i, _ := strconv.Atoi(p)
			root = c[i]
		}
	}
	return root
}

// node is one value inside a record, by JSON pointer.
type node struct {
	ptr  string
	val  any
	prop bool // an object property, so deletable
}

func walk(ptr string, v any, prop bool, out *[]node) {
	*out = append(*out, node{ptr, v, prop})
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			walk(ptr+"/"+k, x, true, out)
		}
	case []any:
		for i, x := range t {
			walk(ptr+"/"+strconv.Itoa(i), x, false, out)
		}
	}
}

var index = regexp.MustCompile(`/[0-9]+(/|$)`)

func listed(ptr string, list []string) bool {
	g := index.ReplaceAllString(ptr, "/*$1")
	g = index.ReplaceAllString(g, "/*$1")
	for _, l := range list {
		if l == g {
			return true
		}
	}
	return false
}

func leaves(e *jsonschema.ValidationError, out *[]string) {
	if len(e.Causes) == 0 {
		loc := ""
		for _, p := range e.InstanceLocation {
			loc += "/" + p
		}
		*out = append(*out, loc)
	}
	for _, c := range e.Causes {
		leaves(c, out)
	}
}

// refused checks that the schema refuses v, and only at the pointer at or below it, so the
// case fails for the reason it names. A reference's kind and ID are checked against each
// other, so a fault in either is located at the reference.
func refused(t *testing.T, s *Schemas, name string, v any, at string) {
	t.Helper()
	err := s.ValidateRecord(canonical(t, v))
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		t.Errorf("%s: want a schema refusal at %q, got %v", name, at, err)
		return
	}
	var locs []string
	leaves(ve, &locs)
	for _, l := range locs {
		if l != at && !strings.HasPrefix(l, at+"/") {
			t.Errorf("%s: refused at %q, outside %q", name, l, at)
		}
	}
}

func TestEverySchemaHasFixtures(t *testing.T) {
	s, fx := schemas(t), fixtures(t)
	var a, b []string
	for k := range s.byKey {
		a = append(a, k)
	}
	for k := range fx {
		kind, version := versioned(k)
		b = append(b, kind+":"+version)
	}
	sort.Strings(a)
	sort.Strings(b)
	if strings.Join(a, " ") != strings.Join(b, " ") {
		t.Fatalf("schemas %v, fixtures %v", a, b)
	}
}

func TestPositiveRecordsRoundTrip(t *testing.T) {
	s, db := schemas(t), layoutDB(t)
	for kind, fx := range fixtures(t) {
		for i, raw := range fx.Valid {
			b := canonical(t, decode(t, raw))
			if err := s.ValidateRecord(b); err != nil {
				t.Errorf("%s valid[%d]: %v", kind, i, err)
				continue
			}
			if i == 0 {
				for ptr, vals := range fx.Accepted {
					for _, v := range vals {
						if err := s.ValidateRecord(canonical(t, patch(t, decode(t, raw), ptr, decode(t, v), false))); err != nil {
							t.Errorf("%s %s = %s: %v", kind, ptr, v, err)
						}
					}
				}
			}
			if again := canonical(t, decode(t, b)); !bytes.Equal(again, b) {
				t.Errorf("%s valid[%d]: re-encoding changed the bytes", kind, i)
			}
			sum := sha256.Sum256(b)
			d := hex.EncodeToString(sum[:])
			if _, err := db.Exec("INSERT OR IGNORE INTO record_content VALUES (?, ?, ?, ?)", d, get(decode(t, b), "/kind"), get(decode(t, b), "/schema_version"), b); err != nil {
				t.Fatal(err)
			}
			var back []byte
			if err := db.QueryRow("SELECT bytes FROM record_content WHERE digest = ?", d).Scan(&back); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(back, b) || s.ValidateRecord(back) != nil {
				t.Errorf("%s valid[%d]: stored bytes did not read back valid and identical", kind, i)
			}
		}
	}
}

func TestAdverseRecordsAreRefused(t *testing.T) {
	s := schemas(t)
	for kind, fx := range fixtures(t) {
		for _, a := range fx.Adverse {
			if a.Base < 0 || a.Base >= len(fx.Valid) {
				t.Fatalf("%s: %s: no positive record %d", kind, a.Name, a.Base)
			}
			base := decode(t, fx.Valid[a.Base])
			switch {
			case a.Set != nil && a.Delete == nil:
				refused(t, s, kind+": "+a.Name, patch(t, base, *a.Set, decode(t, a.Value), false), a.At)
			case a.Delete != nil && a.Set == nil:
				refused(t, s, kind+": "+a.Name, patch(t, base, *a.Delete, nil, true), a.At)
			default:
				t.Fatalf("%s: %s: give set or delete", kind, a.Name)
			}
		}
	}
}

// provenanceOptional are the provenance fields common.1.json makes optional: an owner's
// command has no Worker Attempt or Route.
var provenanceOptional = []string{"/provenance/worker_attempt", "/provenance/route"}

// anyKind are the references that may name a record of any kind.
var anyKind = strings.Fields("attempt_binding/subject attention_item/parts/what_happened/evidence/* attention_item/scope/* command_result/released/changed/* command_result/target " +
	"delivery_baseline/members/* finding/subject finding/violated/* ledger_event/subject package_annotation/location/record provider_obligation/source requirement/edges/*/target " +
	"review_package/files/*/record work_item_blocker/cause work_item_dependency/prerequisite worker_attempt/inputs/* worker_attempt/outputs/* worker_attempt/subject")

func TestSweptRecordsAreRefused(t *testing.T) {
	s := schemas(t)
	for kind, fx := range fixtures(t) {
		for i, raw := range fx.Valid {
			rec := decode(t, raw)
			var nodes []node
			walk("", rec, false, &nodes)
			name := func(what, ptr string) string { return kind + " valid[" + strconv.Itoa(i) + "] " + what + " " + ptr }
			for _, n := range nodes {
				if n.ptr == "" || n.ptr == "/kind" || n.ptr == "/schema_version" {
					if m, ok := n.val.(map[string]any); ok {
						m2 := clone(m).(map[string]any)
						m2["zz_unknown"] = "x"
						refused(t, s, name("unknown property in", "/"), m2, "")
					}
					continue
				}
				parent := n.ptr[:strings.LastIndex(n.ptr, "/")]
				at := n.ptr
				if p, _ := get(rec, parent).(map[string]any); p["kind"] != nil && p["id"] != nil {
					at = parent
				}
				if m, ok := n.val.(map[string]any); ok && m["kind"] != nil && m["id"] != nil {
					other := clone(m).(map[string]any) // no record refers to one of these
					other["kind"], other["id"] = "storage_grant", id("stg", 1)
					if v := patch(t, rec, n.ptr, other, false); !listed(kind+n.ptr, anyKind) {
						refused(t, s, name("another kind in", n.ptr), v, n.ptr)
					} else if err := s.ValidateRecord(canonical(t, v)); err != nil {
						t.Errorf("%s: %v", name("a listed reference takes any kind:", n.ptr), err)
					}
				}
				if slices.Contains([]string{"commit", "tree", "base", "before"}, n.ptr[len(parent)+1:]) {
					refused(t, s, name("no Git object in", n.ptr), patch(t, rec, n.ptr, "main", false), n.ptr)
				}
				if _, ok := n.val.(map[string]any); ok {
					refused(t, s, name("unknown property in", n.ptr), patch(t, rec, n.ptr+"/zz_unknown", "x", false), n.ptr)
				}
				if n.prop && !listed(n.ptr, append(fx.Optional, provenanceOptional...)) {
					refused(t, s, name("deleting", n.ptr), patch(t, rec, n.ptr, nil, true), parent)
				}
				if _, ok := n.val.(string); ok {
					refused(t, s, name("empty", n.ptr), patch(t, rec, n.ptr, "", false), at)
				}
				if _, ok := n.val.(json.Number); ok && !listed(n.ptr, fx.Zero) {
					refused(t, s, name("zero", n.ptr), patch(t, rec, n.ptr, json.Number("0"), false), at)
				}
				refused(t, s, name("true for", n.ptr), patch(t, rec, n.ptr, true, false), at)
			}
		}
		for _, l := range append(fx.Optional, fx.Zero...) {
			found := false
			for _, raw := range fx.Valid {
				var nodes []node
				walk("", decode(t, raw), false, &nodes)
				for _, n := range nodes {
					found = found || listed(n.ptr, []string{l})
				}
			}
			if !found {
				t.Errorf("%s: listed path %s is in no positive record", kind, l)
			}
		}
	}
}

// TestRecordIDsAreRefused changes each positive record's own ID. The prefix comes from the
// record, not the schema.
func TestRecordIDsAreRefused(t *testing.T) {
	s := schemas(t)
	for kind, fx := range fixtures(t) {
		base := decode(t, fx.Valid[0])
		id := base.(map[string]any)["id"].(string)
		p, hex, _ := strings.Cut(id, "_")
		for name, bad := range map[string]string{
			"after a letter":  "x" + id,
			"one digit long":  id + "0",
			"one digit short": id[:len(id)-1],
			"upper-case hex":  p + "_" + strings.ToUpper(hex[:31]) + "A",
			"not hex":         p + "_g" + hex[1:],
		} {
			refused(t, s, kind+" id "+name, patch(t, base, "/id", bad, false), "/id")
		}
	}
}

// TestSchemasStandAlone validates against each family's schema directly, past the lookup by
// kind and schema version, so a schema refuses another kind, version or shape by itself.
func TestSchemasStandAlone(t *testing.T) {
	s := schemas(t)
	for kind, fx := range fixtures(t) {
		k, version := versioned(kind)
		sch := s.byKey[k+":"+version]
		base := decode(t, fx.Valid[0])
		other := "project"
		if kind == other {
			other = "repository"
		}
		for _, c := range []struct {
			name string
			v    any
			at   string
		}{
			{"another kind", patch(t, base, "/kind", other, false), "/kind"},
			{"another version", patch(t, base, "/schema_version", json.Number("3"), false), "/schema_version"},
			{"no kind", patch(t, base, "/kind", nil, true), ""},
			{"no version", patch(t, base, "/schema_version", nil, true), ""},
			{"an array", []any{base}, ""},
		} {
			err := sch.Validate(c.v)
			var ve *jsonschema.ValidationError
			if !errors.As(err, &ve) {
				t.Errorf("%s %s: want a refusal, got %v", kind, c.name, err)
				continue
			}
			var locs []string
			leaves(ve, &locs)
			for _, l := range locs {
				if l != c.at && !strings.HasPrefix(l, c.at+"/") {
					t.Errorf("%s %s: refused at %q, outside %q", kind, c.name, l, c.at)
				}
			}
		}
	}
}

// TestWorkItemVersion2OnlyAdds holds the second version to every rule of the first, so that the
// first's adverse cases stand for both.
func TestWorkItemVersion2OnlyAdds(t *testing.T) {
	read := func(name string) any {
		b, err := os.ReadFile("schemas/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return patch(t, patch(t, decode(t, b), "/$id", "", false), "/description", "", false)
	}
	second := patch(t, read("work_item.2.json"), "/properties/schema_version/const", json.Number("1"), false)
	for _, name := range []string{"predicted_size", "divided_from", "validation_targets"} {
		second = patch(t, second, "/properties/"+name, nil, true)
	}
	if one, two := canonical(t, read("work_item.1.json")), canonical(t, second); !bytes.Equal(one, two) {
		t.Errorf("version 1 is\n%s\nversion 2 without its new fields\n%s", one, two)
	}
}

func TestUnknownVersionsAreRefused(t *testing.T) {
	s := schemas(t)
	for kind, fx := range fixtures(t) {
		base := decode(t, fx.Valid[0])
		for _, c := range []struct {
			ptr string
			val any
			del bool
		}{
			{"/schema_version", json.Number("3"), false},
			{"/schema_version", json.Number("0"), false},
			{"/schema_version", "1", false},
			{"/schema_version", nil, true},
			{"/kind", kind + "_v2", false},
			{"/kind", nil, true},
		} {
			err := s.ValidateRecord(canonical(t, patch(t, base, c.ptr, c.val, c.del)))
			if !errors.Is(err, ErrUnknownSchema) {
				t.Errorf("%s: %s=%v (delete %v): want ErrUnknownSchema, got %v", kind, c.ptr, c.val, c.del, err)
			}
		}
	}
}

func TestNonCanonicalBytesAreRefused(t *testing.T) {
	s := schemas(t)
	fx := fixtures(t)["repository"]
	b := canonical(t, decode(t, fx.Valid[0]))
	var indented bytes.Buffer
	if err := json.Indent(&indented, b, "", " "); err != nil {
		t.Fatal(err)
	}
	body := string(b[1:])
	for name, c := range map[string]string{
		"indented":             indented.String(),
		"trailing newline":     string(b) + "\n",
		"leading space":        " " + string(b),
		"second value":         string(b) + "{}",
		"keys out of order":    `{"schema_version":1,` + strings.Replace(body, `"schema_version":1,`, "", 1),
		"duplicate key":        `{"revision":1,` + body,
		"number with fraction": strings.Replace(string(b), `"revision":1`, `"revision":1.0`, 1),
		"number with exponent": strings.Replace(string(b), `"revision":1`, `"revision":1e0`, 1),
		"number past 64 bits":  strings.Replace(string(b), `"revision":1`, `"revision":99999999999999999999`, 1),
		"escaped character":    strings.Replace(string(b), `"main"`, `"m`+string(rune(92))+`u0061in"`, 1),
		"invalid UTF-8":        strings.Replace(string(b), `"main"`, "\"ma\xffin\"", 1),
	} {
		if c == string(b) {
			t.Fatalf("%s: case does not change the bytes", name)
		}
		if err := s.ValidateRecord([]byte(c)); !errors.Is(err, ErrNotCanonical) {
			t.Errorf("%s: want ErrNotCanonical, got %v", name, err)
		}
	}
	// Canonical form is checked first: bytes that are also of an unknown kind, or also
	// refused by their schema, are refused as not canonical.
	for name, v := range map[string]any{
		"unknown kind":   patch(t, decode(t, b), "/kind", "zz_unknown", false),
		"schema-invalid": patch(t, decode(t, b), "/repository_name", nil, true),
	} {
		var ind bytes.Buffer
		if err := json.Indent(&ind, canonical(t, v), "", " "); err != nil {
			t.Fatal(err)
		}
		if err := s.ValidateRecord(ind.Bytes()); !errors.Is(err, ErrNotCanonical) {
			t.Errorf("indented and %s: want ErrNotCanonical, got %v", name, err)
		}
	}
	if err := s.ValidateRecord([]byte("{")); err == nil {
		t.Error("truncated bytes accepted")
	}
}

// TestReferencePrefixesMatchTheLayout pins each reference kind's ID prefix in
// common.1.json, one prefix per kind, and the tabled kinds to the prefixes the migration
// ties them to; then checks that a reference's ID must be its kind's prefix, "_" and 32
// lowercase hex digits.
func TestReferencePrefixesMatchTheLayout(t *testing.T) {
	b, err := os.ReadFile("schemas/common.1.json")
	if err != nil {
		t.Fatal(err)
	}
	var common struct {
		Defs struct {
			Typed struct {
				Properties struct {
					Kind struct{ Enum []string }
				}
				AllOf []struct {
					If struct {
						Properties struct{ Kind struct{ Const string } }
					}
					Then struct {
						Properties struct{ ID struct{ Pattern string } }
					}
				}
			}
		} `json:"$defs"`
	}
	if err := json.Unmarshal(b, &common); err != nil {
		t.Fatal(err)
	}
	typed := common.Defs.Typed
	prefix, kindOf := map[string]string{}, map[string]string{}
	for _, r := range typed.AllOf {
		k, p := r.If.Properties.Kind.Const, strings.TrimSuffix(strings.TrimPrefix(r.Then.Properties.ID.Pattern, "^"), "_")
		if prefix[k] != "" || kindOf[p] != "" {
			t.Errorf("kind %q or prefix %q has two rows", k, p)
		}
		prefix[k], kindOf[p] = p, k
	}
	if len(prefix) != len(typed.Properties.Kind.Enum) {
		t.Errorf("%d kinds but %d prefix rows", len(typed.Properties.Kind.Enum), len(prefix))
	}
	for _, k := range typed.Properties.Kind.Enum {
		if prefix[k] == "" {
			t.Errorf("kind %q has no prefix row", k)
		}
	}
	for p, k := range kinds {
		if prefix[k] != p {
			t.Errorf("kind %q: schema prefix %q, layout prefix %q", k, prefix[k], p)
		}
	}
	if len(prefix) != len(referenceKinds) {
		t.Errorf("schema has %d kinds, want %d", len(prefix), len(referenceKinds))
	}
	s := schemas(t)
	base := decode(t, fixtures(t)["requirement"].Valid[0])
	hex := strings.Repeat("0123456789abcdef", 2)
	for k, p := range referenceKinds {
		if prefix[k] != p {
			t.Errorf("kind %q: schema prefix %q, want %q", k, prefix[k], p)
		}
		target := func(id string) any {
			return patch(t, base, "/edges/0/target", map[string]any{"kind": k, "id": id, "revision": json.Number("1")}, false)
		}
		if err := s.ValidateRecord(canonical(t, target(p+"_"+hex))); err != nil {
			t.Errorf("kind %q: reference refused: %v", k, err)
		}
		for name, id := range map[string]string{
			"after a letter":  "x" + p + "_" + hex,
			"one digit long":  p + "_" + hex + "0",
			"one digit short": p + "_" + hex[1:],
			"upper-case hex":  p + "_" + strings.ToUpper(hex),
			"not hex":         p + "_g" + hex[1:],
			"no separator":    p + hex,
			"a second prefix": p + "_x_" + hex,
		} {
			refused(t, s, k+" reference ID "+name, target(id), "/edges/0/target")
		}
	}
}

// referenceKinds is every kind a reference may name, with its ID prefix: the tabled kinds
// and the kinds referenced before they have a table.
var referenceKinds = map[string]string{
	"project": "prj", "repository": "repo", "delivery_baseline": "dbl", "requirement": "req",
	"work_item": "wi", "work_item_dependency": "dep", "work_item_blocker": "blk", "worker_attempt": "att",
	"finding": "fnd", "review_result": "rvr", "validation_target": "vt", "package_annotation": "ann",
	"verification_evidence": "evd", "command_result": "cmd", "ledger_event": "evt", "attempt_binding": "atb", "attempt_launch": "lch", "validation_run": "vrn", "worker_container": "wct", "worker_job": "job",
	"attention_item": "atn", "attempt_report": "rpt", "owner_action": "oac", "storage_grant": "stg", "recovery_root": "rrm", "provider_obligation": "pob", "candidate": "cnd", "acceptance_certificate": "crt", "incomplete_review": "irv", "conversation_entry": "cve",
	"actor": "act", "route": "rte", "planning_record": "plr", "phase_release": "phr", "review_package": "pkg",
	"policy": "pol", "rubric_profile": "rbp", "change_request": "chr", "goal": "gol", "constraint": "cst",
	"validation_environment": "ven", "lane": "lan", "implementation_envelope": "ien", "execution_envelope": "xen",
	"workspace": "wsp", "workspace_lease": "wsl", "verification_plan": "vpl", "design_baseline": "dsb",
}

// jobRoles maps each job contract prefix in worker-prompts.md to its role, and roleModule
// each role to its role contract's name.
var jobRoles = map[string]string{
	"scout": "SCOUT", "research": "RESEARCHER", "architect": "ARCHITECT", "planner": "PLANNER",
	"estimate": "ESTIMATOR", "implement": "IMPLEMENTER", "rebase": "REBASER", "review": "REVIEWER",
	"validate": "VALIDATOR", "triage": "TRIAGE", "audit": "AUDITOR", "arbitrate": "ARBITER", "curate": "CURATOR",
}

var roleModule = map[string]string{
	"SCOUT": "scout", "RESEARCHER": "researcher", "ARCHITECT": "architect", "PLANNER": "planner",
	"ESTIMATOR": "estimator", "IMPLEMENTER": "implementer", "REBASER": "rebaser", "REVIEWER": "reviewer",
	"VALIDATOR": "validator", "TRIAGE": "triage", "AUDITOR": "auditor", "ARBITER": "arbiter", "CURATOR": "curator",
}

// TestEveryJobContractIsAccepted reads every job contract worker-prompts.md names and checks
// that an attempt of its role accepts it with that role's contract, and that each role
// refuses another role's job or role contract and a malformed one.
func TestEveryJobContractIsAccepted(t *testing.T) {
	doc, err := os.ReadFile("../../docs/reference/worker-prompts.md")
	if err != nil {
		t.Fatal(err)
	}
	contracts := regexp.MustCompile("`([a-z]+)[.]([a-z-]+)/v([0-9]+)`").FindAllStringSubmatch(string(doc), -1)
	s := schemas(t)
	base := decode(t, fixtures(t)["worker_attempt"].Valid[0])
	set := func(role, rc, jc string) any {
		v := patch(t, base, "/role", role, false)
		v = patch(t, v, "/role_contract", rc, false)
		return patch(t, v, "/job_contract", jc, false)
	}
	jobs, cases, seenRole := 0, 0, map[string]bool{}
	for _, m := range contracts {
		if m[1] == "role" {
			continue
		}
		role, ok := jobRoles[m[1]]
		if !ok {
			t.Errorf("job contract %s: prefix %q names no role", m[0], m[1])
			continue
		}
		jobs++
		seenRole[role] = true
		jc, rc := strings.Trim(m[0], "`"), "role."+roleModule[role]+"/v2"
		if err := s.ValidateRecord(canonical(t, set(role, rc, jc))); err != nil {
			t.Errorf("%s as %s: %v", jc, role, err)
		}
		other := "IMPLEMENTER"
		if role == other {
			other = "REVIEWER"
		}
		refused(t, s, jc+" with role "+other, set(other, "role."+roleModule[other]+"/v2", jc), "/job_contract")
		refused(t, s, jc+" with another role contract", set(role, "role."+roleModule[other]+"/v2", jc), "/role_contract")
		refused(t, s, jc+" after a letter", set(role, rc, "x"+jc), "/job_contract")
		refused(t, s, jc+" with trailing text", set(role, rc, jc+"x"), "/job_contract")
		refused(t, s, "role contract after a letter for "+role, set(role, "x"+rc, jc), "/role_contract")
		refused(t, s, "role contract with trailing text for "+role, set(role, rc+"x", jc), "/role_contract")
		for _, bad := range malformedContracts(jc) {
			refused(t, s, "job contract "+bad, set(role, rc, bad), "/job_contract")
			cases++
		}
		for _, bad := range malformedContracts(rc) {
			refused(t, s, "role contract "+bad+" for "+role, set(role, bad, jc), "/role_contract")
			cases++
		}
	}
	if cases != jobs*2*len(malformedContracts("a.b/v1")) {
		t.Errorf("ran %d malformed-contract cases over %d contracts", cases, jobs)
	}
	if jobs < 35 || len(seenRole) != len(jobRoles) {
		t.Errorf("read %d job contracts over %d roles, want at least 35 over %d", jobs, len(seenRole), len(jobRoles))
	}
}

// malformedContracts returns contract c, of the form "<prefix>.<name>/v<N>", broken in each way
// a role row's pattern refuses: version zero, a leading zero, no version, an underscore or a
// capital at the start of the name, and an underscore or a capital inside it.
func malformedContracts(c string) []string {
	head := c[:strings.LastIndex(c, "/v")]
	dot := strings.Index(head, ".")
	prefix, name := head[:dot+1], head[dot+1:]
	return []string{
		head + "/v0",
		head + "/v01",
		head,
		head + "/",
		prefix + "_" + name + c[len(head):],
		prefix + strings.ToUpper(name[:1]) + name[1:] + c[len(head):],
		head + "_x" + c[len(head):],
		head + "X" + c[len(head):],
	}
}

func TestCompileSchemasRefusesABadSet(t *testing.T) {
	doc := func(id, extra string) []byte {
		return []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"` + id + `"` + extra + `}`)
	}
	good := doc("urn:prifly:schema:x:1", "")
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, fsys := range map[string]fstest.MapFS{
		"bad file name":    {"s/x.json": {Data: good}},
		"version zero":     {"s/x.0.json": {Data: doc("urn:prifly:schema:x:0", "")}},
		"$id mismatch":     {"s/x.1.json": {Data: doc("urn:prifly:schema:y:1", "")}},
		"no $schema":       {"s/x.1.json": {Data: []byte(`{"$id":"urn:prifly:schema:x:1"}`)}},
		"draft 7":          {"s/x.1.json": {Data: []byte(`{"$schema":"http://json-schema.org/draft-07/schema#","$id":"urn:prifly:schema:x:1"}`)}},
		"not JSON":         {"s/x.1.json": {Data: []byte(`{`)}},
		"not an object":    {"s/x.1.json": {Data: []byte(`[]`)}},
		"file $ref":        {"s/x.1.json": {Data: doc("urn:prifly:schema:x:1", `,"$ref":"file://`+filepath.ToSlash(outside)+`"`)}},
		"symlink":          {"s/x.1.json": {Data: []byte("../t/x.1.json"), Mode: os.ModeSymlink}, "t/x.1.json": {Data: good}},
		"no such dir":      {},
		"unresolvable ref": {"s/x.1.json": {Data: doc("urn:prifly:schema:x:1", `,"$ref":"urn:prifly:schema:y:1"`)}},
	} {
		if _, err := CompileSchemas(fsys, "s"); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
	for name, fsys := range map[string]fstest.MapFS{
		"one schema":     {"s/x.1.json": {Data: good}},
		"symlink target": {"s/x.1.json": {Data: good}, "t/x.1.json": {Data: good}},
		"a reference":    {"s/x.1.json": {Data: doc("urn:prifly:schema:x:1", `,"$ref":"urn:prifly:schema:common:1"`)}, "s/common.1.json": {Data: doc("urn:prifly:schema:common:1", "")}},
	} {
		if _, err := CompileSchemas(fsys, "s"); err != nil {
			t.Errorf("control %s: %v", name, err)
		}
	}
}

func TestCanonicalEncoding(t *testing.T) {
	got, err := Canonical(decode(t, []byte(` {"b": "<&>", "a": [1, {"d": -2, "c": "é", "e": 0}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"a":[1,{"c":"é","d":-2,"e":0}],"b":"<&>"}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
	for _, n := range []string{"-0", "1.0", "1e0", "-1.5", "9223372036854775808"} {
		if _, err := Canonical(decode(t, []byte(`{"a":[{"b":`+n+`}]}`))); !errors.Is(err, ErrNotCanonical) {
			t.Errorf("number %s: want ErrNotCanonical, got %v", n, err)
		}
	}
	for name, v := range map[string]any{"float64": 1.0, "invalid UTF-8": "a\xffb", "invalid UTF-8 in a key": map[string]any{"a\xffb": 1}, "another type": []string{"a\xffb"}} {
		if _, err := Canonical(map[string]any{"a": []any{v}}); !errors.Is(err, ErrNotCanonical) {
			t.Errorf("%s: want ErrNotCanonical, got %v", name, err)
		}
	}
}
