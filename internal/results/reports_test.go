package results

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/schemas/worker"
)

var formats = map[attempts.Kind]struct {
	schema  *jsonschema.Schema
	empty   any
	objects int // in the example
}{
	attempts.ContextRequest: {contextRequestSchema, ContextRequest{}, 4},
	attempts.Blocker:        {blockerSchema, Blocker{}, 5},
	attempts.ContractError:  {contractErrorSchema, ContractError{}, 1},
}

func parseReport(kind attempts.Kind, body string) (any, error) {
	return ParseReport(attempts.Message{Kind: kind, Body: json.RawMessage(body)})
}

func refusedReport(t *testing.T, kind attempts.Kind, body string) {
	t.Helper()
	if got, err := parseReport(kind, body); err != error(Malformed) || got != nil {
		t.Errorf("%s: %s\n got %+v, %v", kind, body, got, err)
	}
}

func TestReportsAreReadOnlyAsTheirOwnKind(t *testing.T) {
	for kind := range formats {
		raw := exampleOf(t, string(kind))
		for as, f := range formats {
			if as != kind {
				refusedReport(t, as, raw)
				continue
			}
			got, err := parseReport(as, raw)
			var sent, read any
			written, _ := json.Marshal(got)
			json.Unmarshal([]byte(raw), &sent)
			json.Unmarshal(written, &read)
			if err != nil || reflect.TypeOf(got) != reflect.TypeOf(f.empty) || !reflect.DeepEqual(sent, read) {
				t.Errorf("%s: read %+v, %v", kind, got, err)
			}
		}
		for _, other := range []attempts.Kind{attempts.Result, attempts.Progress} {
			if got, err := parseReport(other, raw); err != error(NotReport) || got != nil {
				t.Errorf("%s: got %+v, %v", other, got, err)
			}
		}
		if _, err := registry(t, false).Parse(promise, message(raw)); err != error(Malformed) {
			t.Errorf("%s as a result: %v", kind, err)
		}
	}
}

func TestReportMembers(t *testing.T) {
	for kind, f := range formats {
		visited := changeMembers(t, exampleOf(t, string(kind)), nil, func(_ map[string]any, body string, repeated bool) {
			refusedReport(t, kind, body)
			if !repeated && valid(f.schema, []byte(body)) { // the schema must refuse it by itself
				t.Errorf("%s\nmeets the schema", body)
			}
		})
		if visited != f.objects {
			t.Errorf("visited %d objects of %s", visited, kind)
		}
		if valid(f.schema, []byte("[]")) {
			t.Errorf("a %s that is no object meets the schema", kind)
		}
		file, err := worker.Files.ReadFile(string(kind) + ".1.json")
		if err != nil || !strings.Contains(string(file), `"$id": "urn:prifly:schema:worker_`+string(kind)+`:1"`) {
			t.Errorf("the schema of %s doesn't name itself: %v", kind, err)
		}
	}
}

func TestReportValues(t *testing.T) {
	for _, c := range []struct {
		kind     attempts.Kind
		old, new string
		ok       bool
	}{
		{attempts.ContextRequest, `"schema_version": 1`, `"schema_version": 2`, false},
		{attempts.ContextRequest, `[{"name": "req_00000000000000000000000000000001", "revision": "2"}, {"name": "example/name.go", "revision": "0123456789abcdef0123456789abcdef01234567"}]`, `[]`, true},
		{attempts.Blocker, `"schema_version": 1`, `"schema_version": 2`, false},
		{attempts.Blocker, `"AUTHORITY", "problem": "CONFLICTING"`, `"INPUT", "problem": "MISSING"`, true}, {attempts.Blocker, `"AUTHORITY", "problem": "CONFLICTING"`, `"AUTHORITY", "problem": "SOLVED"`, false}, {attempts.Blocker, `"AUTHORITY"`, `"OWNER"`, false},
		{attempts.Blocker, `["Example: read both for an order between them."]`, `[]`, true}, {attempts.Blocker, `["Example: the tests for a name that is too long."]`, `[]`, true},
		{attempts.ContractError, `"schema_version": 1`, `"schema_version": 2`, false},
		{attempts.ContractError, `"INVALID"`, `"MISSING"`, true}, {attempts.ContractError, `"INVALID"`, `"FINE"`, false},
	} {
		body := edit(t, exampleOf(t, string(c.kind)), c.old, c.new)
		if !c.ok {
			refusedReport(t, c.kind, body)
		} else if _, err := parseReport(c.kind, body); err != nil {
			t.Errorf("%s\n got %v", body, err)
		}
	}
	blocker := exampleOf(t, "blocker")
	from, to := strings.Index(blocker, `"causes": [`), strings.Index(blocker, `"tried"`)
	refusedReport(t, attempts.Blocker, blocker[:from]+`"causes": [], `+blocker[to:])
}

// TestContractErrorAlone names only the failing part, with no other job context.
func TestContractErrorAlone(t *testing.T) {
	got, err := parseReport(attempts.ContractError, `{"schema_version": 1, "part": "job_context", "problem": "MISSING"}`)
	if want := (ContractError{1, "job_context", "MISSING", ""}); err != nil || got != any(want) {
		t.Errorf("got %+v, %v", got, err)
	}
}
