// The published JSON Schema of the files a planning bundle holds
// (schemas/bundle.1.json): printed from the tables in shapes, and held to what the
// checker reports. prifly never reads it.

package bundle

import (
	"bytes"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	schemaFile = "schemas/bundle.1.json"
	schemaID   = "urn:prifly:schema:bundle:1"
)

var update = flag.Bool("update", false, "write "+schemaFile+" instead of comparing it")

// jsonObject is an object of a printed schema; its keys print in byte order.
type jsonObject = map[string]any

// byHand states the fields the tables leave to elsewhere, as graph.go, content.go
// and provenance.go check them.
var byHand = map[string]field{
	"ExecutionEnvelope/v1.bounds": req("bounds", object(req("attempts", positive), req("repairs_per_attempt", positive),
		req("attempt_minutes", positive), req("worker_minutes", positive))),

	"QualityEvaluation/v1.subject":               req("subject", ref("")),
	"QualityEvaluation/v1.producer":              req("producer", rule{is: "party"}),
	"QualityEvaluation/v1.reviewer":              req("reviewer", rule{is: "party"}),
	"QualityEvaluation/v1.results.criterion":     req("criterion", text),
	"QualityEvaluation/v1.results.result":        req("result", enum("PASS", "NOT_APPLICABLE")), // FAIL and UNKNOWN reject admission
	"QualityEvaluation/v1.results.applicability": opt("applicability", rule{is: "unread"}),
	"QualityEvaluation/v1.results.evidence":      req("evidence", ref("")),

	"WorkItem/v1.kind":                   req("kind", enum("SLICE", "ENABLER")),
	"WorkItem/v1.consumers":              opt("consumers", list(0, typedID("wi"))),
	"WorkItem/v1.outcomes":               req("outcomes", list(1, object(outcomeFields...))),
	"WorkItem/v1.outcomes.baseline":      req("baseline", typedID("bsl")),
	"WorkItem/v1.outcomes.obligation":    req("obligation", text),
	"WorkItem/v1.dependencies":           req("dependencies", list(0, object(dependencyFields...))),
	"WorkItem/v1.dependencies.work_item": req("work_item", typedID("wi")),
	"WorkItem/v1.dependencies.condition": req("condition", text),
	"WorkItem/v1.execution_envelope":     req("execution_envelope", typedID("xen")),
}

// alsoByHand adds to a printed object the rules between its own fields, and to a
// printed list the least length that a table leaves to elsewhere.
var alsoByHand = map[string]jsonObject{
	"QualityEvaluation/v1.results": {"minItems": 1},
	"QualityEvaluation/v1.results[]": {
		"if":   jsonObject{"properties": jsonObject{"result": jsonObject{"const": "NOT_APPLICABLE"}}},
		"then": jsonObject{"required": []string{"applicability"}, "properties": jsonObject{"applicability": toDef("text")}}},
	"PlanningGraph/v1.concerns[]": {
		"if":   jsonObject{"properties": jsonObject{"applicability": jsonObject{"const": "UNKNOWN"}}},
		"then": jsonObject{"required": []string{"responsible"}}},
	"PlanningGraph/v1.nodes[]": {
		"if": jsonObject{"anyOf": []any{jsonObject{"properties": jsonObject{"kind": jsonObject{"enum": []string{"QUESTION", "DECISION"}}}},
			jsonObject{"properties": jsonObject{"applicability": jsonObject{"const": "UNKNOWN"}}}}},
		"then": jsonObject{"required": []string{"responsible"}}},
	"WorkItem/v1": {
		"if":   jsonObject{"properties": jsonObject{"kind": jsonObject{"const": "ENABLER"}}},
		"then": jsonObject{"required": []string{"consumers", "justification"}, "properties": jsonObject{"consumers": jsonObject{"minItems": 1}}}},
}

// toDef refers to the definition name.
func toDef(name string) jsonObject {
	return jsonObject{"$ref": "#/$defs/" + strings.ReplaceAll(name, "/", "~1")}
}

// printer prints rules as schemas; name is where in a kind a rule is, and defs
// holds the definitions they refer to.
type printer struct {
	t    *testing.T
	defs jsonObject
}

func (p printer) object(name string, fields []field) jsonObject {
	required, properties := []string{}, jsonObject{}
	for _, f := range fields {
		at := strings.TrimSuffix(name, "[]") + "." + f.name
		if f.rule.is == "elsewhere" {
			if f = byHand[at]; f.name == "" {
				p.t.Errorf("%s is checked elsewhere and byHand does not state it", at)
			}
		}
		if properties[f.name] = p.rule(at, f.rule); !f.optional {
			required = append(required, f.name)
		}
	}
	s := jsonObject{"type": "object", "additionalProperties": false, "required": required, "properties": properties}
	maps.Copy(s, alsoByHand[name])
	return s
}

func (p printer) rule(name string, r rule) jsonObject {
	if r.list {
		s := jsonObject{"type": "array"}
		if r.min > 0 {
			s["minItems"] = r.min
		}
		r.list = false
		s["items"] = p.rule(name+"[]", r)
		maps.Copy(s, alsoByHand[name])
		return s
	}
	def := r.is + "_" + cmp.Or(r.prefix, "any")
	switch r.is {
	case "object":
		return p.object(name, r.fields)
	case "enum":
		return jsonObject{"enum": r.of}
	case "id":
		p.defs[def] = jsonObject{"type": "string", "pattern": strings.Replace(idRE.String(), "([a-z]+)", cmp.Or(r.prefix, "[a-z]+"), 1)}
		return toDef(def)
	case "ref", "exact":
		s := p.object("", []field{req("id", typedID(r.prefix)), req("revision", positive), req("sha256", digest)})
		s["description"] = "A file of this bundle."
		if r.is == "exact" {
			s["description"] = "A record that need not be in this bundle."
		}
		p.defs[def] = s
		return toDef(def)
	}
	return toDef(r.is)
}

// printSchema prints the published file, one definition per line: the kinds,
// then what they share.
func printSchema(t *testing.T) []byte {
	pattern := func(re fmt.Stringer) jsonObject { return jsonObject{"type": "string", "pattern": re.String()} }
	p := printer{t, jsonObject{
		"text":      jsonObject{"type": "string", "minLength": 1},
		"path":      jsonObject{"type": "string", "pattern": `^[^/\\]`},
		"count":     jsonObject{"type": "integer", "minimum": 0},
		"positive":  jsonObject{"type": "integer", "minimum": 1},
		"digest":    pattern(digestRE),
		"commit":    pattern(commitRE),
		"timestamp": pattern(timestampRE),
		"party":     jsonObject{"type": "string", "minLength": 1, "not": jsonObject{"pattern": idRE.String()}, "description": "A name outside Factory, so not shaped as a typed ID."},
		"unread":    jsonObject{"description": "Read only where another rule asks for it."},
	}}
	kinds := slices.Sorted(maps.Keys(artifactSchemas))
	if tables := slices.Sorted(maps.Keys(shapes)); !slices.Equal(kinds, tables) {
		t.Errorf("supported schemas %q, but the tables are of %q", kinds, tables)
	}
	anyOf := []any{}
	for _, kind := range kinds {
		p.defs[kind] = p.object(kind, shapes[kind])
		anyOf = append(anyOf, toDef(kind))
	}
	line := func(v any) string {
		var b strings.Builder
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		if err := e.Encode(v); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(b.String())
	}
	var defs []string
	for _, name := range slices.Sorted(maps.Keys(p.defs)) {
		defs = append(defs, "  "+line(name)+": "+line(p.defs[name]))
	}
	return []byte("{\n \"$schema\": \"https://json-schema.org/draft/2020-12/schema\",\n \"$id\": " + line(schemaID) + ",\n \"description\": " +
		line("The files a planning bundle holds, by the schema their manifest entry names: check a file against that definition. Passing is not admission. Printed from the tables of internal/bundle by its TestPublishedSchema.") +
		",\n \"anyOf\": " + line(anyOf) + ",\n \"$defs\": {\n" + strings.Join(defs, ",\n") + "\n }\n}\n")
}

// TestPublishedSchema compares the published file with the one the tables print.
// After changing a table: go test ./internal/bundle -run TestPublishedSchema -update
func TestPublishedSchema(t *testing.T) {
	want := printSchema(t)
	if *update {
		if err := os.WriteFile(schemaFile, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(schemaFile)
	if err != nil {
		t.Fatal(err)
	}
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	for i := range max(len(g), len(w)) {
		if i >= len(g) || i >= len(w) || g[i] != w[i] {
			t.Fatalf("%s differs from the tables at line %d; -update writes it", schemaFile, i+1)
		}
	}
}

// published compiles the committed file and returns whether the definition of
// kind, or the whole file for "", accepts content.
func published(t *testing.T) func(kind string, content []byte) bool {
	raw, err := os.ReadFile(schemaFile)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	c := jsonschema.NewCompiler()
	if err != nil || c.AddResource(schemaID, doc) != nil {
		t.Fatal("not a schema: ", err)
	}
	compiled := map[string]*jsonschema.Schema{"": c.MustCompile(schemaID)}
	for kind := range artifactSchemas {
		compiled[kind] = c.MustCompile(schemaID + toDef(kind)["$ref"].(string))
	}
	return func(kind string, content []byte) bool {
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
		if err != nil {
			t.Fatal(err)
		}
		return compiled[kind].Validate(v) == nil
	}
}

// TestPublishedSchemaAgrees makes every edit of every all-schemas file, of one
// Work Item as an ENABLER and of a graph with each thing that must name somebody
// responsible, and asserts that the published schema refuses exactly what the
// checker reports, except who may review and how values compare (see
// TestPublishedSchemaCannotSay). It adds to the walker's edits values that a
// looser rule would take.
func TestPublishedSchemaAgrees(t *testing.T) {
	accepts := published(t)
	more := []any{"zz", strings.Repeat("a", 40), strings.Repeat("a", 64), "2026-01-02T03:04:05Z", "2026-13-02T03:04:05Z", json.Number("0"), json.Number("1"), json.Number("1.5"),
		"PASS", "FAIL", "UNKNOWN", "NOT_APPLICABLE", "SLICE", "ENABLER"}
	for _, prefix := range []string{"wi", "bsl", "xen", "zz"} {
		more = append(more, prefix+"_"+hex32)
	}
	cannotSay := []string{"untrusted-binding", "duplicate-node", "unresolved-node", "unordered-range", "missing-question", "duplicate-option", "unresolved-option", "wrong-ratio", "duplicate-result"}
	agree := func(schema, name string, doc any) {
		edits(doc, func(path, _, edit string, _ any) {
			content, _ := json.Marshal(doc)
			c, _ := readShape(schema, content)
			c = slices.DeleteFunc(c, func(d Diagnostic) bool { return slices.Contains(cannotSay, d.Code) })
			ok := accepts(schema, content)
			if ok != (len(c) == 0) {
				t.Errorf("%s%s %s: the schema accepts it: %v, the checker reports %v", name, path, edit, ok, c)
			}
			if edit == "unedited" && !(ok && accepts("", content)) {
				t.Errorf("%s is refused unedited", name)
			}
		}, more...)
	}
	raw, err := os.ReadFile(allSchemas + "bundle.json")
	var manifest struct {
		Artifacts []struct{ Schema, Path string }
	}
	if err != nil || json.Unmarshal(raw, &manifest) != nil {
		t.Fatal("bundle.json: ", err)
	}
	seen := map[string]bool{}
	for _, a := range manifest.Artifacts {
		raw, err := os.ReadFile(allSchemas + a.Path)
		doc, ok := DecodeJSON(raw)
		if err != nil || !ok {
			t.Fatal(a.Path, err)
		}
		agree(a.Schema, a.Path, doc)
		if a.Schema == "WorkItem/v1" && !seen[a.Schema] {
			doc.(jsonObject)["kind"] = "ENABLER"
			agree(a.Schema, a.Path+" as an ENABLER", doc)
		}
		seen[a.Schema] = true
	}
	node := func(key, kind, applicability string) string {
		return `{"key": "` + key + `", "kind": "` + kind + `", "statement": "s", "applicability": "` + applicability + `", "provenance": "p", "responsible": "r"}`
	}
	graph, _ := DecodeJSON([]byte(`{"planning_record": {"id": "plr_` + hex32 + `", "revision": 1}, "phase": "INTAKE", "need": "n", "scope": "s", "edges": [], "nodes": [` +
		node("Q", "QUESTION", "APPLICABLE") + `, ` + node("D", "DECISION", "APPLICABLE") + `, ` + node("U", "CLAIM", "UNKNOWN") + `, ` + node("G", "GOAL", "APPLICABLE") +
		`], "concerns": [{"concern": "c", "applicability": "UNKNOWN", "disposition": "d", "responsible": "r"}, {"concern": "c", "applicability": "APPLICABLE", "disposition": "d", "responsible": "r"}]}`))
	agree("PlanningGraph/v1", "a graph naming who is responsible", graph)
	if len(seen) != len(artifactSchemas) {
		t.Errorf("all-schemas holds %d kinds, want %d", len(seen), len(artifactSchemas))
	}
	if accepts("", []byte("{}")) {
		t.Error("the whole file accepts an object of no kind")
	}
}

// TestPublishedSchemaCannotSay names thirteen rules that bundle inspect enforces and
// the published schema does not. They are examples, not every such rule: it accepts
// each of these files, and the checker reports the code.
func TestPublishedSchemaCannotSay(t *testing.T) {
	accepts := published(t)
	for _, d := range []struct{ rule, schema, file, old, new, code string }{
		{"a reference is to a file of the bundle", "Estimate/v1", "est.json", "", "", "unresolved-reference"},
		{"a SLICE's envelope is a file of the bundle", "WorkItem/v1", "wi.json", "", "", "unresolved-envelope"},
		{"a producer does not review its own work", "QualityEvaluation/v1", "qev.json", "fixture reviewer session", "fixture producer session", "self-review"},
		{"the trust profile names the pair", "QualityEvaluation/v1", "qev.json", "fixture reviewer session", "another session", "untrusted-binding"},
		{"a graph's node keys differ", "PlanningGraph/v1", "pgr.json", `"key": "D1"`, `"key": "G1"`, "duplicate-node"},
		{"an edge names a node of its graph", "PlanningGraph/v1", "pgr.json", `"upstream": "G1"`, `"upstream": "G2"`, "unresolved-node"},
		{"a range is in order", "Estimate/v1", "est.json", `"low": 30,`, `"low": 300,`, "unordered-range"},
		{"a package that proposes a release asks a question", "ReviewPackage/v1", "rpk.json", `, "question": {"needed": "fixture decision", "background": "fixture background", "what_happened": {"facts": "fixture facts", "evidence": ["fixture/plan.md"]}, "why_it_matters": "fixture outcome", "options": [{"option": "fixture release", "consequence": "fixture work starts", "cost": "fixture cost", "undo": "fixture undo"}, {"option": "fixture wait", "consequence": "fixture work waits", "cost": "unknown", "undo": "fixture undo"}], "recommendation": {"option": "fixture release", "reason": "fixture reason"}, "confirms": "fixture release"}`, "", "missing-question"},
		{"a question's options differ", "ReviewPackage/v1", "rpk.json", `"option": "fixture wait"`, `"option": "fixture release"`, "duplicate-option"},
		{"a recommendation names an option", "ReviewPackage/v1", "rpk.json", `"recommendation": {"option": "fixture release"`, `"recommendation": {"option": "another"`, "unresolved-option"},
		{"a ratio follows from the results", "EstimateCorrection/v1", "ecr.json", `"middle": 150`, `"middle": 151`, "wrong-ratio"},
		{"a whole number is written in plain digits", "ExecutionEnvelope/v1", "xen.json", `"attempts": 1`, `"attempts": 1.0`, "invalid-count"},
		{"no key is repeated", "ExecutionEnvelope/v1", "xen.json", `{"bounds"`, `{"scope": "a", "bounds"`, "invalid-content"},
	} {
		content, err := os.ReadFile(allSchemas + "artifacts/" + d.file)
		if err != nil {
			t.Fatal(err)
		}
		content = bytes.Replace(content, []byte(d.old), []byte(d.new), 1)
		c, w := readShape(d.schema, content)
		c.closure(nil, w.refs)
		c.graph(w)
		if !slices.ContainsFunc(c, func(got Diagnostic) bool { return got.Code == d.code }) {
			t.Errorf("%s: got %v, want %s", d.rule, c, d.code)
		}
		if !accepts(d.schema, content) {
			t.Errorf("%s: the schema refuses the file, so it can say this", d.rule)
		}
	}
}
