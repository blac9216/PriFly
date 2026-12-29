package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// pastResult is a result of a prediction of 100 lines read against the code, which
// took lines, with rest before its closing brace.
func pastResult(item string, lines int, rest string) string {
	return fmt.Sprintf(`{"work_item": "%s", "source": "s", "basis": "READ", "predicted_lines": 100, "lines_added": %d, "lines_removed": 0, "files": 1,
		"pull_requests": 1, "attempts": 4, "ended_at": "2026-01-02T03:04:05Z", "size": "FINAL"%s}`, item, lines, rest)
}

// correction lists results and states read as the ratios of the basis READ.
func correction(read string, results ...string) string {
	const none = `{"results_used": 0, "middle": 0, "high": 0, "total": 0}`
	return `{"method": "estimate-correction/v1", "predictor": "EXTERNAL_PLANNER", "results": [` + strings.Join(results, ", ") + `],
		"ratios": {"TRIAL": ` + none + `, "READ": ` + read + `, "ASSUMED": ` + none + `}, "limitations": ["l"]}`
}

// noResultsFile is an EstimateCorrection of no results, and noResults how a package
// names it once addArtifacts has declared it alone.
var noResultsFile = correction(`{"results_used": 0, "middle": 0, "high": 0, "total": 0}`)
var noResults = byCorrection(0, noResultsFile)

func byCorrection(n int, ecr string) string {
	return fmt.Sprintf(`"correction": {"id": "ecr_%032x", "revision": 1, "sha256": "%x"}`, n, sha256.Sum256([]byte(ecr)))
}

// TestEstimateCorrectionContent pins the lines printed for ratios the results do not
// give, for a result listed twice or too large, and for one that cannot be read,
// after which no ratio is compared.
func TestEstimateCorrectionContent(t *testing.T) {
	const wrong = `{"results_used": 4, "middle": 1, "high": 301, "total": 201}`
	a, b, c := pastResult("a", 100, ""), pastResult("b", 200, ""), pastResult("c", 300, "")
	inspectContent(t, "ecr", "EstimateCorrection/v1", correction(wrong, a, b, c, pastResult("d", 900, `, "left_out": "r"`)),
		"wrong-ratio .ratios.READ.high: the results give 300, got 301", "wrong-ratio .ratios.READ.middle: the results give 200, got 1", "wrong-ratio .ratios.READ.results_used: the results give 3, got 4",
		"wrong-ratio .ratios.READ.total: the results give 200, got 201")
	inspectContent(t, "ecr", "EstimateCorrection/v1", correction(wrong, pastResult(`caf\u00e9`, 1000001, ""), b, strings.Replace(pastResult(`caf\u00e9`, 1000000, `, "active_minutes": 1000001`), `"files": 1`, `"files": 1000001`, 1)),
		"too-large .results[0].lines_added: want at most 1000000, got 1000001", "too-large .results[2].active_minutes: want at most 1000000, got 1000001", "too-large .results[2].files: want at most 1000000, got 1000001",
		`duplicate-result .results[2].work_item: a result of "caf\u00e9" is already listed at results[0]`)
	inspectContent(t, "ecr", "EstimateCorrection/v1", correction(wrong, strings.Replace(a, "01-02", "02-30", 1), b, c),
		`invalid-timestamp .results[0].ended_at: no such day: "2026-02-30T03:04:05Z"`)
	inspectContent(t, "ecr", "EstimateCorrection/v1", correction(strings.Replace(wrong, "4", `"caf\u00e9"`, 1), strings.Replace(a, `"READ"`, `"GUESS"`, 1), b, c, pastResult("", 1, ""), pastResult("", 1, "")),
		`invalid-count .ratios.READ.results_used: want integer >= 0, got "caf\u00e9"`, "invalid-value .results[0].basis: want one of TRIAL, READ, ASSUMED, got \"GUESS\"",
		"empty-text .results[3].work_item: want a non-empty string", "empty-text .results[4].work_item: want a non-empty string")
	inspectContent(t, "ecr", "EstimateCorrection/v1", strings.NewReplacer("correction/v1", "correction/v2", "EXTERNAL_PLANNER", "ESTIMATOR").Replace(correction(`{"results_used": 0, "middle": 0, "high": 0, "total": 0}`)),
		`invalid-value .method: want one of estimate-correction/v1, got "estimate-correction/v2"`, `invalid-value .predictor: want one of EXTERNAL_PLANNER, got "ESTIMATOR"`)
	// Of 21 results, the one that ended first is not used, whatever its name.
	many := []string{strings.Replace(pastResult("z", 900, ""), "01-02", "01-01", 1)}
	for i := range 20 {
		many = append(many, pastResult(fmt.Sprint(i), 100, ""))
	}
	inspectContent(t, "ecr", "EstimateCorrection/v1", correction(`{"results_used": 20, "middle": 100, "high": 100, "total": 101}`, many...), "wrong-ratio .ratios.READ.total: the results give 100, got 101")
	// One result that cannot be read, for one reason at a time.
	for _, bad := range [][3]string{{`"READ"`, `"GUESS"`, `invalid-value .results[0].basis: want one of TRIAL, READ, ASSUMED, got "GUESS"`},
		{`"FINAL"`, `"DONE"`, `invalid-value .results[0].size: want one of FINAL, AT_LEAST, got "DONE"`}, {`"FINAL"`, `"FINAL", "left_out": ""`, "empty-text .results[0].left_out: want a non-empty string"},
		{`"a"`, `""`, "empty-text .results[0].work_item: want a non-empty string"}, {"2026-01-02T03:04:05Z", "soon", `invalid-timestamp .results[0].ended_at: want a UTC time such as 2026-01-02T03:04:05Z, got "soon"`},
		{`_added": 100`, `_added": -1`, "invalid-count .results[0].lines_added: want integer >= 0, got -1"}} {
		inspectContent(t, "ecr", "EstimateCorrection/v1", correction(wrong, strings.Replace(a, bad[0], bad[1], 1), b, c), bad[2])
	}
}

// TestCorrectedSizes pins what is printed for Work Items whose sizes are held to a
// limit of 400 lines with earlier results that were read taking twice their
// prediction, and those that were assumed three times: which basis counts, what is
// over once corrected, and when an item may be marked to be divided.
func TestCorrectedSizes(t *testing.T) {
	const enabler, code, draft = "wi_95dbf730a48380c035df32a112c222ba", `"code": [{"path": "p", "commit": "5555555555555555555555555555555555555555"}]`,
		`, "draft": {"sha256": "` + wiSHA + `", "commit": "5555555555555555555555555555555555555555", "lines_added": 1, "lines_removed": 0, "files": 1`
	const planned, rule = `"planned": ["` + enabler + `"]`, `, "split_rule": "r"`
	double, triple := []string{}, []string{}
	for _, item := range []string{"a", "b", "c"} {
		double = append(double, pastResult(item, 200, ""))
		triple = append(triple, strings.Replace(pastResult("caf\\u00e9"+item, 300, ""), "READ", "ASSUMED", 1))
	}
	// What is not known is left out, and is no 0.
	triple[0] = strings.Replace(strings.Replace(triple[0], `"files": 1,`, "", 1), `"attempts": 4, `, "", 1)
	triple[1] = strings.Replace(triple[1], `"pull_requests": 1, `, "", 1)
	// Effort: a result of two pull requests, and an unfinished one that counts for its size alone.
	double[0] = strings.Replace(double[0], `"pull_requests": 1, "attempts": 4`, `"pull_requests": 2, "attempts": 8`, 1)
	double[1] = strings.Replace(strings.Replace(double[1], `"attempts": 4`, `"attempts": 99`, 1), "FINAL", "AT_LEAST", 1)
	double[2] = pastResult("c", 260, "")
	ratios := func(middle, high, total int) string {
		return fmt.Sprintf(`{"results_used": 3, "middle": %d, "high": %d, "total": %d}`, middle, high, total)
	}
	ecr := strings.Replace(correction(ratios(200, 260, 220), append(double, triple...)...), `"ASSUMED": {"results_used": 0, "middle": 0, "high": 0, "total": 0}`, `"ASSUMED": `+ratios(300, 300, 300), 1)
	// One basis whose results took half their prediction, and one whose took all of it.
	small := []string{}
	for _, item := range []string{"a", "b", "c"} {
		small = append(small, pastResult(item, 50, ""), strings.Replace(pastResult("all "+item, 100, ""), "READ", "ASSUMED", 1))
	}
	less := strings.Replace(correction(ratios(50, 50, 50), small...), `"ASSUMED": {"results_used": 0, "middle": 0, "high": 0, "total": 0}`, `"ASSUMED": `+ratios(100, 100, 100), 1)
	const limit = `"change_size_limit": {"net_lines": 400, "files": 15}, `
	named, other := byCorrection(0, ecr), byCorrection(1, less)
	held, ruled := []string{limit + named}, []string{limit + named + rule}
	at := func(lines int) string { return strings.Replace(limit, "400", fmt.Sprint(lines), 1) }
	upTo := func(lines int) string {
		return fmt.Sprintf(`oversized-work-item $.artifacts[0].content.predicted_size.net_lines.high: Work Item "%s" predicts up to %d net lines, over the change size limit of 400`, wiN(-1), lines)
	}
	size := func(expected, high int, basis, rest string) string {
		return fmt.Sprintf(`"predicted_size": {"net_lines": {"low": 0, "expected": %d, "high": %d}, "files": {"low": 0, "expected": 0, "high": 1}, "basis": {%s}%s}, `, expected, high, basis, rest)
	}
	mark := func(waits string, prs int) string {
		return fmt.Sprintf(`"to_divide": {"waits_for": ["%s"], "pull_requests": %d}, `, waits, prs)
	}
	const read, trial = `"rests_on": "READ", `, `"rests_on": "TRIAL", `
	over := func(lines int, basis string) string {
		return fmt.Sprintf(`oversized-work-item $.artifacts[0].content.predicted_size.net_lines.expected: Work Item "%s" is expected to take %d net lines once corrected by earlier results that were %s, over the change size limit of 400`, wiN(-1), lines, basis)
	}
	const marked, pkg, bare = `$.artifacts[0].content.to_divide`, `$.artifacts[5].content.correction: `, "no forecast: "
	unsupported := func(id string) string {
		return `unsupported-mark ` + marked + `.waits_for[0]: the size of Work Item "` + wiN(-1) + `" does not rest on code that "` + id + `" will create`
	}
	needless := `needless-mark ` + marked + `: Work Item "` + wiN(-1) + `" is within the change size limit, so there is nothing to divide`
	for _, c := range []struct {
		name, item string
		packages   []string // what each says of a correction
		gives      [4]int   // once corrected: its lines, their high end, its pull requests in hundredths, at most
		want       []string
	}{
		{"read, at the limit once corrected", size(200, 400, read+code, ""), held, [4]int{400, 520, 133, 2}, nil},
		{"read, over once corrected", size(201, 400, read+code, ""), held, [4]int{402, 523, 200, 2}, []string{over(402, "READ")}},
		{"an exception", size(201, 400, read+code, `, "exception": "e"`), held, [4]int{402, 523, 200, 2}, []string{`notice: size-exception $.artifacts[0].content.predicted_size.exception: Work Item "` + wiN(-1) + `" names itself an exception to the change size limit: "e"`}},
		{"a trial, of which there are too few results", size(400, 400, trial+code+draft+"}", ""), held, [4]int{400, 400, 100, 1}, []string{"notice: provisional-sizes " + pkg + "too few earlier results have the basis of these sizes, so they stay as their authors state them: 1"}},
		{"a trial that lacks something is read", size(201, 400, trial+code+draft+`, "lacks": "l"}`, ""), held, [4]int{402, 523, 200, 2}, []string{over(402, "READ")}},
		{"a trial that names no draft is read", size(201, 400, trial+code, ""), held, [4]int{402, 523, 200, 2}, []string{over(402, "READ")}},
		{"too small to correct, with too few results", size(49, 400, trial+code+draft+"}", ""), held, [4]int{49, 400, 100, 1}, nil},
		{"no claim is assumed", size(134, 400, code, ""), held, [4]int{402, 402, 200, 2}, []string{over(402, "ASSUMED")}},
		{"an exception too large to forecast", size(1, 1000001, read+code, `, "exception": "e"`), held, [4]int{0, 0, 100, 1}, []string{"too-large $.artifacts[0].content.predicted_size.net_lines.high: want at most 1000000 to forecast it, got 1000001",
			`notice: size-exception $.artifacts[0].content.predicted_size.exception: Work Item "` + wiN(-1) + `" names itself an exception to the change size limit: "e"`}},
		{"a claim of assumed, with code named", size(134, 400, `"rests_on": "ASSUMED", `+code, ""), held, [4]int{402, 402, 200, 2}, []string{over(402, "ASSUMED")}},
		{"a ratio below one changes nothing", size(500, 500, read+code, ""), []string{limit + other}, [4]int{250, 500, 100, 1}, []string{upTo(500)}},
		{"over by the author's upper end alone", size(100, 500, read+code, ""), held, [4]int{200, 500, 100, 1}, []string{upTo(500)}},
		{"nor does a ratio of one", size(500, 500, code, ""), []string{limit + other}, [4]int{500, 500, 200, 2}, []string{upTo(500)}},
		{"a size too large to correct", size(1000001, 1000001, read+code, ""), held, [4]int{0, 0, 100, 1}, []string{upTo(1000001), "too-large $.artifacts[0].content.predicted_size.net_lines.high: want at most 1000000 to forecast it, got 1000001"}},
		{"the largest limit", size(500001, 1000000, read+code, ""), []string{at(1000000) + named}, [4]int{1000002, 1300003, 200, 2}, []string{strings.Replace(over(1000002, "READ"), "of 400", "of 1000000", 1)}},
		{"a limit too large", size(600000, 1000000, read+code, ""), []string{at(1000001) + named}, [4]int{}, []string{"too-large $.artifacts[5].content.change_size_limit.net_lines: want at most 1000000, got 1000001"}},
		{"the lowest limit, which comes second", size(201, 400, read+code, ""), []string{at(500) + named, limit + named}, [4]int{402, 523, 200, 2}, []string{over(402, "READ")}},
		{"code still to be written is assumed", size(134, 400, trial+code+draft+"}, "+planned, ""), held, [4]int{402, 402, 200, 2}, []string{over(402, "ASSUMED")}},
		{"marked", mark(enabler, 2) + size(134, 400, planned, ""), ruled, [4]int{402, 402, 200, 2}, nil},
		{"marked, over by its author's figure", mark(enabler, 1) + size(50, 401, planned, ""), ruled, [4]int{150, 401, 100, 1}, nil},
		{"marked within the limit", mark(enabler, 1) + size(133, 400, planned, ""), ruled, [4]int{399, 400, 100, 1}, []string{needless}},
		{"marked, one package states no rule", mark(enabler, 2) + size(134, 400, planned, ""), []string{limit + named + rule, limit + named}, [4]int{402, 402, 200, 2},
			[]string{`missing-split-rule ` + marked + `: Work Item "` + wiN(-1) + `" is to be divided and the package states no split_rule`}},
		{"marked, another number of pull requests", mark(enabler, 3) + size(134, 400, planned, ""), ruled, [4]int{402, 402, 200, 2},
			[]string{`wrong-forecast ` + marked + `.pull_requests: Work Item "` + wiN(-1) + `" is expected to take 2 pull requests, got 3`}},
		{"marked, far more pull requests", mark(enabler, 5000000) + size(134, 400, planned, ""), ruled, [4]int{402, 402, 200, 2},
			[]string{`wrong-forecast ` + marked + `.pull_requests: Work Item "` + wiN(-1) + `" is expected to take 2 pull requests, got 5000000`}},
		{"marked, its code can be read", mark(enabler, 2) + size(201, 400, read+code, ""), ruled, [4]int{402, 523, 200, 2}, []string{unsupported(enabler)}},
		{"marked, waiting for itself too", mark(enabler+`", "`+wiN(-1), 2) + size(134, 400, `"planned": ["`+wiN(-1)+`", "`+enabler+`"]`, ""), ruled, [4]int{402, 402, 200, 2}, []string{strings.Replace(unsupported(wiN(-1)), "for[0]", "for[1]", 1)}},
		{"a mark that cannot be read", strings.Replace(mark("x", 3), "3", "0", 1) + size(134, 400, planned, ""), ruled, [4]int{402, 402, 200, 2},
			[]string{"invalid-count " + marked + ".pull_requests: want integer >= 1, got 0", "invalid-id " + marked + `.waits_for[0]: want wi_<32 lowercase hex>, got "x"`}},
		{"marked, over by its files alone", mark(enabler, 1) + strings.Replace(size(50, 400, planned, ""), `"high": 1}`, `"high": 16}`, 1), ruled, [4]int{150, 400, 100, 1}, nil},
		{"marked, its expected size cannot be read", mark(enabler, 1) + strings.Replace(size(50, 400, planned, ""), `50`, `"x"`, 1), ruled, [4]int{0, 0, 100, 1}, []string{`invalid-count $.artifacts[0].content.predicted_size.net_lines.expected: want integer >= 0, got "x"`}},
		{"marked, its files cannot be read", mark(enabler, 1) + strings.Replace(size(50, 400, planned, ""), `"high": 1}`, `"high": "x"}`, 1), ruled, [4]int{150, 400, 100, 1}, []string{`invalid-count $.artifacts[0].content.predicted_size.files.high: want integer >= 0, got "x"`}},
		{"marked, with no correction to use", mark(enabler, 1) + size(50, 400, planned, ""), []string{limit + `"split_rule": "r"`}, [4]int{}, []string{"missing-correction " + pkg + "a package proposed for execution names no correction of its predictions"}},
		{"marked, with a limit too large to hold it to", mark(enabler, 1) + size(1, 1, planned, ""), []string{at(1000001) + named + rule}, [4]int{}, []string{"too-large $.artifacts[5].content.change_size_limit.net_lines: want at most 1000000, got 1000001"}},
		{"marked, with no limit to hold it to", mark(enabler, 1) + size(1, 1, planned, ""), []string{named + rule}, [4]int{}, []string{"missing-size-limit $.artifacts[5].content.change_size_limit: a package proposed for execution states no change size limit"}},
		{"no correction", size(1, 1, code, ""), []string{limit + `"split_rule": "r"`}, [4]int{}, []string{"missing-correction " + pkg + "a package proposed for execution names no correction of its predictions"}},
		{"one of two without a correction", size(201, 400, read+code, ""), []string{limit + `"split_rule": "r"`, limit + named}, [4]int{402, 523, 200, 2}, []string{over(402, "READ"), "missing-correction " + pkg + "a package proposed for execution names no correction of its predictions"}},
		{"one of two without a forecast", size(1, 1, code, ""), []string{limit + named, bare + limit + named}, [4]int{1, 1, 100, 1}, []string{"missing-forecast $.artifacts[6].content.forecast: a package proposed for execution states no forecast, and an earlier result says how many attempts a pull request takes"}},
		{"packages that differ", size(1, 1, code, ""), []string{limit + named, limit + other}, [4]int{1, 1, 100, 1}, []string{"different-correction $.artifacts[6].content.correction: packages proposed for execution name different corrections"}},
		{"a package that names another record", size(1, 1, code, ""), []string{limit + named, limit + strings.Replace(named, "ecr", "rpk", 1)}, [4]int{1, 1, 100, 1}, []string{`invalid-id $.artifacts[6].content.correction.id: want ecr_<32 lowercase hex>, got "` + fmt.Sprintf("rpk_%032x", 0) + `"`}},
		{"no limit", size(201, 400, read+code, ""), []string{named}, [4]int{}, []string{"missing-size-limit $.artifacts[5].content.change_size_limit: a package proposed for execution states no change size limit"}},
		{"a draft beside nothing is assumed", size(134, 400, `"rests_on": "TRIAL"`+draft+"}", ""), held, [4]int{402, 402, 200, 2}, []string{"missing-size-basis $.artifacts[0].content.predicted_size.basis: Work Item \"" + wiN(-1) + "\" names neither the code its size was read against nor another Work Item that will create it", over(402, "ASSUMED")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, packages := bundleCopy(t, "valid"), []string{}
			divided := strings.Count(c.item, "to_divide")
			// Every result took 4 attempts for each pull request, the ENABLER is expected to
			// take one, and the two envelopes hold 3 attempts and 360 minutes each.
			hundredths := 100 + c.gives[2]
			all, most := (hundredths+99)/100, 1+c.gives[3]
			attempts := (4*hundredths + 99) / 100
			says := fmt.Sprintf(`"forecast": {"items": [{"work_item": "%s", "net_lines": 1, "net_lines_high": 1}, {"work_item": "%s", "net_lines": %d, "net_lines_high": %d}], "pull_requests": %d, "pull_requests_high": %d,
				"attempts": %d, "attempts_high": %d, "envelope_attempts": 6, "envelope_minutes": 720, "to_divide": %d, "to_divide_percent": %d}, `, enabler, wiN(-1), c.gives[0], c.gives[1], all, most, attempts, 4*most, divided, 100*divided*((c.gives[2]+99)/100)/all)
			if c.gives[2] == 0 {
				says = ""
			} else if c.gives[0] > 0 { // else a size cannot be read, and no total is compared
				c.want = append(c.want, fmt.Sprintf("notice: forecast-over-envelope $.artifacts[5].content.forecast: the Work Items are expected to take %d attempts and an unknown number of minutes, and their envelopes hold 6 and 720", attempts))
			}
			for _, named := range c.packages {
				says := says
				if rest, cut := strings.CutPrefix(named, bare); cut {
					says, named = "", rest
				}
				packages = append(packages, `{"package_kind": "FEATURE", "inputs": [{"id": "bsl_6e73c229223db574a3c8fa28dd5a1a5a", "revision": 1, "sha256": "`+bslSHA+`"}],
					"baseline_commits": [{"repository": "r", "commit": "5555555555555555555555555555555555555555"}], "manifest": [{"path": "p", "kind": "k", "form": "SOURCE", "sha256": "`+wiSHA+`"}],
					"required_reviews": ["r"], "annotations": [], "unresolved_questions": [], "proposed_release": "EXECUTION", "question": `+ownerQuestion("b", "a", "")+`, `+says+named+`}`)
			}
			if err := errors.Join(insertIn(dir, "work-item.json", c.item), insertIn(dir, "enabler.json", size(1, 1, code, "")), estimated(dir),
				addArtifacts(dir, "rpk", "ReviewPackage/v1", packages...), addArtifacts(dir, "ecr", "EstimateCorrection/v1", ecr, less)); err != nil {
				t.Fatal(err)
			}
			inspectLines(t, dir, c.want...)
		})
	}
}

// TestForecastContent edits the files of the all-schemas bundle and pins the lines
// about its forecast: none stated, nearly every figure wrong, items repeated, left
// out or not in the bundle, minutes that alone are over the envelopes or that no
// result measured, and what is not compared while something is not known.
func TestForecastContent(t *testing.T) {
	const item, other = "wi_d02ee4d2de066812d7bd97a7afe74b9a", "wi_5f1e7c3a92b84d06a1c9e07d3b6f2485"
	const totals, wrong = `"attempts": 8, "attempts_high": 12, "active_minutes": 180`, `"attempts": 7, "attempts_high": 9`
	const over = "notice: forecast-over-envelope : the Work Items are expected to take %v attempts and %v minutes, and their envelopes hold 6 and 720"
	notListed := func(i int, id string) string {
		return fmt.Sprintf(`wrong-forecast .items[%d].work_item: Work Item "%s" is listed twice or is not in this bundle`, i, id)
	}
	tooLarge := func(name string) string {
		return "too-large $.artifacts[10].content.bounds." + name + ": want at most 1000000 to compare a forecast with"
	}
	const nothing = "notice: no-forecast : no earlier result says how many attempts a pull request takes"
	const ofOther = `"wi_5f1e7c3a92b84d06a1c9e07d3b6f2485", "net_lines": 200, "net_lines_high": 400}`
	for _, c := range []struct {
		name  string
		edits [][3]string // a file, and what in it becomes what
		want  []string
	}{
		{"none", [][3]string{{"rpk", `"forecast": `, `"no": `}}, []string{"missing-forecast : a package proposed for execution states no forecast, and an earlier result says how many attempts a pull request takes", fmt.Sprintf(over, 8, 180)}},
		{"wrong", [][3]string{{"rpk", totals, wrong}, {"rpk", `"net_lines": 200, "net_lines_high": 500`, `"net_lines": 1, "net_lines_high": 2`},
			{"rpk", ofOther, `"` + item + `", "net_lines": 200, "net_lines_high": 500}, {"work_item": "` + wiN(9) + `", "net_lines": 0, "net_lines_high": 0}`}}, []string{
			"wrong-forecast .active_minutes: the Work Items give 180, got null", "wrong-forecast .attempts: the Work Items give 8, got 7", "wrong-forecast .attempts_high: the Work Items give 12, got 9",
			`wrong-forecast .items: Work Item "` + other + `" is not listed`, "wrong-forecast .items[0].net_lines: the correction gives 200, got 1", "wrong-forecast .items[0].net_lines_high: the correction gives 500, got 2",
			notListed(1, item), notListed(2, wiN(9)), fmt.Sprintf(over, 8, 180)}},
		{"minutes over", [][3]string{{"ecr", `"attempts": 4, "active_minutes": 90`, `"attempts": 1, "active_minutes": 900`}, {"rpk", totals, `"attempts": 2, "attempts_high": 3, "active_minutes": 1800`}, {"rpk", `"active_minutes_high": 270`, `"active_minutes_high": 2700`}},
			[]string{fmt.Sprintf(over, 2, 1800)}},
		{"just what the envelopes hold", [][3]string{{"ecr", `"attempts": 4, "active_minutes": 90`, `"attempts": 3, "active_minutes": 360`}, {"rpk", totals, `"attempts": 6, "attempts_high": 9, "active_minutes": 720`}, {"rpk", `"active_minutes_high": 270`, `"active_minutes_high": 1080`}}, []string{}},
		{"minutes alone", [][3]string{{"ecr", `, "attempts": 4`, ""}, {"ecr", `"active_minutes": 90`, `"active_minutes": 900`}, {"rpk", totals, `"active_minutes": 1800`}, {"rpk", `"active_minutes_high": 270`, `"active_minutes_high": 2700`}}, []string{fmt.Sprintf(over, "an unknown number of", 1800), nothing}},
		{"a required figure left out", [][3]string{{"rpk", `"pull_requests_high": 3, `, ""}}, []string{"missing-field .pull_requests_high: required field is absent", fmt.Sprintf(over, 8, 180)}},
		{"minutes not measured, and an item not read", [][3]string{{"ecr", `, "active_minutes": 90`, ""}, {"wi2", "{", ""}, {"rpk", `"net_lines_high": 500`, `"net_lines_high": 2`}}, []string{"wrong-forecast .active_minutes: no result says how much of this a pull request takes",
			"wrong-forecast .active_minutes_high: no result says how much of this a pull request takes", "wrong-forecast .items[0].net_lines_high: the correction gives 500, got 2"}},
		{"minutes not measured", [][3]string{{"ecr", `, "active_minutes": 90`, ""}}, []string{"wrong-forecast .active_minutes: no result says how much of this a pull request takes",
			"wrong-forecast .active_minutes_high: no result says how much of this a pull request takes", fmt.Sprintf(over, 8, "an unknown number of")}},
		{"attempts not known", [][3]string{{"ecr", `, "attempts": 4`, ""}}, []string{"wrong-forecast .attempts: no result says how much of this a pull request takes",
			"wrong-forecast .attempts_high: no result says how much of this a pull request takes", nothing}},
		{"none, attempts not known", [][3]string{{"ecr", `, "attempts": 4`, ""}, {"rpk", `"forecast": `, `"no": `}}, []string{nothing}},
		{"no limit", [][3]string{{"rpk", `"change_size_limit"`, `"no"`}, {"rpk", totals, wrong}}, []string{}},
		{"an item not read", [][3]string{{"wi2", "{", ""}, {"rpk", totals, wrong}}, []string{}},
		{"a size not read", [][3]string{{"wi", `"expected": 200`, `"expected": "200"`}, {"rpk", totals, wrong}}, []string{}},
		{"an upper end not read", [][3]string{{"wi", `"high": 500`, `"high": "500"`}, {"rpk", totals, wrong}}, []string{}},
		{"an ID not read", [][3]string{{"rpk", ofOther[:37], `"x"`}}, []string{`wrong-forecast .items: Work Item "` + other + `" is not listed`, fmt.Sprintf(over, 8, 180)}},
		{"a forecast not read", [][3]string{{"rpk", `"forecast": `, `"forecast": 1, "no": `}}, []string{fmt.Sprintf(over, 8, 180)}},
		{"an item not read or listed", [][3]string{{"wi2", "{", ""}, {"rpk", `, {"work_item": ` + ofOther, ""}}, []string{}},
		{"an envelope of too many attempts to add", [][3]string{{"xen2", `"attempts": 3`, `"attempts": 1000001`}, {"rpk", totals, wrong}}, []string{tooLarge("attempts")}},
		{"an envelope of too many minutes to add", [][3]string{{"xen2", `"worker_minutes": 360`, `"worker_minutes": 1000001`}, {"rpk", totals, wrong}}, []string{tooLarge("worker_minutes")}},
		{"an envelope whose minutes cannot be read", [][3]string{{"xen2", `"worker_minutes": 360`, `"worker_minutes": "x"`}, {"rpk", totals, wrong}}, []string{}},
		{"an item that states no size", [][3]string{{"wi2", `"predicted_size"`, `"no"`}, {"rpk", totals, wrong}}, []string{}},
		{"the largest size, beside one not read", [][3]string{{"wi", `"expected": 200, "high": 500`, `"expected": "200", "high": 1000000`}, {"rpk", totals, wrong}}, []string{}},
		{"an envelope that is not there", [][3]string{{"../bundle", "artifacts/xen2.json", "artifacts/none.json"}, {"rpk", totals, wrong}}, []string{}},
		{"an envelope not read", [][3]string{{"xen2", "{", ""}, {"rpk", totals, wrong}}, []string{}},
	} {
		dir := bundleCopy(t, "all-schemas")
		for _, e := range c.edits {
			name := dir + "/artifacts/" + e[0] + ".json"
			b, err := os.ReadFile(name)
			if err = errors.Join(err, os.WriteFile(name, bytes.ReplaceAll(b, []byte(e[1]), []byte(e[2])), 0o644)); err != nil || !bytes.Contains(b, []byte(e[1])) {
				t.Fatal(c.name, e, err)
			}
		}
		var stdout, stderr bytes.Buffer
		run([]string{"bundle", "inspect", dir}, &stdout, &stderr)
		got := []string{}
		for _, line := range strings.Split(stdout.String(), "\n") {
			if strings.Contains(line, "-forecast ") || strings.Contains(line, "forecast-") || strings.HasPrefix(line, "too-large ") || strings.HasPrefix(line, "missing-field ") && strings.Contains(line, ".forecast.") {
				got = append(got, strings.Replace(line, "$.artifacts[2].content.forecast", "", 1))
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got\n%s", c.name, strings.Join(got, "\n"))
		}
	}
}
