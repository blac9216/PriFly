// Package estimates corrects predicted sizes by how far off earlier predictions of
// the same basis were, and turns the corrected sizes into pull requests, attempts
// and minutes (PRD 11.8). It is arithmetic on the results it is given: it reads no
// record, and nothing here changes an envelope or a state.
//
// Ratios and rates are in hundredths, rounded half up once, when they are
// computed. What builds on one uses the rounded figure, so whoever holds the
// published figures and the same results gets the same numbers.
package estimates

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Method names this calculation with the values of row P27 below. Changing either
// is a policy change and needs a new name.
const Method = "estimate-correction/v1"

const (
	window   = 20 // the most recent results used
	least    = 3  // fewer give no correction
	highRank = 80 // the percentile of the high ratio, by nearest rank

	// Floor is the smallest prediction, in net lines, that gets a ratio.
	Floor = 50

	// Max bounds every count, so that no product for one item passes an int64.
	Max = 1_000_000
)

// Result is what became of one prediction. Predicted and Actual are net lines, and
// Actual counts every piece of the item. PRs, Attempts and Minutes are the item's
// own, so that each is counted under one item; Minutes is -1 when not measured.
type Result struct {
	Item, Basis            string
	Predicted, Actual      int64
	PRs, Attempts, Minutes int64
	Ended                  time.Time // of the last merge or statement counted
	AtLeast, LeftOut       bool      // unfinished and already larger; listed and not used
}

// Correction holds the ratios of one basis, from Used results. There is none when
// Used is 0.
type Correction struct {
	Used                int
	Middle, High, Total int64
	past                []Result
}

// recent returns the last window of results that keep holds for, in the order of
// their end and then their item.
func recent(results []Result, keep func(Result) bool) []Result {
	r := slices.DeleteFunc(slices.Clone(results), func(r Result) bool { return !keep(r) })
	slices.SortFunc(r, func(a, b Result) int { return cmp.Or(a.Ended.Compare(b.Ended), cmp.Compare(a.Item, b.Item)) })
	return r[max(0, len(r)-window):]
}

// hundredths returns a/b in hundredths, rounded half up.
func hundredths(a, b int64) int64 { return (200*a + b) / (2 * b) }

// up returns a/b rounded up.
func up(a, b int64) int64 { return (a + b - 1) / b }

// Correct computes the correction for predictions that rest on basis.
func Correct(results []Result, basis string) Correction {
	past := recent(results, func(r Result) bool { return r.Basis == basis && !r.LeftOut && r.Predicted >= Floor })
	n := len(past)
	if n < least {
		return Correction{}
	}
	var actual, predicted int64
	for i := range past {
		past[i].Actual = max(0, past[i].Actual)
		actual, predicted = actual+past[i].Actual, predicted+past[i].Predicted
	}
	sorted := slices.SortedFunc(slices.Values(past), func(a, b Result) int { return cmp.Compare(a.Actual*b.Predicted, b.Actual*a.Predicted) })
	low, high, top := sorted[(n-1)/2], sorted[n/2], sorted[up(int64(n)*highRank, 100)-1]                                  // low is high when n is odd
	return Correction{n, hundredths(low.Actual*high.Predicted+high.Actual*low.Predicted, 2*low.Predicted*high.Predicted), // their mean, rounded once
		hundredths(top.Actual, top.Predicted), hundredths(actual, predicted), past}
}

// Size is a predicted number of net lines as its author states it.
type Size struct{ Expected, High int64 }

// Corrected is a Size after correction, and the pull requests of at most limit net
// lines it is expected to take: PRs in hundredths, and at most PRsHigh.
type Corrected struct{ Expected, High, PRs, PRsHigh int64 }

// Apply corrects s. Without a correction, or for a prediction too small to have a
// ratio, the author's figures stand.
func (c Correction) Apply(s Size, limit int64) Corrected {
	if c.Used == 0 || s.Expected < Floor {
		return Corrected{s.Expected, s.High, 100 * max(1, up(s.Expected, limit)), max(1, up(s.High, limit))}
	}
	to := Corrected{Expected: (s.Expected*c.Middle + 50) / 100, High: max(s.High, (s.Expected*c.High+50)/100)}
	for _, r := range c.past {
		to.PRs += max(1, up(up(s.Expected*r.Actual, r.Predicted), limit))
	}
	to.PRs = hundredths(to.PRs, int64(c.Used))
	to.PRsHigh = max(1, up(up(s.Expected*c.High, 100), limit))
	return to
}

// Over reports whether s is over limit: its author's upper end is, or its expected
// size once corrected. A correction only tightens this, so a ratio below one counts
// as one, and the author's upper end stands whatever the correction says.
func (c Correction) Over(s Size, limit int64) bool {
	return s.High > limit || c.Used > 0 && s.Expected >= Floor && (s.Expected*max(100, c.Middle)+50)/100 > limit
}

// Effort is what one pull request has taken, in hundredths of an attempt and of a
// minute; 0 when no result says.
type Effort struct{ Attempts, Minutes int64 }

// Rate divides what the items that ended last took by their pull requests, each
// counted under its own item, whatever their basis. An item left out is not counted.
func Rate(results []Result) (e Effort) {
	per := func(used func(Result) int64) int64 {
		var sum, prs int64
		for _, r := range recent(results, func(r Result) bool { return !r.AtLeast && !r.LeftOut && r.PRs > 0 && used(r) >= 0 }) {
			sum, prs = sum+used(r), prs+r.PRs
		}
		if prs == 0 {
			return 0
		}
		return hundredths(sum, prs)
	}
	return Effort{per(func(r Result) int64 { return r.Attempts }), per(func(r Result) int64 { return r.Minutes })}
}

// Forecast is the effort of a whole plan: the sum over its items, and that sum
// when every item misses by its high ratio. Hundredths are rounded up at the end.
type Forecast struct{ PRs, PRsHigh, Attempts, AttemptsHigh, Minutes, MinutesHigh int64 }

// times returns a*b, or half the largest int64 when that is less, so that up can
// still add to it. Neither is negative.
func times(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64/2/b {
		return math.MaxInt64 / 2
	}
	return a * b
}

// Plan sums items at the rate e.
func Plan(items []Corrected, e Effort) Forecast {
	var prs, high int64
	for _, i := range items {
		prs, high = prs+i.PRs, high+i.PRsHigh
	}
	return Forecast{up(prs, 100), high, up(times(prs, e.Attempts), 10_000), up(times(high, e.Attempts), 100), up(times(prs, e.Minutes), 10_000), up(times(high, e.Minutes), 100)}
}
