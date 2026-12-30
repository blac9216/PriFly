package review

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestWhatTheReviewerRan(t *testing.T) {
	const c, e, q, o = "contents/checks/0/", "evidence/0/", "contents/quality/0/", "contents/conformance/0/"
	const im3, o1, failed = `criterion "IM-03" of "implementation-quality" "v1"`, `obligation "O1"`, `check "e1" ("go test ./example") ended with `
	guard := func(g *Given) { g.Again = []string{"the guard"} }
	twice := func() list {
		again := maps.Clone(example(t)["contents"].(object)["checks"].(list)[0].(object))
		again["observed"] = "Example: 1 test failed, again."
		return append(example(t)["contents"].(object)["checks"].(list), again)
	}
	passes := object{c + "exit_code": 0, c + "expected_exit": 0, c + "covers": list{"the guard"}}
	with := func(more object) object {
		all := maps.Clone(passes)
		maps.Copy(all, more)
		return all
	}
	changes := object{"contents/verdict": "CHANGES_REQUESTED", "findings/0/proposal": "CURRENT_CORRECTION", o + "result": "FAIL"}
	asked := with(changes)
	asked[c+"exit_code"], asked[q+"evidence"] = 1, list{"e2"}
	for name, one := range map[string]struct {
		change object
		give   func(*Given)
		want   string // all that is missing, one in each line
		limit  string // what is added to the limits of the review
	}{
		"a control that fails, as it has to":  {object{}, nil, "", ""},
		"what it had to run, and that passes": {passes, guard, "", ""},
		"one check for two things":            {with(object{c + "covers": list{"the guard", "the build"}}), func(g *Given) { g.Again = []string{"the build", "the guard"} }, "", ""},
		"twice":                               {object{"contents/checks": twice()}, nil, `check "e1" is there twice`, ""},
		"not run again":                       {object{}, func(g *Given) { g.Again = []string{"the guard", "the build"} }, `the Reviewer has to run "the guard" itself` + "\n" + `the Reviewer has to run "the build" itself`, ""},
		"on another commit":                   {object{c + "commit": strings.Repeat("9", 40)}, nil, `check "e1" ran on ` + strings.Repeat("9", 40) + ", which isn't the candidate", ""},
		"a day that doesn't exist":            {object{c + "started_at": "2026-13-45T00:00:00Z"}, nil, `check "e1" has impossible times: 2026-13-45T00:00:00Z to 2027-01-01T12:00:00Z`, ""},
		"an end that doesn't exist":           {object{c + "ended_at": "2027-02-30T00:00:00Z"}, nil, `check "e1" has impossible times: 2027-01-01T11:59:00Z to 2027-02-30T00:00:00Z`, ""},
		"an end before the start":             {object{c + "ended_at": "2027-01-01T11:58:59Z"}, nil, `check "e1" has impossible times: 2027-01-01T11:59:00Z to 2027-01-01T11:58:59Z`, ""},
		"no time at all":                      {object{c + "ended_at": "2027-01-01T11:59:00Z"}, nil, "", ""},
		"nothing expected":                    {object{c + "expected": "TODO"}, nil, `what check "e1" expects gives no reason: "TODO"`, ""},
		"nothing observed":                    {object{c + "observed": "none"}, nil, `what check "e1" observed gives no reason: "none"`, ""},
		"evidence that nothing ran for":       {object{"evidence/1/basis": "EXECUTED"}, nil, `evidence "e2" was executed, and no check says what ran`, ""},
		"one that it had to run is to fail":   {object{c + "covers": list{"the guard"}}, guard, `check "e1" covers what has to pass, and expects 1`, ""},
		"one that it had to run failed": {with(object{c + "exit_code": 1}), guard,
			"only a check that failed shows that " + o1 + " is PASS\nit can't be approved: " + failed + "1, and had to with 0", failed + "1, and had to with 0"},
		"the same, and changes are requested": {asked, guard, "", failed + "1, and had to with 0"},
		"a control that didn't fail":          {object{c + "exit_code": 0}, nil, "only a check that failed shows that " + o1 + " is PASS", failed + "0, and had to with 1"},
		"a failed one beside what was read":   {object{c + "exit_code": 2, o + "evidence": list{"e1", "e2"}}, nil, "", failed + "2, and had to with 1"},
		"a failed one beside what is only told": {object{c + "exit_code": 2, "evidence/1/basis": "INFERRED", o + "evidence": list{"e1", "e2"}, "contents/workflow/0/result": "NOT_APPLICABLE", "findings/0/evidence": list{"e1"}}, nil,
			"only a check that failed shows that " + im3 + " is PASS\nonly a check that failed shows that " + o1 + " is PASS", failed + "2, and had to with 1"},
		"a failed one beside what it accepted": {object{c + "exit_code": 2, o + "accepted": list{"evd_00000000000000000000000000000001"}}, nil, "", failed + "2, and had to with 1"},
		"a failed one shows a FAIL":            {func() object { all := maps.Clone(changes); all[c+"exit_code"] = 2; return all }(), nil, "", failed + "2, and had to with 1"},
	} {
		body, g := example(t), given()
		for path, value := range one.change {
			set(body, path, value)
		}
		if one.give != nil {
			one.give(&g)
		}
		limits := []string{"Example with made-up identities."}
		if one.limit != "" {
			limits = append(limits, one.limit)
		}
		for range 2 { // the second time, the Reviewer names it itself
			if _, b, missing := complete(t, body, g); strings.Join(missing, "\n") != one.want || !slices.Equal(b.Limitations, limits) {
				t.Errorf("%s:\n%s\nand not\n%s\nlimits %q", name, strings.Join(missing, "\n"), one.want, b.Limitations)
			}
			var own list
			for _, l := range limits {
				own = append(own, l)
			}
			body["limitations"] = own
		}
	}
}
