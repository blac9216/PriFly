package candidate

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
)

type object = map[string]any

// example is the result that every test begins with.
func example(t *testing.T) (o object) {
	t.Helper()
	raw, err := os.ReadFile("../../schemas/worker/examples/implementer.1.json")
	if err := errors.Join(err, json.Unmarshal(raw, &o)); err != nil {
		t.Fatal(err)
	}
	return o
}

// set puts value at a path of a result, such as contents/checks/0/commit, and nil takes away what is there.
func set(body any, path string, value any) {
	names := strings.Split(path, "/")
	last := len(names) - 1
	for _, n := range names[:last] {
		if list, ok := body.([]any); ok {
			body = list[n[0]-'0']
		} else {
			body = body.(object)[n]
		}
	}
	if body.(object)[names[last]] = value; value == nil {
		delete(body.(object), names[last])
	}
}

// complete judges a result for a Work Item with the outcomes O1 and O2.
func complete(t *testing.T, body object) (Submission, results.Body, []string) {
	t.Helper()
	const job = "a job/v1"
	r := &results.Registry{}
	raw, err := json.Marshal(body)
	if err := errors.Join(err, Register(r, job)); err != nil {
		t.Fatal(err)
	}
	schema, _ := r.Contents(job)
	return Complete(r, results.Promise{Job: job, Contents: fmt.Sprintf("%x", sha256.Sum256(schema))}, attempts.Message{Kind: attempts.Result, Identity: attempts.Identity{Job: job}, Body: raw}, []string{"O1", "O2"})
}

func TestTheExampleIsComplete(t *testing.T) {
	sent := example(t)
	s, body, missing := complete(t, sent)
	if len(missing) != 0 || s.Candidate.Commit != strings.Repeat("a", 40) || len(body.Limitations) != 1 {
		t.Errorf("%+v %+v %q", s, body, missing)
	}
	read := results.Result{Body: body}
	if whole, not := Lacks(read, []string{"O1", "O2"}), Lacks(read, []string{"O1", "O2", "O3"}); len(whole) != 0 || len(not) != 1 {
		t.Errorf("%q %q", whole, not)
	}
	contents, _ := json.Marshal(sent["contents"])
	d := json.NewDecoder(bytes.NewReader(contents))
	d.DisallowUnknownFields() // so that nothing which the form admits is lost
	if err := d.Decode(new(Submission)); err != nil {
		t.Error(err)
	}
}

// TestTheFormIsClosed leaves out each member of the contents, and adds one, at every depth.
func TestTheFormIsClosed(t *testing.T) {
	body, objects := example(t), 0
	refused := func(what, why string) {
		if _, _, missing := complete(t, body); !slices.Equal(missing, []string{"the result can't be read: worker message refused: " + why}) {
			t.Errorf("%s: %q", what, missing)
		}
	}
	var walk func(string, any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				walk(path, x)
			}
		case object:
			objects++
			for _, name := range []string{"role", "id"} { // a claim of authority, and a local ID of its own
				v[name] = "reviewer"
				refused(path+" with "+name, "contents")
				delete(v, name)
			}
			for _, name := range slices.Sorted(maps.Keys(v)) {
				x := v[name]
				if name != "control" {
					delete(v, name)
					refused(path+" without "+name, "contents")
					v[name] = x
				}
				if _, ok := x.(float64); ok {
					for _, bad := range []string{"0.5", "1e3", "-0", "9223372036854775808"} {
						v[name] = json.Number(bad)
						refused(path+" with "+bad, "malformed")
					}
					v[name] = x
				}
				walk(path+"/"+name, x)
			}
		}
	}
	walk("contents", body["contents"])
	if objects != 9 {
		t.Errorf("visited %d objects", objects)
	}
	const c, o = "contents/checks/0/", "contents/outcomes/0/"
	for path, bad := range map[string]any{o + "key": "", o + "status": "DONE", o + "checks": []any{"e1", "e1"}, c + "evidence": "evd_1", c + "commit": strings.Repeat("a", 41), c + "ended_at": "2027-01-01T12:00:00+01:00", c + "exit_code": "0",
		"contents/candidate/paths": []any{"a", "a"}, "contents/deviations": []any{""}, "contents/skipped": []any{object{"check": "a", "reason": "b"}, object{"check": "a", "reason": "b"}}} {
		body = example(t)
		set(body, path, bad)
		refused(path, "contents")
	}
}

func TestWhatIsMissing(t *testing.T) {
	const c, o, d = "contents/checks/0/", "contents/outcomes/0/", "contents/draft/"
	old, long, none := strings.Repeat("9", 40), strings.Repeat("9", 64), []any{}
	told := func(id, basis string) any {
		return object{"id": id, "statement": "x", "basis": basis, "source": "x", "artifacts": none}
	}
	check := func(id string) any {
		v := maps.Clone(example(t)["contents"].(object)["checks"].([]any)[0].(object))
		v["evidence"] = id
		return v
	}
	outcome := func(key, status, how string, checks ...any) any {
		return object{"key": key, "status": status, "how": how, "checks": append(none, checks...)}
	}
	for _, one := range []struct {
		change object
		want   string // all that is missing, one in each line
	}{
		{object{}, ""},
		{object{"evidence/0/observed_at": nil, "limitations": none, "contents/candidate/paths": []any{"a", "b", strings.Repeat("c", 2000)}, c + "control/observed": "Example: ok, 1 fault.", d + "risk": strings.Repeat("long ", 400), "contents/skipped": none, "contents/test_changes": none, "contents/deviations": none, d + "validation": none, d + "documentation": none, d + "related": none}, ""},
		{object{"contents/candidate/commit": long, c + "commit": long, "contents/checks/1/commit": long}, ""},
		{object{o + "status": "NOT_MET", o + "how": "Example: half."}, `outcome "O1" is not met: Example: half.`},
		{object{o + "status": "UNCHECKED"}, ""},
		{object{o + "key": "O9"}, "outcome \"O9\" is none of the Work Item's\nnothing is said of outcome \"O1\""},
		{object{o + "key": "O2"}, "outcome \"O2\" is there twice\nnothing is said of outcome \"O1\""},
		{object{"contents/outcomes": none}, "nothing is said of outcome \"O1\"\nnothing is said of outcome \"O2\""},
		{object{"contents/skipped": []any{object{"check": "a", "reason": "b"}, object{"check": "a", "reason": "c"}}}, ""},
		{object{o + "checks": none}, `no check shows outcome "O1"`},
		{object{o + "checks": []any{"e2"}}, `no check shows outcome "O1": check "e2" was never seen to fail`},
		{object{o + "checks": []any{"e1", "e2"}}, ""}, {object{o + "checks": []any{"e2", "e1"}}, ""},
		{object{o + "checks": []any{"e1", "e9"}}, `outcome "O1" names "e9", which is no check`},
		{object{o + "checks": []any{"e1", "test-log"}}, `outcome "O1" names "test-log", which is no check`},
		{object{c + "evidence": "e9", o + "checks": []any{"e9"}}, `check "e9" names no evidence that was executed`},
		{object{c + "evidence": "test-log", o + "checks": []any{"test-log"}}, `check "test-log" names no evidence that was executed`},
		{object{"evidence/0/basis": "READ"}, `check "e1" names no evidence that was executed`},
		{object{"contents/checks/1/evidence": "e1", "contents/checks/1/control": object{"how": "x", "exit_code": -1, "observed": "x"}}, `check "e1" is there twice`},
		{object{c + "exit_code": 1}, `outcome "O1" names check "e1", which ended with 1`},
		{object{c + "exit_code": 1, o + "checks": []any{"e1", "e2"}}, "outcome \"O1\" names check \"e1\", which ended with 1\nno check shows outcome \"O1\": check \"e2\" was never seen to fail"},
		{object{o + "checks": []any{"e1", "e2"}, "contents/checks/1/exit_code": -2}, `outcome "O1" names check "e2", which ended with -2`},
		{object{"contents/outcomes/1/checks": []any{"e2"}, "contents/checks/1/exit_code": 2}, `outcome "O2" names check "e2", which ended with 2`},
		{object{"contents/checks/1/exit_code": 2}, ""},
		{object{c + "control": nil, o + "checks": []any{"e1", "e2"}}, `no check shows outcome "O1": check "e1" was never seen to fail: check "e2" was never seen to fail`},
		{object{c + "control/exit_code": 0}, `no check shows outcome "O1": check "e1" did not fail where it had to`},
		{object{c + "control/observed": " Example:  ok, 1 test.\n"}, `no check shows outcome "O1": check "e1" says the same when it fails`},
		{object{c + "commit": strings.Repeat("a", 39) + "b"}, `check "e1" ran on ` + strings.Repeat("a", 39) + `b, which is not the commit that is handed in`},
		{object{c + "commit": "b" + strings.Repeat("a", 39)}, `check "e1" ran on b` + strings.Repeat("a", 39) + `, which is not the commit that is handed in`},
		{object{"contents/checks": none, o + "status": "UNCHECKED", o + "checks": none, d + "risk": "none"}, "nothing was run\nthe draft's risk says nothing: \"none\""},
		{object{c + "started_at": "2027-01-01T12:00:00.1Z"}, `check "e1" has impossible times: 2027-01-01T12:00:00.1Z to 2027-01-01T12:00:00Z`},
		{object{c + "started_at": "2027-01-01T12:00:00Z"}, ""},
		{object{c + "started_at": "2026-02-31T00:00:00Z"}, `check "e1" has impossible times: 2026-02-31T00:00:00Z to 2027-01-01T12:00:00Z`},
		{object{c + "started_at": "0001-01-01T00:00:00Z", c + "ended_at": "2027-02-31T00:00:00Z"}, `check "e1" has impossible times: 0001-01-01T00:00:00Z to 2027-02-31T00:00:00Z`},
		{object{"contents/platform": "TODO", d + "risk": "TODO", "contents/skipped": []any{object{"check": "a", "reason": "b"}, object{"check": "c", "reason": "TODO"}},
			"contents/checks": []any{check("e1"), object{"evidence": "e2", "command": "TODO", "commit": old, "started_at": "2027-01-02T00:00:00Z", "ended_at": "2027-01-01T00:00:00Z", "exit_code": 4,
				"expected": "TODO", "observed": "TODO", "control": object{"how": "TODO", "exit_code": 1, "observed": "TODO"}}},
			"contents/outcomes": []any{outcome("O1", "MET", "x", "e1"), outcome("O2", "UNCHECKED", "TODO", "e1", "e2"), outcome("O3", "NOT_MET", "TBD", "e2")}}, strings.Join([]string{
			`check "e2" ran on ` + old + `, which is not the commit that is handed in`, `check "e2" has impossible times: 2027-01-02T00:00:00Z to 2027-01-01T00:00:00Z`,
			`the command of check "e2" says nothing: "TODO"`, `what is expected of check "e2" says nothing: "TODO"`, `what was observed of check "e2" says nothing: "TODO"`,
			`where check "e2" had to fail says nothing: "TODO"`, `what was observed where check "e2" had to fail says nothing: "TODO"`,
			`outcome "O2" says nothing: "TODO"`, `outcome "O2" names check "e2", which ended with 4`, `outcome "O3" is none of the Work Item's`, `outcome "O3" says nothing: "TBD"`,
			`outcome "O3" names check "e2", which ended with 4`, `outcome "O3" is not met: TBD`, `why "c" was skipped says nothing: "TODO"`, `the platform says nothing: "TODO"`, `the draft's risk says nothing: "TODO"`}, "\n")},
		{object{"evidence": []any{told("e1", "EXECUTED"), told("e2", "EXECUTED"), told("e3", "SUPPLIED"), told("e4", "INFERRED"), told("e5", "ASSUMED")},
			"contents/checks":   []any{check("e1"), check("e2"), check("e1"), check("e3"), check("e4"), check("e5"), check("e1")},
			"contents/outcomes": []any{outcome("O1", "MET", "x", "e1"), outcome("O7", "MET", "x", "e2"), outcome("O3", "NOT_MET", "x", "e1", "e9"), outcome("O4", "MET", "x"), outcome("O5", "UNCHECKED", "x", "e1", "e8")}},
			strings.Join([]string{`check "e1" is there twice`, `check "e3" names no evidence that was executed`, `check "e4" names no evidence that was executed`, `check "e5" names no evidence that was executed`, `outcome "O7" is none of the Work Item's`, `outcome "O3" is none of the Work Item's`, `outcome "O3" names "e9", which is no check`,
				`outcome "O3" is not met: x`, `outcome "O4" is none of the Work Item's`, `no check shows outcome "O4"`, `outcome "O5" is none of the Work Item's`, `outcome "O5" names "e8", which is no check`, `nothing is said of outcome "O2"`}, "\n")},
	} {
		body := example(t)
		for path, value := range one.change {
			set(body, path, value)
		}
		if s, _, missing := complete(t, body); strings.Join(missing, "\n") != one.want || s.Platform == "" {
			t.Errorf("%v:\n%s", one.change, strings.Join(missing, "\n"))
		}
	}
}

func TestAnAnswerThatSaysNothing(t *testing.T) {
	const c, d = "contents/checks/0/", "contents/draft/"
	for path, what := range map[string]string{
		"contents/outcomes/0/how": `outcome "O1"`, "contents/skipped/0/reason": `why "Example: the test on two machines" was skipped`, "contents/platform": "the platform",
		c + "command": `the command of check "e1"`, c + "expected": `what is expected of check "e1"`, c + "observed": `what was observed of check "e1"`,
		c + "control/how": `where check "e1" had to fail`, c + "control/observed": `what was observed where check "e1" had to fail`,
		d + "title": "the draft's title", d + "problem": "the draft's problem", d + "change": "the draft's change", d + "risk": "the draft's risk", d + "rollback": "the draft's rollback",
	} {
		body := example(t)
		set(body, path, "TODO")
		if _, _, missing := complete(t, body); !slices.Equal(missing, []string{what + ` says nothing: "TODO"`}) {
			t.Errorf("%s: %q", path, missing)
		}
	}
	for says, all := range map[bool][]string{
		false: {" ", "...", "**TBD**", "To do.", "to-do", "tbc", "FIXME", "n/a", "N.A.", "NA", "Not applicable.", "None.", "nothing", "(unknown)", "placeholder", "See above.", "as below"},
		true:  {"0", "ok", "x", "None: only a test changes.", "no output", "Nothing else calls it.", "nab", "é"},
	} {
		for _, text := range all {
			if empty.MatchString(text) == says {
				t.Errorf("%q: %t", text, !says)
			}
		}
	}
}

func TestLimits(t *testing.T) {
	var s Submission
	err := json.Unmarshal([]byte(`{"outcomes": [{"key": "O1", "status": "UNCHECKED", "how": "a"}, {"key": "O2", "status": "MET"}, {"key": "O3", "status": "UNCHECKED", "how": "c"}],
		"checks": [{"evidence": "e1", "command": "x", "exit_code": 1}, {"evidence": "e2"}, {"evidence": "e3", "command": "z", "exit_code": -3}], "deviations": ["d", "e"]}`), &s)
	want := []string{"one", "two", "O1 was not shown: a", "O3 was not shown: c", "e1 ended with 1, and no outcome names it: x", "e3 ended with -3, and no outcome names it: z", "Different from the Work Item: d", "Different from the Work Item: e"}
	if got := s.limits([]string{"one", "two", "one"}); err != nil || !slices.Equal(got, want) || (Submission{}).limits(nil) == nil {
		t.Errorf("%q %v", got, err)
	}
}
