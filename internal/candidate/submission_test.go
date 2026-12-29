package candidate

import (
	"bytes"
	"encoding/json"
	"errors"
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
	return Complete(r, results.Promise{Job: job}, attempts.Message{Kind: attempts.Result, Identity: attempts.Identity{Job: job}, Body: raw}, []string{"O1", "O2"})
}

func TestTheExampleIsComplete(t *testing.T) {
	sent := example(t)
	s, body, missing := complete(t, sent)
	if len(missing) != 0 || s.Candidate.Commit != strings.Repeat("a", 40) || len(body.Limitations) != 1 {
		t.Errorf("%+v %+v %q", s, body, missing)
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
	long, none := strings.Repeat("9", 64), []any{}
	told := func(id, basis string) any {
		return object{"id": id, "statement": "x", "basis": basis, "source": "x", "artifacts": none}
	}
	check := func(id string) any {
		v := maps.Clone(example(t)["contents"].(object)["checks"].([]any)[0].(object))
		v["evidence"] = id
		return v
	}
	outcome := func(key, status string, checks ...any) any {
		return object{"key": key, "status": status, "how": "x", "checks": append(none, checks...)}
	}
	for _, one := range []struct {
		change object
		want   string // all that is missing, one in each line
	}{
		{object{}, ""},
		{object{"evidence/0/observed_at": nil, "limitations": none, "contents/candidate/paths": []any{"a", "b", strings.Repeat("c", 2000)}, "contents/skipped": none, "contents/test_changes": none, "contents/deviations": none, d + "validation": none, d + "documentation": none, d + "related": none, "contents/checks/1/exit_code": 2}, ""},
		{object{"contents/candidate/commit": long, c + "commit": long, "contents/checks/1/commit": long, "contents/checks/1/exit_code": -2}, ""},
		{object{o + "status": "NOT_MET", o + "how": "Example: half."}, `outcome "O1" is not met: Example: half.`},
		{object{o + "status": "UNCHECKED"}, ""},
		{object{o + "key": "O9"}, "outcome \"O9\" is none of the Work Item's\nnothing is said of outcome \"O1\""},
		{object{o + "key": "O2"}, "outcome \"O2\" is there twice\nnothing is said of outcome \"O1\""},
		{object{"contents/outcomes": none}, "nothing is said of outcome \"O1\"\nnothing is said of outcome \"O2\""},
		{object{"contents/skipped": []any{object{"check": "a", "reason": "b"}, object{"check": "a", "reason": "c"}}}, ""},
		{object{o + "checks": none}, `no check shows outcome "O1"`},
		{object{o + "checks": []any{"e1", "e2"}}, ""},
		{object{o + "checks": []any{"e1", "e9"}}, `outcome "O1" names "e9", which is no check`},
		{object{o + "checks": []any{"e1", "test-log"}}, `outcome "O1" names "test-log", which is no check`},
		{object{c + "evidence": "e9", o + "checks": []any{"e9"}}, `check "e9" names no evidence that was executed`},
		{object{c + "evidence": "test-log", o + "checks": []any{"test-log"}}, `check "test-log" names no evidence that was executed`},
		{object{"evidence/0/basis": "READ"}, `check "e1" names no evidence that was executed`},
		{object{"contents/checks/1/evidence": "e1", "contents/checks/1/control": object{"how": "x", "exit_code": -1, "observed": "x"}}, `check "e1" is there twice`},
		{object{"contents/checks": none, o + "checks": none}, "nothing was run\nno check shows outcome \"O1\""},
		{object{"evidence": []any{told("e1", "EXECUTED"), told("e2", "EXECUTED"), told("e3", "SUPPLIED"), told("e4", "INFERRED"), told("e5", "ASSUMED")},
			"contents/checks":   []any{check("e1"), check("e2"), check("e3"), check("e4"), check("e5"), check("e1")},
			"contents/outcomes": []any{outcome("O1", "MET", "e1"), outcome("O7", "MET", "e2"), outcome("O3", "NOT_MET", "e1", "e9"), outcome("O4", "MET"), outcome("O5", "UNCHECKED", "e1", "e8")}},
			strings.Join([]string{`check "e3" names no evidence that was executed`, `check "e4" names no evidence that was executed`, `check "e5" names no evidence that was executed`, `check "e1" is there twice`, `outcome "O7" is none of the Work Item's`, `outcome "O3" is none of the Work Item's`, `outcome "O3" names "e9", which is no check`,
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
