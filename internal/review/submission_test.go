package review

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

type (
	object = map[string]any
	list   = []any
)

// example is the result that every test begins with.
func example(t *testing.T) (o object) {
	t.Helper()
	raw, err := os.ReadFile("../../schemas/worker/examples/reviewer.1.json")
	if err := errors.Join(err, json.Unmarshal(raw, &o)); err != nil {
		t.Fatal(err)
	}
	return o
}

// set puts value at a path of a result, such as contents/quality/0/reason, and nil takes away what is there.
func set(body any, path string, value any) {
	names := strings.Split(path, "/")
	last := len(names) - 1
	for _, n := range names[:last] {
		if all, ok := body.(list); ok {
			body = all[n[0]-'0']
		} else {
			body = body.(object)[n]
		}
	}
	if body.(object)[names[last]] = value; value == nil {
		delete(body.(object), names[last])
	}
}

// read reads a result, as Read is given it.
func read(t *testing.T, body object) (*results.Registry, results.Promise, attempts.Message) {
	t.Helper()
	const job = "a job/v1"
	r := &results.Registry{}
	raw, err := json.Marshal(body)
	if err := errors.Join(err, Register(r, job)); err != nil {
		t.Fatal(err)
	}
	return r, results.Promise{Job: job}, attempts.Message{Kind: attempts.Result, Identity: attempts.Identity{Job: job}, Body: raw}
}

func TestTheExampleIsRead(t *testing.T) {
	sent := example(t)
	s, body, err := Read(read(t, sent))
	if err != nil || s.Subject.PullRequest != 12 || s.Quality[1].Criterion.Criterion != "IM-04" || s.Probes[1].Findings[0] != "f1" || len(body.Limitations) != 1 {
		t.Errorf("%+v %+v %v", s, body, err)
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
		if _, _, err := Read(read(t, body)); err != results.Refusal(why) {
			t.Errorf("%s: %v", what, err)
		}
	}
	var walk func(string, any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case list:
			for _, x := range v {
				walk(path, x)
			}
		case object:
			objects++
			for _, name := range []string{"role", "id"} { // a claim of authority, and a local ID of its own
				v[name] = "owner"
				refused(path+" with "+name, "contents")
				delete(v, name)
			}
			for _, name := range slices.Sorted(maps.Keys(v)) {
				x := v[name]
				if !strings.HasPrefix(path, "contents/probes") || !slices.Contains([]string{"inspected", "coverage", "reason"}, name) {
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
	if objects != 13 {
		t.Errorf("visited %d objects", objects)
	}
	const q, c, p, evd = "contents/quality/0/", "contents/checks/0/", "contents/probes/0/", "evd_00000000000000000000000000000001"
	for path, bad := range map[string]any{"contents/subject/candidate": "wi_" + strings.Repeat("0", 32), "contents/subject/pull_request": 0, "contents/verdict": "PASS", "contents/platform": "", q + "result": "MET", q + "criterion": "",
		q + "evidence": list{"evd_1"}, q + "findings": list{"f1", "f1"}, q + "accepted": list{"e1"}, "contents/conformance/1/accepted": list{evd, evd}, c + "covers": list{"a", "a"}, c + "commit": strings.Repeat("a", 41), c + "ended_at": "2027-01-01T12:00:00+01:00", c + "exit_code": "0", p + "limitations": list{""},
		p + "outcome": "PASS", p + "coverage": "", "contents/prior/0/disposition": "OPEN", "contents/prior/0/finding": "f1", "contents/accepted/0/revision": 0} {
		body = example(t)
		set(body, path, bad)
		refused(path, "contents")
	}
	// The most ordinary results aren't refused: lists with nothing in them, and lists and answers that the example doesn't have.
	few, many := example(t), example(t)
	for _, name := range []string{"quality", "conformance", "workflow", "accepted", "checks", "probes", "prior"} {
		all := many["contents"].(object)[name].(list)
		few["contents"].(object)[name], many["contents"].(object)[name] = list{}, append(all, all...)
	}
	set(few, "contents/subject/pull_request", 1)
	for path, more := range map[string]any{q + "accepted": list{evd, "evd_" + strings.Repeat("f", 32)}, q + "findings": list{"f1", "f2"}, "contents/subject/base": strings.Repeat("d", 64), "contents/platform": strings.Repeat("long ", 400), c + "exit_code": -1, p + "limitations": list{"a", "b"},
		"contents/verdict": "CHANGES_REQUESTED", q + "result": "FAIL", "contents/workflow/0/result": "UNKNOWN", p + "outcome": "NOT_PROBED", "contents/prior/0/disposition": "UNRESOLVED"} {
		set(many, path, more)
	}
	for i, body := range []object{few, many} {
		if s, _, err := Read(read(t, body)); err != nil || len(s.Workflow) != 2*i {
			t.Errorf("%+v %v", s, err)
		}
	}
}
