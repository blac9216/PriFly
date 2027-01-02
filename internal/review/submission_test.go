package review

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
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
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

// registry is made once: it takes longer than reading a result.
var registry = sync.OnceValues(func() (*results.Registry, error) { r := &results.Registry{}; return r, Register(r, "a job/v1") })

// read reads a result, as Read and Complete are given it.
func read(t *testing.T, body object) (*results.Registry, results.Promise, attempts.Message) {
	t.Helper()
	const job = "a job/v1"
	r, err := registry()
	raw, err2 := json.Marshal(body)
	if err := errors.Join(err, err2); err != nil {
		t.Fatal(err)
	}
	schema, _ := r.Contents(job)
	return r, results.Promise{Job: job, Contents: fmt.Sprintf("%x", sha256.Sum256(schema))}, attempts.Message{Kind: attempts.Result, Identity: attempts.Identity{Job: job}, Body: raw}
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
	for path, value := range map[string]any{c + "exit_code": 3, c + "expected_exit": 4, c + "commit": strings.Repeat("d", 40), c + "covers": list{"the guard"}, p + "version": "v2", p + "probe_version": "v3", p + "accepted": list{"evd_" + strings.Repeat("3", 32)}, p + "findings": list{"f2"}, p + "limitations": list{"l"}, p + "reason": "r"} {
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
		"evidence": some(local, "e%d"), "findings": some(kind{list{"z", "fnd_" + strings.Repeat("0f", 16)}, list{"", "F1", "9a", "f_1", "evd_" + strings.Repeat("0", 32), "fnd_" + strings.Repeat("0", 31), "fnd_" + strings.Repeat("0", 33), "fnd_" + strings.Repeat("F", 32)}}, "f%d"), "accepted": some(id("evd_"), "evd_%032x"), "contents/accepted/evidence": id("evd_"), "contents/checks/evidence": local, "finding": id("fnd_")}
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

// given is what the example answers.
func given() Given {
	const zeros = "0000000000000000000000000000000"
	return Given{
		Subject:     Subject{"cnd_" + zeros + "1", strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), 12},
		Quality:     []Criterion{{"implementation-quality", "v1", "IM-03"}, {"implementation-quality", "v1", "IM-04"}},
		Obligations: []string{"O1", "O2"}, Conditions: []string{"only this candidate"},
		Attacks:  []Attack{{"ai-code-traps", "v1", "AA-01", "v1"}, {"ai-code-traps", "v1", "AA-06", "v1"}, {"ai-code-traps", "v1", "AA-08", "v1"}},
		Evidence: []store.Ref{{ID: "evd_" + zeros + "1", Revision: 1}, {ID: "evd_" + zeros + "2", Revision: 3}}, Prior: []store.Ref{{ID: "fnd_" + zeros + "1", Revision: 1}},
	}
}

func complete(t *testing.T, body object, g Given) (Submission, results.Body, []string) {
	t.Helper()
	r, p, m := read(t, body)
	return Complete(r, p, m, g)
}

func TestWhatIsMissing(t *testing.T) {
	const q, q2, o, w, p, verdict = "contents/quality/0/", "contents/quality/1/", "contents/conformance/0/", "contents/workflow/0/", "contents/probes/", "contents/verdict"
	const evd, fnd = "evd_0000000000000000000000000000000", "fnd_0000000000000000000000000000000"
	const im3, im4, only = `criterion "IM-03" of "implementation-quality" "v1"`, `criterion "IM-04" of "implementation-quality" "v1"`, `condition "only this candidate"`
	const aa1, aa6, aa8 = `probe "AA-01" "v1" of "ai-code-traps" "v1"`, `probe "AA-06" "v1" of "ai-code-traps" "v1"`, `probe "AA-08" "v1" of "ai-code-traps" "v1"`
	const not, changes, uncorrected = "it can't be approved: ", "CHANGES_REQUESTED", " is FAIL, and no Finding asks for its correction"
	none := list{}
	told := func(id, basis string, at any) any {
		e := object{"id": id, "statement": "x", "basis": basis, "source": "x", "artifacts": none, "observed_at": at}
		if at == nil {
			delete(e, "observed_at")
		}
		return e
	}
	judged := func(key, result, reason string, evidence, accepted, findings list) any {
		return object{"obligation": key, "result": result, "reason": reason, "evidence": evidence, "accepted": accepted, "findings": findings}
	}
	probe := func(id, outcome string, more object) any {
		all := object{"profile": "ai-code-traps", "version": "v1", "probe": id, "probe_version": "v1", "outcome": outcome, "evidence": none, "accepted": none, "findings": none, "limitations": none}
		maps.Copy(all, more)
		return all
	}
	finding := func(id, proposal string, evidence ...any) any {
		f := maps.Clone(example(t)["findings"].(list)[0].(object))
		f["id"], f["proposal"], f["evidence"] = id, proposal, evidence
		return f
	}
	stored := func(kind, id, member, value, reason string) any {
		return object{kind: id, "revision": 1, member: value, "reason": reason}
	}
	accept := func(id, reason string) any { return stored("evidence", id, "reason", reason, reason) }
	check := func(evidence string) any {
		c := maps.Clone(example(t)["contents"].(object)["checks"].(list)[0].(object))
		c["evidence"] = evidence
		return c
	}
	wrong := func(change object, give func(*Given), want string) {
		body, g := example(t), given()
		for path, value := range change {
			set(body, path, value)
		}
		if give != nil {
			give(&g)
		}
		if s, b, missing := complete(t, body, g); strings.Join(missing, "\n") != want || change[verdict] != "MAYBE" && (s.Platform == "" || len(b.Limitations) != 1) {
			t.Errorf("%v:\n%s\nand not\n%s", change, strings.Join(missing, "\n"), want)
		}
	}
	lines := func(first string, more ...string) string { return strings.Join(append([]string{first}, more...), "\n") }
	for _, one := range []struct {
		change object
		give   func(*Given)
		want   string // all that is missing, one in each line
	}{
		{object{}, nil, ""},
		{object{verdict: changes, "findings/0/proposal": "CURRENT_CORRECTION", o + "result": "FAIL"}, nil, ""},
		{object{verdict: changes, "findings/0/proposal": "PLANNING_CHANGE", o + "result": "FAIL", w + "result": "UNKNOWN", w + "evidence": none}, nil, ""},
		{object{verdict: changes, "contents/prior/0/disposition": "UNRESOLVED", p + "0/outcome": "NOT_PROBED", p + "0/reason": "Example: no time."}, nil, ""},
		{object{q + "reason": strings.Repeat("long ", 400), "contents/checks": none, q + "accepted": list{evd + "1"}, "contents/accepted/0/revision": 3, "contents/accepted/0/evidence": evd + "2", "contents/conformance/1/accepted": list{evd + "2"}, q + "evidence": none}, nil, `evidence "e1" was executed, and no check says what ran` + "\n" + im3 + ` names what it didn't accept: ["` + evd + `1"]` + "\nnothing shows that " + im3 + " is PASS"},
		{object{verdict: changes, "findings/0/proposal": "CURRENT_CORRECTION", w + "result": "FAIL"}, nil, only + uncorrected},
		// a defect that has a Finding already
		{object{verdict: changes, "contents/prior/0/disposition": "UNRESOLVED", o + "result": "FAIL", o + "findings": list{fnd + "1"}, p + "0/outcome": "FOUND", p + "0/findings": list{fnd + "1"}}, nil, ""},
		{object{verdict: changes, "findings/0/proposal": "CURRENT_CORRECTION", o + "result": "FAIL", o + "findings": list{fnd + "1"}}, nil, `obligation "O1" names what is no Finding of its own, and no open one: ["` + fnd + `1"]` + "\n" + `obligation "O1"` + uncorrected},
		{object{verdict: changes, "contents/prior/0/disposition": "UNRESOLVED", o + "result": "FAIL", o + "findings": list{fnd + "2"}}, nil, `obligation "O1" names what is no Finding of its own, and no open one: ["` + fnd + `2"]` + "\n" + `obligation "O1"` + uncorrected},
		{object{"contents/checks/0/evidence": "f1"}, nil, `a check names "f1", which is no evidence` + "\n" + `evidence "e1" was executed, and no check says what ran`},
		{object{"findings/0/severity/reason": "-"}, nil, `the severity of Finding "f1" gives no reason: "-"`},
		{object{"evidence/1/observed_at": nil}, nil, `Finding "f1" names what doesn't say when it was seen: ["e2"]`},
		// what was given
		{object{"contents/subject/pull_request": 13}, nil, "it reviewed {Candidate:cnd_00000000000000000000000000000001 Commit:" + strings.Repeat("a", 40) + " Tree:" + strings.Repeat("b", 40) + " Base:" + strings.Repeat("c", 40) + " PullRequest:13}, and was given {Candidate:cnd_00000000000000000000000000000001 Commit:" + strings.Repeat("a", 40) + " Tree:" + strings.Repeat("b", 40) + " Base:" + strings.Repeat("c", 40) + " PullRequest:12}"},
		{object{q2 + "criterion": "IM-03"}, nil, im3 + " is there twice\nnothing is said of " + im4},
		{object{"contents/prior/0/revision": 2}, nil, "Finding " + fnd + "1 of revision 2 was not given\nnothing is said of Finding " + fnd + "1 of revision 1"},
		{object{"contents/accepted/0/revision": 2}, nil, "evidence " + evd + "1 of revision 2 was not given"},
		{nil, func(g *Given) {
			g.Quality = append(g.Quality, Criterion{"x", "v1", "X-1"}, Criterion{"x", "v1", "X-2"})
			g.Obligations, g.Conditions = []string{"O2", "O3", "O4"}, []string{"a", "only this candidate", "b"}
			g.Attacks, g.Prior = append(g.Attacks, Attack{"y", "v1", "Y-1", "v3"}), append(g.Prior, store.Ref{ID: fnd + "2", Revision: 7})
		}, `obligation "O1" was not given` + "\nnothing is said of " + strings.Join([]string{`criterion "X-1" of "x" "v1"`, `criterion "X-2" of "x" "v1"`, `obligation "O3"`, `obligation "O4"`, `condition "a"`, `condition "b"`, `probe "Y-1" "v3" of "y" "v1"`, "Finding " + fnd + "2 of revision 7"}, "\nnothing is said of ")},
		// probes
		{object{p + "1/inspected": list{"n/a", "-"}}, nil, aa6 + " doesn't say what was inspected"},
		{object{p + "0/findings": list{"f1"}}, nil, aa1 + " is FOUND_NOTHING, and names 1 Findings"}, {object{p + "1/findings": none}, nil, aa6 + " is FOUND, and names 0 Findings"}, {object{p + "2/reason": nil}, nil, aa8 + ` gives no reason: ""`},
		// the verdict
		{object{"findings": list{finding("f1", "CURRENT_CORRECTION", "e1"), finding("f2", "FOLLOW_UP", "e1"), finding("f3", "PLANNING_CHANGE", "e1")}, q2 + "result": "UNKNOWN", o + "result": "FAIL", p + "1/outcome": "NOT_PROBED", p + "1/reason": "Example: no time.", p + "2/outcome": "NOT_PROBED", "contents/prior": list{stored("finding", fnd+"1", "disposition", "UNRESOLVED", "x"), stored("finding", fnd+"2", "disposition", "UNRESOLVED", "x")}}, func(g *Given) { g.Prior = append(g.Prior, store.Ref{ID: fnd + "2", Revision: 1}) },
			not + strings.Join([]string{`Finding "f1" is a CURRENT_CORRECTION`, `Finding "f3" is a PLANNING_CHANGE`, im4 + " is UNKNOWN", `obligation "O1" is FAIL`, aa6 + " is NOT_PROBED", aa8 + " is NOT_PROBED", "Finding " + fnd + "1 of revision 1 is UNRESOLVED", "Finding " + fnd + "2 of revision 1 is UNRESOLVED"}, "\n"+not)},
		{object{verdict: changes}, nil, "changes are requested, and no Finding asks for one"},
		{object{verdict: changes, w + "result": "UNKNOWN", p + "0/outcome": "NOT_PROBED", p + "0/reason": "x"}, nil, "changes are requested, and no Finding asks for one"},
		{object{verdict: changes, "evidence": list{told("e1", "EXECUTED", "2027-01-01T12:00:00Z"), told("e2", "READ", nil), told("e3", "SUPPLIED", "2027-01-01T12:00:00Z"), told("e4", "INFERRED", nil), told("e5", "ASSUMED", nil)},
			"findings":          list{finding("f1", "FOLLOW_UP", "e1"), finding("f2", "FOLLOW_UP", "e3", "e4", "e5"), finding("f3", "CURRENT_CORRECTION", "e3", "e1"), finding("f4", "PLANNING_CHANGE", "e1", "e2")},
			"contents/checks":   list{check("e1"), check("e8"), check("e2"), check("e7")},
			"contents/accepted": list{accept(evd+"1", "LGTM"), accept(evd+"2", "x"), accept(evd+"3", "-"), accept(evd+"1", "LGTM")},
			"contents/conformance": list{judged("O1", "PASS", "x", list{"e2"}, none, none), judged("O2", "PASS", "x", none, list{evd + "3"}, none), judged("O3", "FAIL", "x", list{"e4", "e2"}, none, list{"f1", "f2", "f4"}), judged("O1", "UNKNOWN", "x", none, none, none),
				judged("O4", "PASS", "x", list{"e4"}, none, none), judged("O5", "FAIL", "yes", list{"e5", "e3", "e9", "e8"}, list{evd + "2", evd + "4", evd + "6"}, list{"f1", "e1", "f2", "f9"}), judged("O6", "UNKNOWN", "x", list{"f1"}, none, list{"f8"}), judged("O7", "FAIL", "x", list{"e3"}, list{evd + "5"}, list{"f1", "f3"})},
			"contents/probes": list{probe("AA-06", "FOUND", object{"findings": list{"f1", "f2"}, "inspected": list{"-", "a"}}), probe("AA-02", "FOUND_NOTHING", object{"inspected": list{"a"}, "coverage": "all"}), probe("AA-01", "NOT_PROBED", object{"reason": "tbd"}), probe("AA-06", "NOT_APPLICABLE", object{"reason": "x"})},
			"contents/prior":  list{stored("finding", fnd+"1", "disposition", "RESOLVED", "x"), stored("finding", fnd+"2", "disposition", "UNRESOLVED", "none"), stored("finding", fnd+"1", "disposition", "UNRESOLVED", "x")}}, nil,
			strings.Join([]string{"accepting " + evd + `1 gives no reason: "LGTM"`, "accepting " + evd + `3 gives no reason: "-"`, `Finding "f2" names what doesn't say when it was seen: ["e4" "e5"]`, `Finding "f2" rests on nothing that the Reviewer ran or read`,
				`Finding "f4" names what doesn't say when it was seen: ["e2"]`, `a check names "e8", which is no evidence`, `check "e2" names evidence that is only READ`, `a check names "e7", which is no evidence`, `nothing shows that obligation "O4" is PASS`, `obligation "O5" gives no reason: "yes"`, `obligation "O5" names what is no evidence: ["e9" "e8"]`,
				`obligation "O5" names what is only assumed or supplied: ["e5" "e3"]`, `obligation "O5" names what it didn't accept: ["` + evd + `4" "` + evd + `6"]`, `obligation "O5" names what is no Finding of its own, and no open one: ["e1" "f9"]`, `obligation "O5"` + uncorrected,
				`obligation "O6" names what is no evidence: ["f1"]`, `obligation "O6" names what is no Finding of its own, and no open one: ["f8"]`, `obligation "O7" names what is only assumed or supplied: ["e3"]`, `obligation "O7" names what it didn't accept: ["` + evd + `5"]`, `nothing shows that obligation "O7" is FAIL`,
				aa1 + ` gives no reason: "tbd"`, "Finding " + fnd + `2 of revision 1 gives no reason: "none"`, "evidence " + evd + "2 of revision 1 was not given", "evidence " + evd + "3 of revision 1 was not given", "evidence " + evd + "1 of revision 1 is there twice",
				`obligation "O3" was not given`, `obligation "O1" is there twice`, `obligation "O4" was not given`, `obligation "O5" was not given`, `obligation "O6" was not given`, `obligation "O7" was not given`, `probe "AA-02" "v1" of "ai-code-traps" "v1" was not given`, aa6 + " is there twice",
				"Finding " + fnd + "2 of revision 1 was not given", "Finding " + fnd + "1 of revision 1 is there twice", "nothing is said of " + aa8}, "\n")},
	} {
		wrong(one.change, one.give, one.want)
	}
	// Each result, outcome, proposal and disposition, with everything wrong at once.
	for path, name := range map[string]string{q: im3, o: `obligation "O1"`, w: only} {
		for result, want := range map[string][]string{"PASS": {"nothing shows that " + name + " is PASS"}, "FAIL": {"nothing shows that " + name + " is FAIL", name + uncorrected, not + name + " is FAIL"}, "NOT_APPLICABLE": nil, "UNKNOWN": {not + name + " is UNKNOWN"}} {
			wrong(object{path + "result": result, path + "reason": "ok", path + "evidence": none, path + "findings": list{"f1"}}, nil, lines(name+` gives no reason: "ok"`, want...))
		}
	}
	for outcome, want := range map[string][]string{"FOUND": {aa1 + " doesn't say what was inspected"}, "FOUND_NOTHING": {aa1 + " doesn't say what was inspected", aa1 + " is FOUND_NOTHING, and names 1 Findings", "the coverage of " + aa1 + ` gives no reason: ""`},
		"NOT_APPLICABLE": {aa1 + ` gives no reason: ""`}, "NOT_PROBED": {aa1 + ` gives no reason: ""`, not + aa1 + " is NOT_PROBED"}} {
		wrong(object{p + "0/outcome": outcome, p + "0/evidence": list{"e9"}, p + "0/accepted": list{evd + "2"}, p + "0/findings": list{"f9"}, p + "0/inspected": nil, p + "0/coverage": nil}, nil,
			lines(aa1+` names what is no evidence: ["e9"]`+"\n"+aa1+` names what it didn't accept: ["`+evd+`2"]`+"\n"+aa1+` names what is no Finding of its own, and no open one: ["f9"]`, want...))
	}
	for proposal, want := range map[string][]string{"FOLLOW_UP": nil, "CURRENT_CORRECTION": {not + `Finding "f1" is a CURRENT_CORRECTION`}, "PLANNING_CHANGE": {not + `Finding "f1" is a PLANNING_CHANGE`}} {
		wrong(object{"evidence/1/basis": "INFERRED", w + "evidence": list{"e1"}, "findings/0/proposal": proposal}, nil, lines(`Finding "f1" rests on nothing that the Reviewer ran or read`, want...))
	}
	for disposition, want := range map[string][]string{"RESOLVED": nil, "UNRESOLVED": {not + "Finding " + fnd + "1 of revision 1 is UNRESOLVED"}} {
		wrong(object{"contents/prior/0/disposition": disposition, "contents/prior/0/reason": "-"}, nil, lines("Finding "+fnd+`1 of revision 1 gives no reason: "-"`, want...))
	}
	// A name counts only as it was given.
	for _, one := range [][2]string{{o + "obligation", "o1"}, {o + "obligation", " O1"}, {o + "obligation", "O1\n"}, {o + "obligation", `O"1`}, {o + "obligation", "O11"}, {q + "criterion", "im-03"}, {q + "profile", "Implementation-quality"}, {q + "version", "v1 "},
		{w + "condition", "Only this candidate"}, {p + "0/probe", "aa-01"}, {p + "0/profile", "AI-code-traps"}, {p + "0/version", "V1"}, {p + "0/probe_version", " v1"}} {
		body := example(t)
		set(body, one[0], one[1])
		if _, _, missing := complete(t, body, given()); len(missing) != 2 || !strings.Contains(missing[0], fmt.Sprintf("%q", one[1])) {
			t.Errorf("%q: %q", one, missing)
		}
	}
	wrong(object{verdict: "MAYBE"}, nil, "the result can't be read: worker message refused: contents")
	for i, change := range []func(*Subject){func(s *Subject) { s.Candidate += "1" }, func(s *Subject) { s.Commit = s.Commit[1:] + "b" }, func(s *Subject) { s.Tree = "a" + s.Tree[1:] }, func(s *Subject) { s.Base = s.Base[1:] + "d" }, func(s *Subject) { s.PullRequest = 112 }} {
		g := given()
		change(&g.Subject)
		if _, _, missing := complete(t, example(t), g); len(missing) != 1 && i != 1 || len(missing) == 0 { // of another commit, the check is named too
			t.Errorf("another subject, %d", i)
		}
	}
	for says, all := range map[bool][]string{
		false: {" ", "...", "**TBD**", "To do.", "to-do", "tbc", "FIXME", "n/a", "N.A.", "Not applicable.", "None.", "nothing", "(unknown)", "placeholder", "See above.", "as below", "\n\n", "ok\n", "OK", "okay", "Yes.", "done", "pass", "Passed", "fail", "failed", "fine", "good", "LGTM", "Looks good to me!", "is fine", "looks ok"},
		true:  {"0", "x", "It passed on both machines.", "None: only a test changes.", "Nothing else calls it.", "nab", "é", "ok, 14 tests", "looks good because it fails first", "It was read.\n\nIt was run.", "ok\n\nIt was run."},
	} {
		for _, text := range all {
			if empty.MatchString(text) == says {
				t.Errorf("%q: %t", text, !says)
			}
		}
	}
}

// TestTheLargestResult has a list that would be a thousand times as large as the result if a line for each ID repeated the name.
func TestTheLargestResult(t *testing.T) {
	var ids, undated, u list
	for i := range 3750 {
		ids = append(ids, fmt.Sprintf("z%x", i))
	}
	for i := range 250 {
		u = append(u, fmt.Sprintf("u%d", i))
		undated = append(undated, object{"id": u[i], "statement": "x", "basis": "ASSUMED", "source": "x", "artifacts": list{}})
	}
	const o, q, p, long = "contents/conformance/0/", "contents/quality/0/", "contents/probes/1/", 30_000
	name := strings.Repeat("o", long)
	for i, change := range []object{{o + "obligation": name, o + "evidence": ids}, {q + "criterion": name, q + "findings": ids}, {p + "probe": name, p + "evidence": ids}, {"evidence": undated, "findings/0/id": name, "findings/0/evidence": u}} {
		body, size, start := example(t), 0, time.Now()
		for path, value := range change {
			set(body, path, value)
		}
		raw, _ := json.Marshal(body)
		_, _, missing := complete(t, body, given())
		for _, line := range missing {
			size += len(line)
		}
		if size < long || size > 10*len(raw) || len(raw) > attempts.MaxMessageBytes || time.Since(start) > 5*time.Second {
			t.Errorf("%d: %d bytes of %d, %v", i, size, len(raw), time.Since(start))
		}
	}
}
