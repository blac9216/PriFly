package results

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/schemas/worker"
)

const (
	job    = "a job/v1"
	schema = `{"type": "object", "additionalProperties": false, "required": ["example"], "properties": {"example": {"type": "boolean"}, "n": {"type": "integer"}}}`
)

var promise = Promise{job, attempts.Subject{ID: "wi_" + hexes("c3"), Revision: 3, Digest: hexes("d4d4")}, hexes("0707")}

func hexes(s string) string { return strings.Repeat(s, 16) }

func example(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../schemas/worker/examples/result_body.1.json")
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
	if _, err := read([]byte(`{"schema_version": 1, "artifacts": [], "evidence": [], "findings": [], "usage": {}, "limitations": [], "contents": {}}`)); err != nil {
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
		NotResult: {func(m *attempts.Message) { m.Kind = attempts.Blocker }},
		WrongJob:  {func(m *attempts.Message) { m.Job = "a job/v2" }},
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

// objects calls f with each object of the example, at any depth, and with a function that
// writes the whole body as it then is.
func objects(t *testing.T, f func(o map[string]any, body func() string)) {
	var root any
	if err := json.Unmarshal([]byte(example(t)), &root); err != nil {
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

func TestMembers(t *testing.T) {
	optional := []string{"observed_at", "input_tokens", "output_tokens"}
	visited := 0
	objects(t, func(o map[string]any, body func() string) {
		visited++
		check := func(want ...Refusal) {
			t.Helper()
			refused(t, body(), want...)
			if want == nil && valid(bodySchema, []byte(body())) { // the schema must refuse it by itself
				t.Errorf("%s\nmeets the schema", body())
			}
		}
		var want []Refusal
		if _, ok := o["example"]; ok {
			want = []Refusal{WrongContents}
		}
		for _, name := range []string{"factory_id", "attempt", "run", "generation", "role", "job", "subject", "scope", "permission", "provenance", "application_sequence", "status", "other"} {
			o[name] = "x"
			check(want...)
			delete(o, name)
		}
		for _, name := range slices.Collect(maps.Keys(o)) {
			v := o[name]
			delete(o, name)
			if !slices.Contains(optional, name) {
				check(want...)
			}
			bad := []any{nil, ""}
			if list, ok := v.([]any); ok {
				bad = append(bad, []any{false})
				if len(list) > 0 {
					bad = append(bad, slices.Concat(list, list)) // no list holds an item twice
				}
			}
			for _, o[name] = range bad {
				check(want...)
			}
			o[name] = v
			raw, _ := json.Marshal(map[string]any{name: v})
			member := string(raw[1 : len(raw)-1])
			refused(t, strings.Replace(body(), member, member+","+member, 1))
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
	raw, extra := example(t), `{"id": "a1", "artifact": {"digest": "`+hexes("0707")+`", "size": 0, "media_type": "m", "location": "l", "access": "a", "requirement": "OPTIONAL", "retention": "r"}},`
	for _, e := range [][2]string{{"\"artifacts\": [\n", `"artifacts": [` + extra + strings.Replace(extra, `"size": 0`, `"size": 1`, 1)}, {`"id": "e2"`, `"id": "e1"`}, {`"id": "f1"`, `"id": "e1"`}, {`"id": "f1"`, `"id": "test-log"`}, {`"id": "e2"`, `"id": "test-log"`},
		{`["test-log"]`, `["no-log"]`}, {`["test-log"]`, `["e1"]`}, {`["test-log"]`, `["e2"]`}, {`["e1", "e2"]`, `["e1", "e3"]`}, {`["e1", "e2"]`, `["f1"]`}, {`["e1", "e2"]`, `["test-log", "e1"]`}} {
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

func TestContentsSchemas(t *testing.T) {
	m := message(example(t))
	other := new(Registry)
	if err := other.Register("another job/v1", []byte(schema), false); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*Registry{new(Registry), other} {
		if _, err := r.Parse(promise, m); err != error(NoContents) {
			t.Errorf("no schema for the job: %v", err)
		}
	}
	r := registry(t, true)
	if got, err := r.Parse(promise, m); err != nil || !got.Test {
		t.Errorf("test schema: %+v, %v", got, err)
	}
	refused(t, edit(t, string(m.Body), `{"example": true}`, `{"example": 1}`), WrongContents)
	if r.Register(job, []byte(schema), false) == nil {
		t.Error("a second schema for one job was registered")
	}
	in := func(property string) string {
		return `{"type": "object", "additionalProperties": false, "properties": {"p": ` + property + `}}`
	}
	message1, _ := worker.Files.ReadFile("message.1.json")
	for _, ok := range []string{in(schema), in(`{"type": "array", "items": {"type": "string"}}`), in(`{"enum": ["A"]}`), in(`{"const": 1}`),
		in(`{"$ref": "#/$defs/d"}, "q": {"type": "integer"}}, "$defs": {"d": {"type": "string"}`),
		strings.Replace(string(message1), `"body": true`, `"body": {"type": "string"}`, 1)} { // a file of this repository's own form
		if err := new(Registry).Register("x", []byte(ok), false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	open := `{"type": "object", "properties": {}}`
	for _, bad := range []string{"", "true", "{}", open, in("true"), in("{}"), in(open), in(`{"type": "number"}`), in(`{"type": ["string", "object"]}`), in(`{"type": "array"}`), in(`{"type": "array", "items": ` + open + `}`),
		in(`{"type": "array", "items": {"type": "string"}, "prefixItems": [true]}`), in(`{"type": "object", "additionalProperties": false, "patternProperties": {"": true}}`),
		in(`{"$ref": "#/allOf/0"}}, "allOf": [{}], "$defs": {"d": {"type": "string"}`), in(`{"$ref": "#/$defs/none"}`), in(`{"type": "string"}}, "$defs": {"d": {}`)} {
		if new(Registry).Register("x", []byte(bad), false) == nil {
			t.Errorf("%s was registered", bad)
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
	finding, attempt := read(os.ReadFile(stored+"finding.1.json")), read(os.ReadFile(stored+"worker_attempt.1.json"))
	for _, pair := range [][2]any{
		{at(body, "$defs", "id"), at(common, "$defs", "typed", "properties", "id")},
		{at(body, "properties", "findings", "items", "properties", "proposal"), at(finding, "properties", "proposal")},
		{at(body, "properties", "usage", "properties"), at(attempt, "properties", "usage", "properties")},
	} {
		if pair[0] == nil || !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("%v differs from the stored records' %v", pair[0], pair[1])
		}
	}
}
