package main

import (
	"fmt"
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
