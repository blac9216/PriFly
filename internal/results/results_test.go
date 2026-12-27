package results

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/schemas/worker"
)

func hexes(s string) string { return strings.Repeat(s, 16) }

func example(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../schemas/worker/examples/result_body.1.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// edit replaces old, which must occur once.
func edit(t *testing.T, raw, old, new string) string {
	t.Helper()
	if strings.Count(raw, old) != 1 {
		t.Fatalf("%q is not in the body once", old)
	}
	return strings.Replace(raw, old, new, 1)
}

// refused fails unless body is refused as malformed, with nothing returned.
func refused(t *testing.T, body string) {
	t.Helper()
	got, err := read([]byte(body))
	if err != error(Malformed) || !reflect.DeepEqual(got, Body{}) {
		t.Errorf("%s\n got %v", body, err)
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
		{`"example": true`, `"example": 9223372036854775807, "n": [-9223372036854775808, "0.25", null], "role": "x"`}} {
		bodies = append(bodies, edit(t, raw, e[0], e[1]))
	}
	for _, body := range bodies {
		got, err := read([]byte(body))
		if err != nil || got.SchemaVersion != 1 || len(got.Limitations) != 1 || !strings.Contains(string(got.Contents), "example") {
			t.Errorf("got %+v, %v", got, err)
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
		check := func() { // the schema must refuse it by itself, and not only the reader
			t.Helper()
			refused(t, body())
			if valid(bodySchema, []byte(body())) {
				t.Errorf("%s\nmeets the schema", body())
			}
		}
		if _, ok := o["example"]; ok {
			return // the contents' own schema decides about these
		}
		for _, name := range []string{"factory_id", "attempt", "run", "generation", "role", "job", "subject", "scope", "permission", "provenance", "application_sequence", "status", "other"} {
			o[name] = "x"
			check()
			delete(o, name)
		}
		for _, name := range slices.Collect(maps.Keys(o)) {
			v := o[name]
			delete(o, name)
			if !slices.Contains(optional, name) {
				check()
			}
			bad := []any{nil, ""}
			if list, ok := v.([]any); ok {
				bad = append(bad, []any{false})
				if len(list) > 0 {
					bad = append(bad, slices.Concat(list, list)) // no list holds an item twice
				}
			}
			for _, o[name] = range bad {
				check()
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
