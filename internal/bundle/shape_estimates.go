// EstimateCorrection/v1: the results of earlier predictions, which of them count,
// and the correction worked out from them (PRD 11.8). Every ratio in the file is
// worked out again here, so a package cannot state one that its results do not
// give. Whether the list is whole and its sources say so is for plan review.

package bundle

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/blac9216/PriFly/internal/estimates"
)

// bases are what a predicted size can rest on (PRD 11.8).
var bases = []string{"TRIAL", "READ", "ASSUMED"}

var estimateCorrection = []field{
	req("method", enum(estimates.Method)),
	req("predictor", enum("EXTERNAL_PLANNER")), // the one kind there is until Estimator is admitted (ADR-0029)
	req("results", list(0, object(
		req("work_item", text), // its ID, or its name in the record it was imported from
		req("source", text),    // where its figures were read
		req("basis", enum(bases...)),
		req("predicted_lines", count), // 0 for one below zero, which gets no ratio either way
		req("lines_added", count),     // of every piece, as is lines_removed
		req("lines_removed", count),
		// What is not known is left out, never 0. The last three are the item's own.
		opt("files", count),
		opt("pull_requests", count),
		opt("attempts", count),
		opt("active_minutes", count),
		req("ended_at", timestamp), // of the last merge or statement counted
		req("size", enum("FINAL", "AT_LEAST")),
		opt("left_out", text), // the reason
	))),
	req("ratios", object(req("TRIAL", ratios), req("READ", ratios), req("ASSUMED", ratios))),
	req("limitations", list(1, text)), // what it says of a list that may not be whole, among others
}

// ratios are those of one basis, in hundredths; all are 0 when no result is used.
var ratios = object(req("results_used", count), req("middle", count), req("high", count), req("total", count))

// history is what one EstimateCorrection/v1 content gives: the correction of each
// basis, and what one pull request has taken.
type history struct {
	of     map[string]estimates.Correction
	rate   estimates.Effort
	listed int // results, used or not
}

// bounded returns the count v, at most estimates.Max, and whether it is one.
func bounded(v any) (int64, bool) {
	n, err := strconv.ParseInt(countRE.FindString(numberText(v)), 10, 64)
	return min(n, estimates.Max), err == nil && n <= estimates.Max
}

// corrects reads the EstimateCorrection/v1 content m at p. It rejects a count too
// large to work with, a result listed twice, and a ratio that its results do not
// give. It returns nil, and compares nothing, unless every result can be read.
func (c *checker) corrects(p string, m map[string]any) *history {
	list, known := m["results"].([]any)
	first, results := map[string]int{}, []estimates.Result{}
	for i, v := range list {
		o, _ := v.(map[string]any)
		rp := fmt.Sprintf("%s.content.results[%d]", p, i)
		n := map[string]int64{"files": -1, "pull_requests": -1, "attempts": -1, "active_minutes": -1} // not known
		for _, name := range []string{"predicted_lines", "lines_added", "lines_removed", "files", "pull_requests", "attempts", "active_minutes"} {
			v, stated := o[name]
			if _, unknown := n[name]; !stated && unknown {
				continue
			}
			size, ok := bounded(v)
			if n[name] = size; !ok && countRE.MatchString(numberText(v)) {
				c.add(rp+"."+name, "too-large", "want at most %d, got %s", estimates.Max, Quote(v))
			}
			known = known && ok
		}
		item, _ := o["work_item"].(string)
		if j, seen := first[item]; seen && item != "" {
			c.add(rp+".work_item", "duplicate-result", "a result of %s is already listed at results[%d]", Quote(item), j)
		} else {
			first[item] = i
		}
		basis, _ := o["basis"].(string)
		at, _ := o["ended_at"].(string)
		ended, err := time.Parse(time.RFC3339Nano, at)
		if err != nil && timestampRE.MatchString(at) {
			c.add(rp+".ended_at", "invalid-timestamp", "no such day: %s", Quote(at))
		}
		reason, leftOut := o["left_out"]
		why, _ := reason.(string)
		known = known && err == nil && item != "" && slices.Contains(bases, basis) && (o["size"] == "FINAL" || o["size"] == "AT_LEAST") && leftOut == (why != "")
		results = append(results, estimates.Result{Item: item, Basis: basis, Predicted: n["predicted_lines"], Actual: n["lines_added"] - n["lines_removed"],
			PRs: n["pull_requests"], Attempts: n["attempts"], Minutes: n["active_minutes"], Ended: ended, AtLeast: o["size"] == "AT_LEAST", LeftOut: leftOut})
	}
	if !known {
		return nil
	}
	h := history{map[string]estimates.Correction{}, estimates.Rate(results), len(results)}
	stated, _ := m["ratios"].(map[string]any)
	for _, basis := range bases {
		now := estimates.Correct(results, basis)
		h.of[basis] = now
		o, _ := stated[basis].(map[string]any)
		for name, want := range map[string]int64{"results_used": int64(now.Used), "middle": now.Middle, "high": now.High, "total": now.Total} {
			if got := numberText(o[name]); countRE.MatchString(got) && got != strconv.FormatInt(want, 10) {
				c.add(p+".content.ratios."+basis+"."+name, "wrong-ratio", "the results give %d, got %s", want, Quote(o[name]))
			}
		}
	}
	return &h
}
