package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// TestPlanningGraphAgrees pins the lines printed for a graph whose nodes and
// edges are each well formed and contradict each other, and that no edge is
// reported while a node states no key it could name.
func TestPlanningGraphAgrees(t *testing.T) {
	const record = `{"planning_record": {"id": "plr_11111111111111111111111111111111", "revision": 1}, "phase": "INTAKE", "need": "n", "scope": "s", "concerns": [`
	const front = record + `{"concern": "c", "applicability": "NOT_APPLICABLE", "disposition": "d"}], `
	node := func(key, kind, rest string) string {
		return `{` + key + `"kind": "` + kind + `", "statement": "s", "applicability": "APPLICABLE", "provenance": "p"` + rest + `}`
	}
	edge := func(up, down string) string {
		return `{"upstream": "` + up + `", "downstream": "` + down + `", "relation": "r"}`
	}
	graph := func(nodes, edges []string) string {
		return front + `"nodes": [` + strings.Join(nodes, ", ") + `], "edges": [` + strings.Join(edges, ", ") + `]}`
	}
	const cafe, named, unowned = `"key": "caf\u00e9", `, `, "responsible": "r"`, ".responsible: a question, a decision or an unknown names nobody responsible"
	unknown := func(key, rest string) string {
		return strings.Replace(node(`"key": "`+key+`", `, "CLAIM", rest), "APPLICABLE", "UNKNOWN", 1)
	}
	inspectContent(t, "pgr", "PlanningGraph/v1", graph([]string{
		node(cafe, "GOAL", ""), node(`"key": "Q1", `, "QUESTION", ""), node(`"key": "D1", `, "DECISION", ""), node(cafe, "RISK", ""), node(cafe, "CLAIM", ""),
		node(`"key": "D2", `, "DECISION", named), node(`"key": "Q1", `, "QUESTION", named), node(`"key": "Q2", `, "QUESTION", `, "responsible": ""`),
		unknown("U1", ""), unknown("U2", named),
	}, []string{edge(`caf\u00e9`, "Q2"), edge(`x\u00e9`, "D1"), edge("D1", "d1"), edge("Q1", "fixture goal"), edge("", "Q1")}),
		`unresolved-node .edges[1].upstream: no node of this graph has key "x\u00e9"`,
		`unresolved-node .edges[2].downstream: no node of this graph has key "d1"`,
		`unresolved-node .edges[3].downstream: no node of this graph has key "fixture goal"`,
		"empty-text .edges[4].upstream: want a non-empty string",
		"unowned .nodes[1]"+unowned, "unowned .nodes[2]"+unowned,
		`duplicate-node .nodes[3].key: node key "caf\u00e9" is already declared at $.artifacts[5].content.nodes[0].key`,
		`duplicate-node .nodes[4].key: node key "caf\u00e9" is already declared at $.artifacts[5].content.nodes[0].key`,
		`duplicate-node .nodes[6].key: node key "Q1" is already declared at $.artifacts[5].content.nodes[1].key`,
		"empty-text .nodes[7].responsible: want a non-empty string", "unowned .nodes[8]"+unowned)
	concern := func(applicability, rest string) string {
		return `{"concern": "c", "applicability": "` + applicability + `", "disposition": "ask r"` + rest + `}`
	}
	inspectContent(t, "pgr", "PlanningGraph/v1", record+strings.Join([]string{concern("UNKNOWN", named), concern("APPLICABLE", ""), concern("UNKNOWN", ""), concern("APPLICABLE", named), concern("UNKNOWN", `, "responsible": ""`)}, ", ")+
		`], "nodes": [`+node(cafe, "GOAL", "")+`], "edges": []}`,
		"unowned .concerns[2].responsible: an unknown names nobody responsible", "empty-text .concerns[4].responsible: want a non-empty string")
	inspectContent(t, "pgr", "PlanningGraph/v1", graph([]string{node("", "GOAL", ""), node(cafe, "GOAL", ""), node(cafe, "GOAL", "")}, []string{edge("a", "b")}),
		"missing-field .nodes[0].key: required field is absent",
		`duplicate-node .nodes[2].key: node key "caf\u00e9" is already declared at $.artifacts[5].content.nodes[1].key`)
	inspectContent(t, "pgr", "PlanningGraph/v1", front+`"nodes": {}, "edges": [`+edge("a", "b")+`]}`, "invalid-type .nodes: want array")
	inspectContent(t, "pgr", "PlanningGraph/v1", graph(nil, []string{edge("a", "b")}), `unresolved-node .edges[0].downstream: no node of this graph has key "b"`,
		`unresolved-node .edges[0].upstream: no node of this graph has key "a"`, "empty-list .nodes: want 1 or more items")
}

// TestEstimateRanges pins the lines printed for each range of an Estimate out of
// order at either end, and that a range in order, one of equal counts and one
// holding a value that is no count are not reported as out of order.
func TestEstimateRanges(t *testing.T) {
	span := func(low, expected, high string) string {
		return `{"low": ` + low + `, "expected": ` + expected + `, "high": ` + high + `}`
	}
	estimate := func(active, review, setup, tokens string) string {
		return `{"work_items": [{"id": "` + wiN(-1) + `", "revision": 1, "sha256": "` + wiSHA + `"}], "footprint": ["f"], "route": "r", "comparables": [], "sample_size": 0, "token_basis": "b", "method": "m",
			"drivers": ["d"], "assumptions": [], "exclusions": [], "confidence": "c", "limitations": ["l"], "active_minutes": ` + active + `, "review_minutes": ` + review + `, "setup_minutes": ` + setup + `, "tokens": ` + tokens + `}`
	}
	const want, long = ": want low <= expected <= high, got ", "123456789012345678901234567890"
	inspectContent(t, "est", "Estimate/v1", estimate(span("10", "9", "100"), span("9", "100", "20"), span("3", "2", "1"), span("0", long+"1", long+"0")),
		"unordered-range .active_minutes"+want+"10, 9 and 100", "unordered-range .review_minutes"+want+"9, 100 and 20",
		"unordered-range .setup_minutes"+want+"3, 2 and 1", "unordered-range .tokens"+want+"0, "+long+"1 and "+long+"0")
	inspectContent(t, "est", "Estimate/v1", estimate(span("9", "10", "100"), span("5", "5", "5"), span("5", `"x"`, "1"), span("9", long, long+"0")),
		`invalid-count .setup_minutes.expected: want integer >= 0, got "x"`)
	inspectContent(t, "est", "Estimate/v1", estimate(span("-1", "1", "2"), span("1", "2", "null"), span("0", "0", "0"), span("0", "0", "0")),
		"invalid-count .active_minutes.low: want integer >= 0, got -1", "invalid-count .review_minutes.high: want integer >= 0, got null")
}

// TestContentsAgreeWithManifest pins the lines printed for a Work Item and an
// evaluation that name another Project, another Initiative or a profile the
// manifest does not declare, and that nothing is compared with a declaration
// that is itself invalid.
func TestContentsAgreeWithManifest(t *testing.T) {
	const project, initiative = `"prj_4f1c2a9e0b7d4c35a6e8d0917b2c5f3a"`, `"ini_0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d"`
	otherProject, otherInitiative := `"prj_`+strings.Repeat("0", 32)+`"`, `"ini_`+strings.Repeat("0", 32)+`"`
	item := strings.Replace(slice(), `"evaluations": ["implementation-quality/v1"]`, `"evaluations": ["review-inspection-quality/v1", "plan-quality/v1", "caf\u00e9"]`, 1)
	evaluation := `{` + strings.Replace(attested, "implementation-quality/v1", "plan-quality/v1", 1) + `, "results": [{` + cited + `, "result": "PASS"}]}`
	const untrusted = `untrusted-binding $.artifacts[6].content: producer "session-a" and reviewer "session-b" are not a pair the owner-attested trust profile names`
	mismatch := func(at, field, got, want string) string {
		return "scope-mismatch $.artifacts[" + at + "].content." + field + ": Work Item names " + got + ", the manifest declares " + want
	}
	for _, c := range []struct {
		name, item string
		manifest   []string // replaced in bundle.json: old, new, old, new
		want       []string
	}{
		{"declared", strings.NewReplacer(project, otherProject, initiative, otherInitiative).Replace(item), nil, []string{
			`undeclared-profile $.artifacts[5].content.evaluations[1]: the manifest declares no profile "plan-quality/v1"`,
			`undeclared-profile $.artifacts[5].content.evaluations[2]: the manifest declares no profile "caf\u00e9"`,
			mismatch("5", "initiative", otherInitiative, initiative), mismatch("5", "project", otherProject, project),
			untrusted, `undeclared-profile $.artifacts[6].content.profile: the manifest declares no profile "plan-quality/v1"`}},
		{"invalid project, unsupported profile", item, []string{scopeField, `"scope": {"project": "p", "initiative": ` + otherInitiative + `},`,
			profilesField, `"profiles": ["implementation-quality/v1", "review-inspection-quality/v1", "caf\u00e9", "plan-quality/v1"]`}, []string{
			mismatch("0", "initiative", initiative, otherInitiative), mismatch("2", "initiative", initiative, otherInitiative), mismatch("5", "initiative", initiative, otherInitiative), untrusted,
			`unsupported-profile $.profiles[2]: profile/version "caf\u00e9" is not supported`, `invalid-id $.scope.project: want prj_<32 lowercase hex>, got "p"`}},
		{"unknown profiles, invalid initiative", item, []string{scopeField, `"scope": {"project": ` + otherProject + `, "initiative": 7},`,
			profilesField, `"profiles": ["implementation-quality/v1", 7]`}, []string{
			mismatch("0", "project", project, otherProject), mismatch("2", "project", project, otherProject), mismatch("5", "project", project, otherProject), untrusted,
			"unsupported-profile $.profiles[1]: profile/version 7 is not supported", "invalid-type $.scope.initiative: want string"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := bundleCopy(t, "valid")
			err := errors.Join(addItems(dir, c.item), addArtifacts(dir, "qev", "QualityEvaluation/v1", evaluation))
			for i := 0; i < len(c.manifest); i += 2 {
				err = errors.Join(err, replaceIn(dir, c.manifest[i], c.manifest[i+1]))
			}
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			code := run([]string{"bundle", "inspect", dir}, &stdout, &stderr)
			want := strings.Join(c.want, "\n") + fmt.Sprintf("\nresult: invalid diagnostics=%d (nothing staged or started)\n", len(c.want))
			if code != 1 || stdout.String() != want || stderr.Len() > 0 {
				t.Errorf("exit=%d stdout:\n%s\nstderr: %q; want exit 1:\n%s", code, stdout.String(), stderr.String(), want)
			}
		})
	}
}

// TestJobsAgreeWithManifest pins the lines printed for a Work Item that asks for
// jobs the manifest does not declare, one PriFly supports and two it does not
// have, and that no job is compared while the manifest's jobs are not known.
func TestJobsAgreeWithManifest(t *testing.T) {
	const asked = `"capabilities": [{"job": "reviewer.implementation/v1", "route": "r"}, {"job": "validator.target-execution/v1", "route": "r"}, {"job": "nonsense job", "route": "r"}, ` +
		`{"job": "caf\u00e9", "route": "r"}, {"route": "r"}, {"job": "", "route": "r"}, {"job": 7, "route": "r"}, 7]`
	item := strings.Replace(slice(), `"capabilities": [{"job": "implementer.implementation/v1", "route": "fixture route"}]`, asked, 1)
	const at = " $.artifacts[5].content.capabilities"
	undeclared := func(i int, job string) string {
		return fmt.Sprintf("undeclared-job%s[%d].job: the manifest declares no job %s", at, i, job)
	}
	validator, nonsense, cafe := undeclared(1, `"validator.target-execution/v1"`), undeclared(2, `"nonsense job"`), undeclared(3, `"caf\u00e9"`)
	malformed := []string{"missing-field" + at + "[4].job: required field is absent", "empty-text" + at + "[5].job: want a non-empty string",
		"invalid-type" + at + "[6].job: want string", "invalid-type" + at + "[7]: want object"}
	for _, c := range []struct {
		name, jobs string   // the manifest's jobs field
		undeclared []string // reported before the malformed capabilities
		manifest   string   // reported of the manifest after them, if anything
	}{
		{"declared", jobsField + ",", []string{validator, nonsense, cafe}, ""},
		{"unsupported", `"jobs": ["implementer.implementation/v1", "reviewer.implementation/v1", "caf\u00e9"],`, []string{validator, nonsense},
			`unsupported-job $.jobs[2]: job/version "caf\u00e9" is not supported`},
		{"not a string", `"jobs": ["implementer.implementation/v1", 7],`, nil, "unsupported-job $.jobs[1]: job/version 7 is not supported"},
		{"absent", "", nil, "missing-field $.jobs: required field is absent"},
		{"empty", `"jobs": [],`, nil, "empty-set $.jobs: bundle declares no jobs; missing content is not admissible"},
		{"mistyped", `"jobs": "implementer.implementation/v1",`, nil, "invalid-type $.jobs: want array"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := bundleCopy(t, "valid")
			if err := errors.Join(addItems(dir, item), replaceIn(dir, jobsField+",", c.jobs)); err != nil {
				t.Fatal(err)
			}
			lines := append(append([]string{}, c.undeclared...), malformed...)
			if c.manifest != "" {
				lines = append(lines, c.manifest)
			}
			var stdout, stderr bytes.Buffer
			code := run([]string{"bundle", "inspect", dir}, &stdout, &stderr)
			want := strings.Join(lines, "\n") + fmt.Sprintf("\nresult: invalid diagnostics=%d (nothing staged or started)\n", len(lines))
			if code != 1 || stdout.String() != want || stderr.Len() > 0 {
				t.Errorf("exit=%d stdout:\n%s\nstderr: %q; want exit 1:\n%s", code, stdout.String(), stderr.String(), want)
			}
		})
	}
}
