package results

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/schemas/worker"
)

const (
	job    = "a job/v1"
	schema = `{"type": "object", "additionalProperties": false, "required": ["example"], "properties": {"example": {"type": "boolean"}, "n": {"type": "integer"}}}`
)

var promise = Promise{job, attempts.Subject{ID: "wi_" + hexes("c3"), Revision: 3, Digest: hexes("d4d4")}, hexes("0707"), digestOf(schema)}

func digestOf(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func hexes(s string) string { return strings.Repeat(s, 16) }

func example(t *testing.T) string { t.Helper(); return exampleOf(t, "result_body") }

func exampleOf(t *testing.T, format string) string {
	t.Helper()
	raw, err := os.ReadFile("../../schemas/worker/examples/" + format + ".1.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func registry(t *testing.T, test bool) *Registry {
	t.Helper()
	r := new(Registry)
	if err := r.Register(job, []byte(schema), test); err != nil {
		t.Fatal(err)
	}
	return r
}

func message(body string) attempts.Message {
	return attempts.Message{Kind: attempts.Result, Body: json.RawMessage(body), Identity: attempts.Identity{
		Job: job, Subject: promise.Subject, Manifests: attempts.Manifests{Prompt: hexes("e5e5"), Tool: hexes("f6f6"), Output: promise.Output}}}
}

// edit replaces old, which must occur once.
func edit(t *testing.T, raw, old, new string) string {
	t.Helper()
	if strings.Count(raw, old) != 1 {
		t.Fatalf("%q is not in the body once", old)
	}
	return strings.Replace(raw, old, new, 1)
}

// refused fails unless body is refused as malformed, or for the reason given, with
// nothing returned.
func refused(t *testing.T, body string, reason ...Refusal) {
	t.Helper()
	want := append(reason, Malformed)[0]
	got, err := registry(t, false).Parse(promise, message(body))
	if err != error(want) || !reflect.DeepEqual(got, Result{}) {
		t.Errorf("%s\n got %v, want %v", body, err, want)
	}
}

func TestExampleIsAccepted(t *testing.T) {
	raw := example(t)
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := read[Body]([]byte(`{"schema_version": 1, "artifacts": [], "evidence": [], "findings": [], "usage": {}, "limitations": [], "contents": {}}`), bodySchema); err != nil {
		t.Errorf("nothing to report: %v", err)
	}
	bodies := []string{raw, compact.String()}
	for _, e := range [][2]string{{"READ", "SUPPLIED"}, {"READ", "INFERRED"}, {"READ", "ASSUMED"}, {"FOLLOW_UP", "CURRENT_CORRECTION"}, {"FOLLOW_UP", "PLANNING_CHANGE"}, {`"REQUIRED"`, `"OPTIONAL"`},
		{`1200`, `0`}, {`"input_tokens": 1200, "output_tokens": 340`, ``}, {`"observed_at": "2027-01-01T12:00:00Z", `, ``}, {`["example/name.go"]`, `[]`},
		{`"example": true`, `"example": true, "n": 9223372036854775807`}, {`"example": true`, `"example": true, "n": -9223372036854775808`}} {
		bodies = append(bodies, edit(t, raw, e[0], e[1]))
	}
	digests := map[[sha256.Size]byte]bool{}
	for _, body := range bodies {
		got, err := registry(t, false).Parse(promise, message(body))
		if err != nil || got.Digest != sha256.Sum256([]byte(body)) || got.Test {
			t.Fatalf("got %+v, %v", got, err)
		}
		digests[got.Digest] = true
		// Everything read is what was sent: writing it again gives the same value.
		var sent, read map[string]any
		written, _ := json.Marshal(got.Body)
		if err := errors.Join(json.Unmarshal([]byte(body), &sent), json.Unmarshal(written, &read)); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"input_tokens", "output_tokens", "wall_seconds"} { // UNKNOWN when left out
			usage := sent["usage"].(map[string]any)
			usage[name] = usage[name]
		}
		for _, e := range sent["evidence"].([]any) {
			if e := e.(map[string]any); e["observed_at"] == nil {
				e["observed_at"] = ""
			}
		}
		if !reflect.DeepEqual(sent, read) {
			t.Errorf("sent %v\nread %v", sent, read)
		}
	}
	if len(digests) != len(bodies) {
		t.Error("two bodies have one digest")
	}
}

func TestPromiseIsCompared(t *testing.T) {
	for want, changes := range map[Refusal][]func(*attempts.Message){
		NotResult: {func(m *attempts.Message) { m.Kind = attempts.Progress }, func(m *attempts.Message) { m.Kind = attempts.ContextRequest },
			func(m *attempts.Message) { m.Kind = attempts.Blocker }, func(m *attempts.Message) { m.Kind = attempts.ContractError }},
		WrongJob: {func(m *attempts.Message) { m.Job = "a job/v2" }},
		WrongSubject: {func(m *attempts.Message) { m.Subject.ID = "wi_" + hexes("c4") }, func(m *attempts.Message) { m.Subject.Revision++ },
			func(m *attempts.Message) { m.Subject.Digest = hexes("d4d5") }},
		WrongOutput: {func(m *attempts.Message) { m.Manifests.Output = hexes("0708") }},
	} {
		for _, change := range changes {
			m := message(example(t))
			change(&m)
			if got, err := registry(t, false).Parse(promise, m); err != error(want) || !reflect.DeepEqual(got, Result{}) {
				t.Errorf("got %v, want %v", err, want)
			}
		}
	}
}

// objects calls f with each object of raw, at any depth, and with a function that
// writes the whole body as it then is.
func objects(t *testing.T, raw string, f func(o map[string]any, body func() string)) {
	var root any
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		t.Fatal(err)
	}
	body := func() string { raw, _ := json.Marshal(root); return string(raw) }
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			f(v, body)
			for _, x := range v {
				walk(x)
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(root)
}

// changeMembers makes every change to a member of raw that must be refused, in each object
// at any depth, and calls refused with the object, the body, and whether a member is
// repeated in it. It returns the number of objects.
func changeMembers(t *testing.T, raw string, optional []string, refused func(o map[string]any, body string, repeated bool)) (visited int) {
	objects(t, raw, func(o map[string]any, body func() string) {
		visited++
		for _, name := range []string{"factory_id", "attempt", "run", "generation", "role", "job", "subject", "scope", "permission", "provenance", "application_sequence", "status", "dispatch", "other"} {
			o[name] = "x"
			refused(o, body(), false)
			delete(o, name)
		}
		for _, name := range slices.Collect(maps.Keys(o)) {
			v := o[name]
			delete(o, name)
			if !slices.Contains(optional, name) {
				refused(o, body(), false)
			}
			bad := []any{nil, ""}
			if list, ok := v.([]any); ok {
				bad = append(bad, []any{false})
				if len(list) > 0 {
					bad = append(bad, slices.Concat(list, list)) // no list holds an item twice
				}
			}
			for _, o[name] = range bad {
				refused(o, body(), false)
			}
			o[name] = v
			raw, _ := json.Marshal(map[string]any{name: v})
			member := string(raw[1 : len(raw)-1])
			refused(o, strings.Replace(body(), member, member+","+member, 1), true)
		}
	})
	return visited
}

func TestMembers(t *testing.T) {
	visited := changeMembers(t, example(t), []string{"observed_at", "input_tokens", "output_tokens"}, func(o map[string]any, body string, repeated bool) {
		if _, ok := o["example"]; (ok || strings.Contains(body, `"contents":{`+"}")) && !repeated {
			refused(t, body, WrongContents)
			return
		}
		refused(t, body)
		if !repeated && valid(bodySchema, []byte(body)) { // the schema must refuse it by itself
			t.Errorf("%s\nmeets the schema", body)
		}
	})
	if visited != 10 {
		t.Errorf("visited %d objects of the example", visited)
	}
}

func TestMalformedValues(t *testing.T) {
	raw := example(t)
	for _, e := range [][2]string{{`"schema_version": 1`, `"schema_version": 2`}, {`"id": "f1"`, `"id": "fnd_` + hexes("01") + `"`}, {`"id": "f1"`, `"id": "1f"`},
		{`"id": "test-log"`, `"id": "Test"`}, {`"id": "e2"`, `"id": "e_2"`}, {`"FOLLOW_UP"`, `"RESOLVED"`}, {`"READ"`, `"PROVEN"`}, {`["e1", "e2"]`, `[]`},
		{`[{"id": "req_00000000000000000000000000000001", "revision": 2}]`, `[]`}, {`"revision": 2`, `"revision": 0`}, {`"req_0`, `"req-0`},
		{`"size": 2048`, `"size": -1`}, {`1200`, `-1`}, {`1200`, `1200.0`}, {`1200`, `null`}, {`1200`, `"UNKNOWN"`},
		{`{"example": true}`, `{"example": true, "n": 1e999999999}`}, {`true`, `-0`}, {`1200`, `-0`}, {`true`, `1.0`}, {`true`, `1e0`}, {`true`, `9223372036854775808`}, {`{"example": true}`, `{"example": [{"a": 1, "\u0061": 1}]}`},
		{`{"example": true}`, `{"a": 1, "b": 1, "a": 1}`}, {`{"example": true}`, `{"example": true}, "limitations": []`}} { // repeats that are not next to each other
		refused(t, edit(t, raw, e[0], e[1]))
	}
	for _, body := range []string{"", "null", "[]", raw + "{}"} {
		refused(t, body)
	}
}

func TestLocalIDs(t *testing.T) {
	raw := example(t)
	for next, item := range map[string]string{ // two more items before the next member, which break no reference
		"evidence": `{"id": "ID", "artifact": {"digest": "` + hexes("0707") + `", "size": 0, "media_type": "m", "location": "l", "access": "a", "requirement": "OPTIONAL", "retention": "r"}}`,
		"findings": `{"id": "ID", "statement": "s", "basis": "READ", "source": "s", "artifacts": []}`,
		"usage":    `{"id": "ID", "proposal": "FOLLOW_UP", "claim": "c", "violated": [{"id": "req_` + hexes("02") + `", "revision": 1}], "scenario": "s", "evidence": ["e2"], "severity": {"assessment": "a", "reason": "r"}, "impact": "i", "affected": ["a"]}`,
	} {
		end := "\n ],\n \"" + next
		body := edit(t, raw, end, ","+item+","+strings.Replace(item, "ID", "last", 1)+end)
		for _, id := range []string{"test-log", "e1", "e2", "f1"} {
			refused(t, strings.Replace(body, `"ID"`, `"`+id+`"`, 1), BadLocalID)
		}
		if _, err := registry(t, false).Parse(promise, message(strings.Replace(body, `"ID"`, `"new"`, 1))); err != nil {
			t.Errorf("a new ID before %s: %v", next, err)
		}
	}
	for _, e := range [][2]string{{`["test-log"]`, `["no-log"]`}, {`["test-log"]`, `["e1"]`}, {`["test-log"]`, `["e2"]`}, {`["e1", "e2"]`, `["e1", "e3"]`}, {`["e1", "e2"]`, `["f1"]`}, {`["e1", "e2"]`, `["test-log", "e1"]`}} {
		refused(t, edit(t, raw, e[0], e[1]), BadLocalID)
	}
}

func TestUnobservedUsageIsUnknown(t *testing.T) {
	raw := example(t)
	for usage, want := range map[string][3]int64{`{}`: {-1, -1, -1}, `{"output_tokens": 0}`: {-1, 0, -1}, `{"wall_seconds": 5, "input_tokens": 7}`: {7, -1, 5}} {
		got, err := registry(t, false).Parse(promise, message(edit(t, raw, `{"input_tokens": 1200, "output_tokens": 340}`, usage)))
		if err != nil {
			t.Fatal(err)
		}
		for i, n := range []*int64{got.Usage.InputTokens, got.Usage.OutputTokens, got.Usage.WallSeconds} {
			if (n == nil) != (want[i] == -1) || n != nil && *n != want[i] {
				t.Errorf("%s: count %d is wrong", usage, i)
			}
		}
	}
}

func TestJobsAreSeparate(t *testing.T) {
	r, second := new(Registry), strings.ReplaceAll(schema, "example", "other")
	add := func(job, schema string, test bool) bool { return r.Register(job, []byte(schema), test) == nil }
	if !add(job, schema, true) || !add("job 2", second, false) {
		t.Fatal("a job was refused")
	}
	theirs := []byte(second)
	if err := r.Register("job 4", theirs, false); err != nil {
		t.Fatal(err)
	}
	clear(theirs)
	if kept, _ := r.Contents("job 4"); string(kept) != second {
		t.Error("the caller can change a registered schema")
	}
	if add(job, second, false) || add("job 2", schema, true) || add("job 3", `{}`, true) || add("job 3", `{"$ref": "#/$defs/none"}`, true) {
		t.Error("a second schema for a job, or a bad one, was registered")
	}
	p := promise
	p.Contents = digestOf(second)
	if got, err := r.Parse(p, message(example(t))); err != OtherContents || err.Error() != "worker message refused: contents_schema" || !reflect.DeepEqual(got, Result{}) {
		t.Errorf("another schema than the promised one: %v", err)
	}
	for c, want := range map[[2]string]error{{job, "example"}: nil, {job, "other"}: WrongContents, {"job 2", "other"}: nil, {"job 2", "example"}: WrongContents, {"job 3", "example"}: NoContents} {
		p, m := promise, message(edit(t, example(t), `{"example"`, `{"`+c[1]+`"`))
		p.Job, m.Job = c[0], c[0]
		of, test := r.Contents(c[0])
		if p.Contents = digestOf(string(of)); test != (c[0] == job) || (of == nil) != (want == NoContents) {
			t.Errorf("%s: its schema is %s, test %v", c, of, test)
		}
		if got, err := r.Parse(p, m); err != want || got.Test != (want == nil && c[0] == job) {
			t.Errorf("%s: test %v, %v", c, got.Test, err)
		}
	}
}

func TestContentsSchemas(t *testing.T) {
	in := func(property string) string {
		return `{"type": "object", "additionalProperties": false, "properties": {"p": ` + property + `}}`
	}
	message1, _ := worker.Files.ReadFile("message.1.json")
	for _, ok := range []string{in(schema), in(`{"type": "array", "items": {"type": "string"}}`), in(`{"enum": ["A"]}`), in(`{"const": null}`), in(`{"type": "null"}`),
		in(`{"$ref": "#/$defs/sha256"}, "q": {"$ref": "#/$defs/a-B"}}, "$defs": {"sha256": {"type": "string"}, "a-B": {"type": "integer"}`),
		strings.Replace(string(message1), `"body": true`, `"body": {"type": "string"}`, 1)} { // a file of this repository's own form
		if err := new(Registry).Register("x", []byte(ok), false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	open := `{"type": "object", "properties": {}}`
	// The first three are not refused for their form.
	for i, bad := range []string{"", in(`{"$ref": "#/$defs/none"}`), in(`{"type": "string"}}, "allOf": [{"$ref": "../../schemas/worker/message.1.json"}], "$defs": {`),
		"true", "{}", open, in("true"), in("{}"), in(open), in(`{"type": "number"}`), in(`{"type": ["string", "object"]}`), in(`{"type": "array"}`), in(`{"type": "array", "items": ` + open + `}`),
		in(`{"type": "array", "items": {"type": "string"}, "prefixItems": [true]}`), in(`{"type": "object", "additionalProperties": false, "patternProperties": {"": true}}`),
		in(`{"$ref": "#/allOf/0"}}, "allOf": [{}], "$defs": {"d": {"type": "string"}`), in(`{"type": "string"}}, "$defs": {"d": {}`),
		in(`{"$ref": "#/$defs/d%2FallOf%2F0"}}, "$defs": {"d": {"type": "string", "allOf": [{}]}`), in(`{"$ref": "#/$defs/d/allOf/0"}}, "$defs": {"d": {"type": "string", "allOf": [{}]}`),
		in(`{"const": 1}}, "$schema": "http://json-schema.org/draft-04/schema#", "$defs": {`),
		in(`{"$id": "urn:x", "$schema": "http://json-schema.org/draft-07/schema#", "type": "string", "$ref": "#/allOf/0", "allOf": [{}]}`)} {
		if err := new(Registry).Register("x", []byte(bad), false); err == nil || strings.Contains(err.Error(), "closed form") != (i > 2) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// TestSharedDefinitions holds what the body schema repeats to the stored records' own.
func TestSharedDefinitions(t *testing.T) {
	read := func(raw []byte, err error) map[string]any {
		var doc map[string]any
		if err != nil || json.Unmarshal(raw, &doc) != nil {
			t.Fatal("no schema", err)
		}
		return doc
	}
	at := func(v any, path ...string) any {
		for _, name := range path {
			v = v.(map[string]any)[name]
		}
		return v
	}
	stored := "../store/schemas/"
	body, common := read(worker.Files.ReadFile("result_body.1.json")), read(os.ReadFile(stored+"common.1.json"))
	for _, name := range []string{"text", "revision", "digest", "timestamp", "artifact_ref"} {
		if got, want := at(body, "$defs", name), at(common, "$defs", name); got == nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s is %v, but the stored records have %v", name, got, want)
		}
	}
	implementer, reviewer := read(worker.Files.ReadFile("implementer.1.json")), read(worker.Files.ReadFile("reviewer.1.json"))
	request, blocker := read(worker.Files.ReadFile("context_request.1.json")), read(worker.Files.ReadFile("blocker.1.json"))
	if s := at(request, "$defs", "source"); s == nil || !reflect.DeepEqual(s, at(blocker, "$defs", "source")) {
		t.Error("the two reports define a source differently")
	}
	for _, report := range []map[string]any{request, blocker, read(worker.Files.ReadFile("contract_error.1.json")), implementer, reviewer} {
		if !reflect.DeepEqual(at(report, "$defs", "text"), at(common, "$defs", "text")) {
			t.Errorf("%v defines text differently", report["$id"])
		}
	}
	finding, attempt := read(os.ReadFile(stored+"finding.1.json")), read(os.ReadFile(stored+"worker_attempt.1.json"))
	for _, pair := range [][2]any{
		{at(implementer, "$defs", "timestamp"), at(common, "$defs", "timestamp")}, {at(implementer, "$defs", "git_object"), at(common, "$defs", "git_object")},
		{at(implementer, "$defs", "local"), at(body, "$defs", "local")}, {at(reviewer, "$defs", "local"), at(body, "$defs", "local")}, {at(reviewer, "$defs", "revision"), at(common, "$defs", "revision")},
		{at(reviewer, "$defs", "timestamp"), at(common, "$defs", "timestamp")}, {at(reviewer, "$defs", "git_object"), at(common, "$defs", "git_object")},
		{at(body, "$defs", "id"), at(common, "$defs", "typed", "properties", "id")},
		{at(body, "properties", "findings", "items", "properties", "proposal"), at(finding, "properties", "proposal")},
		{at(body, "properties", "usage", "properties"), at(attempt, "properties", "usage", "properties")},
	} {
		if pair[0] == nil || !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("%v differs from the stored records' %v", pair[0], pair[1])
		}
	}
}

// Whoever repairs a result is told where its form is wrong, and nobody is told so of one that Parse takes.
func TestWrongNamesThePlace(t *testing.T) {
	raw, r := example(t), registry(t, false)
	for _, c := range [][3]string{
		{"", "", ""},
		{`"input_tokens": 1200`, `"input_tokens": "1200"`, "input_tokens"},
		{`"input_tokens": 1200`, `"input_tokens": -1`, "at '/usage/input_tokens': "},
		{`"input_tokens": 1200`, `"input_tokens": 1, "input_tokens": 1`, "repeats a member's name"},
		{`"input_tokens": 1200`, `"input_tokens": 1200, "surely": 1`, "'surely'"},
		{`"example": true`, `"example": 1`, "at '/contents/example': "},
		{`["e1", "e2"]`, `["e1", "e9"]`, "local ID"},
		{`"input_tokens": 1200, "output_tokens": 340`, `"input_tokens": -1, "output_tokens": -2`, "/usage/input_tokens': "},
		{`"input_tokens": 1200, "output_tokens": 340`, `"input_tokens": -1, "output_tokens": -2`, "/usage/output_tokens': "},
	} {
		body := raw
		if c[0] != "" {
			body = edit(t, raw, c[0], c[1])
		}
		got := r.Wrong(message(body))
		if _, err := r.Parse(promise, message(body)); (err == nil) != (got == "") || !strings.Contains(got, c[2]) {
			t.Errorf("%s: %q, but Parse says %v", c[1], got, err)
		}
	}
	twice := message(`{"schema_version": 1, "artifacts": [], "evidence": [], "findings": [], "usage": {}, "limitations": [], "contents": {}}`)
	if got := (&Registry{}).Wrong(twice); got != "" {
		t.Errorf("a job without a contents schema: %q", got)
	}
	if got := r.Wrong(twice); !strings.Contains(got, "/contents") {
		t.Errorf("contents: %q", got)
	}
	for _, first := range []string{"", "x"} { // one of them is cut inside a letter
		long := edit(t, raw, `"input_tokens": 1200`, `"`+first+strings.Repeat("ü", detail)+`": 1`)
		if got := r.Wrong(message(long)); len(got) > detail || len(got) < detail-1 || !utf8.ValidString(got) {
			t.Errorf("%d bytes: %q", len(got), got)
		}
	}
}
