package validation

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/schemas/worker"
)

type list = []any

// example is the result that every test begins with, and its contents.
func example(t *testing.T) (body, contents object) {
	raw, err := worker.Files.ReadFile("examples/validator.1.json")
	if err != nil || json.Unmarshal(raw, &body) != nil {
		t.Fatal("no example:", err)
	}
	return body, body["contents"].(object)
}

// in is an entry of a list of o.
func in(o object, name string, n int) object { return o[name].(list)[n].(object) }

func judged(t *testing.T, body object, a Asked) (Submission, results.Body, []string) {
	t.Helper()
	r := new(results.Registry)
	if err := Register(r); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	schema, stand := r.Contents("validator.target-execution/v1")
	if stand {
		t.Fatal("the schema is registered as a test's")
	}
	return Complete(r, results.Promise{Job: Job, Contents: digest(schema)}, attempts.Message{Kind: attempts.Result, Identity: attempts.Identity{Job: Job}, Body: raw}, a)
}

var names = []string{"Fresh host restore", "Restore of a backup made under load"}

// asked is what the example answers.
func asked() Asked {
	return Asked{Run: tid("vrn", 1), Versions: []Version{{tid("repo", 1), strings.Repeat("1", 40), strings.Repeat("2", 40)}},
		Targets: []store.Ref{{Kind: "validation_target", ID: tid("vt", 1), Revision: 2}}, Scenarios: map[string][]string{tid("vt", 1): names}}
}

func TestTheExampleAnswersWhatWasAsked(t *testing.T) {
	body, c := example(t)
	in(c, "scenarios", 0)["workaround"], in(c, "checks", 1)["expected_exit"], c["external_conditions"] = "w", 3, list{"x"}
	s, b, missing := judged(t, body, asked())
	if len(missing) != 0 || len(b.Findings) != 1 || len(b.Evidence) != 2 {
		t.Fatalf("%q, %+v", missing, b)
	}
	if got, want := fmt.Sprintf("%+v", s), "{Run:"+tid("vrn", 1)+" Platform:Example: linux/amd64, go1.27.5 Versions:[{Repository:"+tid("repo", 1)+" Commit:"+strings.Repeat("1", 40)+" Tree:"+strings.Repeat("2", 40)+"}] Services:[Example: a local storage stand-in, as the configuration says] Conditions:[x] Scenarios:["+
		"{Target:"+tid("vt", 1)+" Revision:2 Scenario:"+names[0]+" Result:PASSED Reason:Example: the new host showed the last saved command. Workaround:w Findings:[]} {Target:"+tid("vt", 1)+" Revision:2 Scenario:"+names[1]+" Result:FAILED Reason:Example: the restore ended with an error. Workaround: Findings:[f1]}] Checks:["+
		"{Evidence:e1 Target:"+tid("vt", 1)+" Scenario:"+names[0]+" Command:prifly work list Expected:Example: the last saved command is listed. Observed:Example: it was listed. StartedAt:2026-12-29T10:04:10Z EndedAt:2026-12-29T10:04:11Z ExitCode:0 ExpectedExit:0} "+
		"{Evidence:e2 Target:"+tid("vt", 1)+" Scenario:"+names[1]+" Command:prifly factory restore --from backup-2 Expected:Example: the restore ends without an error. Observed:error: the image has no last command StartedAt:2026-12-29T10:09:00Z EndedAt:2026-12-29T10:09:40Z ExitCode:1 ExpectedExit:3}]}"; got != want {
		t.Errorf("%s\nand not %s", got, want)
	}
}

// TestTheForm tries good and bad values in each member of the contents, at every depth, leaves out each, and adds one.
func TestTheForm(t *testing.T) {
	hex := func(c string, n int) string { return strings.Repeat(c, n) }
	id := func(prefix string) [2]list {
		return [2]list{{prefix + hex("0f", 16)}, {"", "e1", prefix + hex("0", 31), prefix + hex("0", 33), prefix + hex("F", 32), "wi_" + hex("0", 32)}}
	}
	text, local := [2]list{{"x", hex("long ", 9000)}, {"", 1}}, [2]list{{"z", "a-9"}, {"", "evd_1", "E1", "9a"}}
	texts := [2]list{{list{}, list{"x", "y"}}, {list{"x", "x"}, list{""}, list{1}, "x"}}
	git := [2]list{{hex("a", 40), hex("a", 64)}, {"", hex("a", 39), hex("a", 41), hex("a", 63), hex("a", 65), hex("A", 40), hex("g", 40)}}
	at := [2]list{{"2027-01-01T12:00:00Z", "2027-01-01T12:00:00.123456789Z"}, {"", "x", "2027-01-01T12:00:00", "2027-01-01T12:00:00+01:00", "2027-01-01T12:00:00.1234567890Z"}}
	code := [2]list{{-1 << 63, -1, 0, 255, 1<<63 - 1}, {"0", json.Number("0.5"), json.Number("1e3"), json.Number("-0"), json.Number("9223372036854775808")}}
	known := map[string][2]list{"run": id("vrn_"), "repository": id("repo_"), "target": id("vt_"), "commit": git, "tree": git, "platform": text, "services": texts, "external_conditions": texts, "scenario": text, "reason": text, "workaround": text,
		"revision": {{1, 709, 1<<63 - 1}, {0, -1, "1", json.Number("1.5"), json.Number("1e3")}}, "result": {{Pass, Fail, Block}, {"", "PASS", "SKIPPED", "passed"}}, "findings": {{list{}, list{"f1", "f2"}}, {list{"f1", "f1"}, list{"fnd_1"}, "f1"}},
		"evidence": local, "command": text, "expected": text, "observed": text, "started_at": at, "ended_at": at, "exit_code": code, "expected_exit": code}
	body, contents := example(t)
	in(contents, "scenarios", 0)["workaround"] = "a restart"
	try := func(what string, want error) {
		t.Helper()
		_, _, missing := judged(t, body, asked())
		if got := strings.Join(missing, "\n"); want == nil && strings.Contains(got, "can't be read") || want != nil && got != "the result can't be read: "+want.Error() {
			t.Errorf("%s: %.300s", what, got)
		}
	}
	objects := 0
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
			k, ok := known[name]
			if entries, is := was.(list); is && !ok {
				for _, x := range entries {
					walk(place, x.(object))
				}
				k = [2]list{{list{}}, {object{}, list{"x"}}}
			}
			for i, v := range slices.Concat(k[0], k[1], list{true, nil}) {
				var want error
				if o[name] = v; i >= len(k[0]) {
					want = results.WrongContents
				}
				if _, is := v.(json.Number); is {
					want = results.Malformed
				}
				try(fmt.Sprintf("%s as %.60v", place, v), want)
			}
			if delete(o, name); name != "workaround" {
				try(path+" without "+name, results.WrongContents)
			}
			o[name] = was
		}
	}
	if walk("contents", contents); objects != 6 {
		t.Errorf("visited %d objects", objects)
	}
}

func TestWhatWasNotAsked(t *testing.T) {
	of := " of " + tid("vt", 1)
	first, second := "scenario \""+names[0]+"\""+of, "scenario \""+names[1]+"\""+of
	one, two := strings.Repeat("1", 40), strings.Repeat("2", 40)
	more := object{"repository": tid("repo", 2), "commit": one, "tree": two}
	given := "{Repository:" + tid("repo", 1) + " Commit:" + one + " Tree:" + two + "}"
	for name, c := range map[string]struct {
		how  func(c object)
		want []string
	}{
		"another run":         {func(c object) { c["run"] = tid("vrn", 2) }, []string{"it is about " + tid("vrn", 2) + ", and was given " + tid("vrn", 1)}},
		"another commit":      {func(c object) { in(c, "versions", 0)["commit"] = two }, []string{"it ran [{Repository:" + tid("repo", 1) + " Commit:" + two + " Tree:" + two + "}], and was given [" + given + "]"}},
		"no code":             {func(c object) { c["versions"] = list{} }, []string{"it ran [], and was given [" + given + "]"}},
		"one repository more": {func(c object) { c["versions"] = list{more, in(c, "versions", 0)} }, []string{"it ran [{Repository:" + tid("repo", 2) + " Commit:" + one + " Tree:" + two + "} " + given + "], and was given [" + given + "]"}},
		"no platform":         {func(c object) { c["platform"] = "n/a" }, []string{`it doesn't say what it ran on: "n/a"`}},
		"one twice":           {func(c object) { in(c, "scenarios", 1)["scenario"] = names[0] }, []string{first + " is there twice", "nothing is said of " + second}},
		"one three times":     {func(c object) { a := c["scenarios"].(list); c["scenarios"] = append(a, a[0], a[0]) }, []string{first + " is there twice"}},
		"another letter":      {func(c object) { in(c, "scenarios", 0)["scenario"] = names[0] + "s" }, []string{`scenario "` + names[0] + `s" of ` + tid("vt", 1) + ", revision 2, was not given", "nothing is said of " + first}},
		"another target":      {func(c object) { in(c, "scenarios", 1)["target"] = tid("vt", 2) }, []string{`scenario "` + names[1] + `" of ` + tid("vt", 2) + ", revision 2, was not given", "nothing is said of " + second}},
		"another revision":    {func(c object) { in(c, "scenarios", 0)["revision"] = 1 }, []string{first + ", revision 1, was not given"}},
		"one left out":        {func(c object) { c["scenarios"] = c["scenarios"].(list)[1:] }, []string{"nothing is said of " + first}},
		"no reason":           {func(c object) { in(c, "scenarios", 1)["reason"] = " TBD." }, []string{second + `: its reason explains nothing: " TBD."`}},
		"in another order":    {func(c object) { slices.Reverse(c["scenarios"].(list)) }, nil},
	} {
		body, contents := example(t)
		c.how(contents)
		s, _, missing := judged(t, body, asked())
		if !slices.Equal(s.unasked(asked()), c.want) || !slices.Equal(missing[:len(c.want)], c.want) {
			t.Errorf("%s: %q\nand not %q", name, missing, c.want)
		}
	}
	// Two targets may have a scenario with the same name, and each has its own.
	body, c := example(t)
	a := asked()
	a.Targets, a.Scenarios[tid("vt", 2)] = append(a.Targets, store.Ref{ID: tid("vt", 2), Revision: 7}), names[:1]
	if _, _, missing := judged(t, body, a); !slices.Equal(missing, []string{"nothing is said of scenario \"" + names[0] + "\" of " + tid("vt", 2)}) {
		t.Errorf("%q", missing)
	}
	c["scenarios"] = append(c["scenarios"].(list), object{"target": tid("vt", 2), "revision": 7, "scenario": names[0], "result": Pass, "reason": "x", "findings": list{}})
	if s, _, _ := judged(t, body, a); len(s.unasked(a)) != 0 {
		t.Errorf("%q", s.unasked(a))
	}
}

// A result with many differences hears of all of them, also of those in an entry that is wrong already.
func TestAllThatWasNotAskedIsSaidAtOnce(t *testing.T) {
	body, c := example(t)
	a, one, two := asked(), strings.Repeat("1", 40), strings.Repeat("2", 40)
	a.Versions = append(a.Versions, Version{tid("repo", 2), one, two})
	a.Targets, a.Scenarios[tid("vt", 2)] = append(a.Targets, store.Ref{ID: tid("vt", 2), Revision: 7}), names
	c["versions"] = list{object{"repository": tid("repo", 2), "commit": one, "tree": two}, in(c, "versions", 0)}
	if s, _, _ := judged(t, body, a); len(s.unasked(a)) != 2 { // only the second target's: the repositories may come in any order
		t.Errorf("%q", s.unasked(a))
	}
	in(c, "versions", 0)["tree"], c["run"], c["platform"] = one, tid("vrn", 2), "n/a"
	said := func(revision int, name, reason string) object {
		return object{"target": tid("vt", 1), "revision": revision, "scenario": name, "result": Pass, "reason": reason, "findings": list{}}
	}
	lower, spaced := strings.ToLower(names[1]), " "+names[1]+" "
	c["scenarios"] = list{said(2, names[0], "TBD"), said(1, names[0], "n/a"), said(2, lower, "-"), said(2, spaced, "x")}
	s, _, _ := judged(t, body, a)
	k := func(name string, target int) string { return about{tid("vt", target), name}.String() }
	if got, want := s.unasked(a), (lacks{
		"it is about " + tid("vrn", 2) + ", and was given " + tid("vrn", 1), fmt.Sprintf("it ran %+v, and was given %+v", s.Versions, a.Versions), `it doesn't say what it ran on: "n/a"`,
		k(names[0], 1) + `: its reason explains nothing: "TBD"`, k(names[0], 1) + " is there twice", k(names[0], 1) + ", revision 1, was not given", k(names[0], 1) + `: its reason explains nothing: "n/a"`,
		k(lower, 1) + ", revision 2, was not given", k(lower, 1) + `: its reason explains nothing: "-"`, k(spaced, 1) + ", revision 2, was not given",
		"nothing is said of " + k(names[1], 1), "nothing is said of " + k(names[0], 2), "nothing is said of " + k(names[1], 2)}); !slices.Equal(got, want) {
		t.Errorf("%q\nand not %q", got, want)
	}
}
