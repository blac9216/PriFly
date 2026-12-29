package estimates

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

var start = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// past returns results of one basis, each a minute after the one before, from
// pairs of a prediction and what it came to.
func past(basis string, pairs ...[2]int64) (results []Result) {
	for i, p := range pairs {
		results = append(results, Result{Item: fmt.Sprintf("%s%02d", basis, i), Basis: basis, Predicted: p[0], Actual: p[1],
			PRs: 1, Attempts: 4, Minutes: -1, Ended: start.Add(time.Duration(i) * time.Minute)})
	}
	return results
}

// figures returns the ratios c publishes.
func figures(c Correction) [4]int64 { return [4]int64{int64(c.Used), c.Middle, c.High, c.Total} }

// TestCorrect pins which results count and the three ratios they give (E1-V04,
// E1-V10, E1-V13).
func TestCorrect(t *testing.T) {
	three := past("READ", [2]int64{100, 100}, [2]int64{100, 200}, [2]int64{200, 1000})
	long := past("READ", slices.Repeat([][2]int64{{100, 900}, {100, 100}, {100, 100}}, 7)...) // the oldest is a 9
	small := append(past("READ", [2]int64{0, 30}, [2]int64{4, 8}, [2]int64{49, 60}, [2]int64{50, 75}, [2]int64{100, -20}), three...)
	out := append(past("READ", [2]int64{100, 9999}), three...)
	out[0].LeftOut = true
	grown := slices.Clone(long)
	grown[0].Ended, grown[0].AtLeast = start.Add(time.Hour), true
	tie := slices.Clone(long)
	tie[1].Ended = tie[0].Ended // the item decides, so "READ00" is the first wherever it stands
	tie[0], tie[1] = tie[1], tie[0]
	for _, c := range []struct {
		name    string
		results []Result
		want    [4]int64
	}{
		{"none", nil, [4]int64{}},
		{"two", three[:2], [4]int64{}},
		{"three", three, [4]int64{3, 200, 500, 325}},
		{"four, so the mean of two", append(past("READ", [2]int64{300, 399}), three...), [4]int64{4, 167, 500, 243}},
		{"a mean of 1.0025, rounded once", past("READ", [2]int64{200, 201}, [2]int64{100, 100}, [2]int64{100, 0}, [2]int64{100, 900}), [4]int64{4, 100, 900, 240}},
		{"a mean of the largest counts", past("READ", [2]int64{Max, Max}, [2]int64{Max, Max}, [2]int64{Max - 1, Max}, [2]int64{Max - 1, Max}), [4]int64{4, 100, 100, 100}},
		{"another basis", append(past("TRIAL", [2]int64{100, 9999}), three...), [4]int64{3, 200, 500, 325}},
		{"one left out", out, [4]int64{3, 200, 500, 325}},
		{"no ratio below 50, and none below zero", small, [4]int64{5, 150, 200, 250}},
		{"the oldest of 21 dropped", long, [4]int64{20, 100, 900, 340}},
		{"one that grew counts as recent", grown, [4]int64{20, 100, 900, 380}},
		{"ended together", tie, [4]int64{20, 100, 900, 340}},
	} {
		reversed := slices.Clone(c.results)
		slices.Reverse(reversed)
		for _, results := range [][]Result{c.results, reversed} {
			given := slices.Clone(results)
			if got := figures(Correct(results, "READ")); got != c.want || !slices.Equal(results, given) {
				t.Errorf("%s: got %v, want %v, and the results left as given", c.name, got, c.want)
			}
		}
	}
}

// TestApply pins both corrected ends, the pull requests, and what is over a limit
// of 400: a correction only tightens (E1-V05).
func TestApply(t *testing.T) {
	double := Correct(past("READ", [2]int64{100, 100}, [2]int64{100, 200}, [2]int64{200, 1000}), "READ")
	half := Correct(past("READ", [2]int64{100, 50}, [2]int64{100, 50}, [2]int64{100, 50}), "READ")
	tenfold := Correct(past("READ", [2]int64{100, 1000}, [2]int64{100, 1000}, [2]int64{100, 1000}), "READ")
	for _, c := range []struct {
		name string
		c    Correction
		size Size
		want Corrected
		over bool
	}{
		{"no correction", Correction{}, Size{401, 900}, Corrected{401, 900, 200, 3}, true},
		{"no correction, at the limit", Correction{}, Size{400, 400}, Corrected{400, 400, 100, 1}, false},
		{"at the limit once corrected", double, Size{200, 300}, Corrected{400, 1000, 167, 3}, false},
		{"over once corrected", double, Size{201, 300}, Corrected{402, 1005, 200, 3}, true},
		{"the author's upper end stands", double, Size{50, 401}, Corrected{100, 401, 100, 1}, true},
		{"too small for a ratio", tenfold, Size{49, 400}, Corrected{49, 400, 100, 1}, false},
		{"nothing", double, Size{0, 0}, Corrected{0, 0, 100, 1}, false},
		{"a ratio below one rescues nothing", half, Size{401, 401}, Corrected{201, 401, 100, 1}, true},
		{"nor by the expected size alone", half, Size{401, 400}, Corrected{201, 400, 100, 1}, true},
		{"one that came to nothing took a pull request", Correct(past("READ", [2]int64{100, 0}, [2]int64{100, 100}, [2]int64{100, 200}), "READ"), Size{100, 100}, Corrected{100, 200, 100, 1}, false},
		{"the largest counts", Correct(past("READ", [2]int64{50, Max}, [2]int64{50, Max}, [2]int64{50, Max}), "READ"), Size{50, 50}, Corrected{Max, Max, 250_000, 2_500}, true},
	} {
		if got, over := c.c.Apply(c.size, 400), c.c.Over(c.size, 400); got != c.want || over != c.over {
			t.Errorf("%s: got %v, over %v; want %v, %v", c.name, got, over, c.want, c.over)
		}
	}
}

// TestPlan pins the rate and the sum of a plan: every pull request and attempt
// counts once, an unfinished or unmeasured one not at all (E1-V08, E1-V15).
func TestPlan(t *testing.T) {
	results := past("READ", [2]int64{100, 100}, [2]int64{100, 200}, [2]int64{200, 1000}, [2]int64{100, 100}, [2]int64{100, 100}, [2]int64{100, 100})
	results[0].PRs, results[0].Attempts = 2, 9
	results[1].Basis, results[1].Minutes = "TRIAL", 100
	results[3].AtLeast, results[3].Attempts = true, 99
	results[4].PRs, results[4].Attempts = 0, 99
	results[5].LeftOut, results[5].Attempts = true, 99
	if got, want := Rate(results), (Effort{425, 10_000}); got != want {
		t.Errorf("rate: got %v, want %v", got, want)
	}
	if got := Rate(nil); got != (Effort{}) {
		t.Errorf("rate of nothing: got %v", got)
	}
	if got := Plan([]Corrected{{PRs: 1 << 50, PRsHigh: 1 << 50}}, Effort{1 << 40, 0}).Attempts; got != 461168601842739 {
		t.Errorf("a plan past an int64: got %d attempts, want what half the largest int64 gives", got)
	}
	items := []Corrected{{PRs: 167, PRsHigh: 3}, {PRs: 100, PRsHigh: 1}}
	if got, want := Plan(items, Effort{425, 0}), (Forecast{3, 4, 12, 17, 0, 0}); got != want {
		t.Errorf("plan: got %v, want %v", got, want)
	}
}
