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

// acceptedReport fails unless body is read as kind, and everything read is what was sent.
func acceptedReport(t *testing.T, kind attempts.Kind, body string) {
	t.Helper()
	got, err := parseReport(kind, body)
	var sent, read any
	written, _ := json.Marshal(got)
	json.Unmarshal([]byte(body), &sent)
	json.Unmarshal(written, &read)
	if err != nil || reflect.TypeOf(got) != reflect.TypeOf(formats[kind].empty) || !reflect.DeepEqual(sent, read) {
		t.Errorf("%s: %.2000s\n read %.2000v, %v", kind, body, got, err)
	}
}

func TestReportsAreReadOnlyAsTheirOwnKind(t *testing.T) {
	for kind := range formats {
		raw := exampleOf(t, string(kind))
		acceptedReport(t, kind, raw)
		for as := range formats {
			if as != kind {
				refusedReport(t, as, raw)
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
		if c.ok {
			acceptedReport(t, c.kind, body)
		} else {
			refusedReport(t, c.kind, body)
		}
	}
	blocker := exampleOf(t, "blocker")
	from, to := strings.Index(blocker, `"causes": [`), strings.Index(blocker, `"tried"`)
	refusedReport(t, attempts.Blocker, blocker[:from]+`"causes": [], `+blocker[to:])
}

// TestPlainReportsAreAccepted sends the least and the most a Worker may have to say: each
// sort of cause alone and all together, short and long text, and lists of none, one and many.
func TestPlainReportsAreAccepted(t *testing.T) {
	long, _ := json.Marshal(strings.Repeat("Größe:\n\t\"x\" ", 1000))
	many := `["x", "y", "z", ` + string(long) + `]`
	var sources, causes []string
	for _, revision := range []string{`"UNKNOWN"`, `"2"`, `"sha256:0a"`, string(long)} {
		source := `{"name": "x", "revision": ` + revision + `}`
		sources = append(sources, source)
		for _, sort := range []string{"INPUT", "AUTHORITY"} {
			for _, problem := range []string{"MISSING", "CONFLICTING"} {
				causes = append(causes, `{"sort": "`+sort+`", "problem": "`+problem+`", "source": `+source+`}`)
			}
		}
	}
	for _, c := range append(causes, strings.Join(causes, ", ")) {
		acceptedReport(t, attempts.Blocker, `{"schema_version": 1, "blocked": "x", "causes": [`+c+`], "tried": [], "still_valid": []}`)
	}
	acceptedReport(t, attempts.Blocker, `{"schema_version": 1, "blocked": `+string(long)+`, "causes": [`+causes[0]+`], "tried": `+many+`, "still_valid": `+many+`}`)
	for _, needed := range sources {
		for _, inspected := range []string{"", needed, strings.Join(sources, ", ")} {
			for _, text := range []string{`"x"`, string(long)} {
				acceptedReport(t, attempts.ContextRequest, `{"schema_version": 1, "question": `+text+`, "inspected": [`+inspected+`], "needed": `+needed+`, "affected": `+text+`}`)
			}
		}
	}
	for _, text := range []string{`"x"`, string(long)} {
		for _, rest := range []string{`"MISSING"`, `"MISSING", "found": ` + text, `"INVALID", "found": ` + text} {
			acceptedReport(t, attempts.ContractError, `{"schema_version": 1, "part": `+text+`, "problem": `+rest+`}`)
		}
	}
}

// TestContractErrorAlone names only the failing part, with no other job context.
func TestContractErrorAlone(t *testing.T) {
	got, err := parseReport(attempts.ContractError, `{"schema_version": 1, "part": "job_context", "problem": "MISSING"}`)
	if want := (ContractError{1, "job_context", "MISSING", ""}); err != nil || got != any(want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestASizeStatementIsReadWhole(t *testing.T) {
	raw := exampleOf(t, "size_statement")
	parse := func(kind attempts.Kind, body string) (*SizeStatement, error) {
		return ParseSize(attempts.Message{Kind: kind, Body: json.RawMessage(body)})
	}
	want := SizeStatement{"wi_00000000000000000000000000000001", 240, 9, []string{"internal/example/", "docs/example.md"}}
	if got, err := parse(attempts.Progress, raw); err != nil || got == nil || !reflect.DeepEqual(*got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, body := range []string{`{"schema_version": 1}`, `[]`, `1`, `null`, `"size_statement"`, `{"a": {"size_statement": 1}}`} {
		if got, err := parse(attempts.Progress, body); got != nil || err != nil {
			t.Errorf("%s: got %+v, %v", body, got, err)
		}
	}
	if got, err := parse(attempts.Blocker, raw); got != nil || err != nil {
		t.Errorf("a blocker: got %+v, %v", got, err)
	}
	refused := func(body string) {
		t.Helper()
		if got, err := parse(attempts.Progress, body); got != nil || err != error(Malformed) {
			t.Errorf("%s: got %+v, %v", body, got, err)
		}
	}
	visited := changeMembers(t, raw, nil, func(_ map[string]any, body string, repeated bool) {
		if strings.Contains(body, `"size_statement":`) {
			refused(body)
		}
	})
	if visited != 2 {
		t.Errorf("visited %d objects", visited)
	}
	for _, c := range [][2]string{{`240`, `240.5`}, {`240`, `1e999999999`}, {`: 9`, `: -1`}, {`wi_0`, `prj_0`}, {`"docs/example.md"`, `""`}, {`"docs/example.md"`, `"internal/example/"`}, {`"schema_version": 1`, `"schema_version": 2`}} {
		refused(edit(t, raw, c[0], c[1]))
	}
	refused(`{"schema_version": 1, "size_statement": null}`)
	refused(`{"schema_version": 1, "size_statement": {"work_item": "wi_00000000000000000000000000000001", "net_lines": 1, "files": 1, "read": []}}`)
	if got, err := parse(attempts.Progress, edit(t, raw, `240`, `-3`)); err != nil || got.NetLines != -3 { // it removes more than it adds
		t.Errorf("got %+v, %v", got, err)
	}
}
