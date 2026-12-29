package review

import (
	"bytes"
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
	contents, _ := json.Marshal(sent["contents"])
	d := json.NewDecoder(bytes.NewReader(contents))
	d.DisallowUnknownFields() // so that nothing which the form admits is lost
	if err := d.Decode(new(Submission)); err != nil {
		t.Error(err)
	}
	// Members of one kind get different values, so that each can be seen where it belongs.
	const c, p = "contents/checks/0/", "contents/probes/0/"
	for path, value := range map[string]any{c + "exit_code": 3, c + "expected_exit": 4, c + "commit": strings.Repeat("d", 40), p + "version": "v2", p + "probe_version": "v3", p + "accepted": list{"evd_" + strings.Repeat("3", 32)}, p + "findings": list{"f2"}, p + "limitations": list{"l"}, p + "reason": "r"} {
		set(sent, path, value)
	}
	s, body, err := Read(read(t, sent))
	if err != nil || len(body.Limitations) != 1 || len(s.Quality) != 2 || len(s.Conformance) != 2 || len(s.Probes) != 3 {
		t.Fatalf("%+v %+v %v", s, body, err)
	}
	const zeros = "0000000000000000000000000000000"
	for got, want := range map[any]string{
		s.Verdict + ", " + s.Platform: "APPROVED, Example: linux/amd64, go1.27.5",
		s.Subject:                     "{Candidate:cnd_" + zeros + "1 Commit:" + strings.Repeat("a", 40) + " Tree:" + strings.Repeat("b", 40) + " Base:" + strings.Repeat("c", 40) + " PullRequest:12}",
		&s.Quality[0]:                 "&{Criterion:{Profile:implementation-quality Version:v1 Criterion:IM-03} Obligation: Condition: Result:PASS Reason:Example: the guard is where the name is read. Support:{Evidence:[e1 e2] Accepted:[] Findings:[]}}",
		&s.Conformance[0]:             "&{Criterion:{Profile: Version: Criterion:} Obligation:O1 Condition: Result:PASS Reason:Example: an empty name is refused. Support:{Evidence:[e1] Accepted:[] Findings:[f1]}}",
		&s.Workflow[0]:                "&{Criterion:{Profile: Version: Criterion:} Obligation: Condition:only this candidate Result:PASS Reason:Example: the pull request has this commit alone. Support:{Evidence:[e2] Accepted:[] Findings:[]}}",
		s.Accepted[0]:                 "{Evidence:evd_" + zeros + "1 Revision:1 Reason:Example: the same commit, and its control fails where it has to.}",
		&s.Checks[0]:                  "&{Evidence:e1 Command:go test ./example Commit:" + strings.Repeat("d", 40) + " Expected:Example: it fails without the guard. Observed:Example: 1 test failed. StartedAt:2027-01-01T11:59:00Z EndedAt:2027-01-01T12:00:00Z ExitCode:3 ExpectedExit:4 Covers:[the guard]}",
		&s.Probes[0]:                  "&{Attack:{Profile:ai-code-traps Version:v2 Probe:AA-01 ProbeVersion:v3} Outcome:FOUND_NOTHING Coverage:Example: every new name was traced to an outcome. Reason:r Support:{Evidence:[e2] Accepted:[evd_" + strings.Repeat("3", 32) + "] Findings:[f2]} Inspected:[example/name.go] Limitations:[l]}",
		s.Prior[0]:                    "{Finding:fnd_" + zeros + "1 Revision:1 Disposition:RESOLVED Reason:Example: the case is refused now.}",
	} {
		if text := fmt.Sprintf("%+v", got); text != want {
			t.Errorf("%s\nand not %s", text, want)
		}
	}
}

// kind is what a member may hold, and what it may not.
type kind struct{ good, bad list }

func kinds() map[string]kind {
	id := func(prefix string) kind {
		return kind{list{prefix + strings.Repeat("0f", 16)}, list{"", "e1", prefix + strings.Repeat("0", 31), prefix + strings.Repeat("0", 33), prefix + strings.Repeat("F", 32), "wi_" + strings.Repeat("0", 32)}}
	}
	// some is a list of such texts, none of them twice. number makes a different one of each number.
	some := func(one kind, number string) kind {
		var all list
		for i := range 60 {
			all = append(all, fmt.Sprintf(number, i))
		}
		k := kind{list{list{}, all, one.good}, list{list{all[1], all[2], all[1]}, all[1], list{1}}}
		for _, bad := range one.bad {
			k.bad = append(k.bad, list{all[1], bad})
		}
		return k
	}
	one := func(good ...any) kind {
		k := kind{good, list{""}}
		for _, v := range strings.Fields("APPROVED CHANGES_REQUESTED PASS FAIL NOT_APPLICABLE UNKNOWN FOUND FOUND_NOTHING NOT_PROBED RESOLVED UNRESOLVED MET OPEN OTHER pass") {
			if !slices.Contains(good, any(v)) {
				k.bad = append(k.bad, v)
			}
		}
		return k
	}
	text, local := kind{list{"x", strings.Repeat("long ", 9000)}, list{""}}, kind{list{"z", "a-9"}, list{"", "evd_1", "E1", "9a"}}
	hex := func(n int) string { return strings.Repeat("a", n) }
	git := kind{list{hex(40), hex(64)}, list{"", hex(39), hex(41), hex(63), hex(65), strings.Repeat("A", 40), strings.Repeat("g", 40)}}
	at := kind{list{"2027-01-01T12:00:00Z", "2027-01-01T12:00:00.123456789Z"}, list{"", "x", "2027-01-01T12:00:00", "2027-01-01T12:00:00+01:00", "2027-01-01T12:00:00.1234567890Z"}}
	code, count := kind{list{-1 << 63, -1, 0, 1, 255, 1<<63 - 1}, list{"0"}}, kind{list{1, 709, 1<<63 - 1}, list{0, -1, "1"}}
	all := map[string]kind{"candidate": id("cnd_"), "commit": git, "tree": git, "base": git, "pull_request": count, "revision": count, "started_at": at, "ended_at": at, "exit_code": code, "expected_exit": code,
		"verdict": one("APPROVED", "CHANGES_REQUESTED"), "result": one("PASS", "FAIL", "NOT_APPLICABLE", "UNKNOWN"), "outcome": one("FOUND", "FOUND_NOTHING", "NOT_APPLICABLE", "NOT_PROBED"), "disposition": one("RESOLVED", "UNRESOLVED"),
		"evidence": some(local, "e%d"), "findings": some(local, "f%d"), "accepted": some(id("evd_"), "evd_%032x"), "contents/accepted/evidence": id("evd_"), "contents/checks/evidence": local, "finding": id("fnd_")}
	for _, name := range strings.Fields("platform profile version criterion obligation condition reason command expected observed probe probe_version coverage") {
		all[name] = text
	}
	for _, name := range strings.Fields("covers limitations inspected") {
		all[name] = some(text, "%d")
	}
	return all
}

// TestTheForm tries good and bad values in each member of the contents, at every depth, leaves out each, and adds one.
func TestTheForm(t *testing.T) {
	body, objects, known := example(t), 0, kinds()
	try := func(what string, want error) {
		if _, _, err := Read(read(t, body)); err != want {
			t.Errorf("%s: %v", what, err)
		}
	}
	var walk func(string, object)
	walk = func(path string, o object) {
		objects++
		for _, name := range []string{"role", "id"} { // a claim of authority, and a local ID of its own
			o[name] = "owner"
			try(path+" with "+name, results.WrongContents)
			delete(o, name)
		}
		for _, name := range slices.Sorted(maps.Keys(o)) {
			was, place := o[name], path+"/"+name
			k, ok := known[place]
			if !ok {
				k, ok = known[name]
			}
			if inner, is := was.(object); is {
				walk(place, inner)
				k = kind{nil, list{list{}}}
			} else if entries, is := was.(list); is && path == "contents" {
				for _, x := range entries {
					walk(place, x.(object))
				}
				k = kind{list{list{}, slices.Repeat(entries, 60)}, list{object{}, list{"x"}}}
			} else if !ok {
				t.Errorf("%s has no kind", place)
			}
			if _, is := was.(float64); is {
				for _, bad := range []string{"0.5", "1e3", "-0", "9223372036854775808"} {
					o[name] = json.Number(bad)
					try(place+" as "+bad, results.Malformed)
				}
			}
			for i, v := range append(slices.Clone(k.good), append(k.bad, true, nil)...) {
				var want error
				if o[name] = v; i >= len(k.good) {
					want = results.WrongContents
				}
				try(fmt.Sprintf("%s as %.60v", place, v), want)
			}
			delete(o, name)
			if !strings.HasPrefix(path, "contents/probes") || !slices.Contains([]string{"inspected", "coverage", "reason"}, name) {
				try(path+" without "+name, results.WrongContents)
			}
			o[name] = was
		}
	}
	walk("contents", body["contents"].(object))
	if objects != 13 {
		t.Errorf("visited %d objects", objects)
	}
}
