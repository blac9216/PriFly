// The forecast a Review Package states: worked out again from the corrected
// predictions, so that the owner never reads a figure they do not give (PF-PLAN-16).

package bundle

import (
	"fmt"
	"strconv"

	"github.com/blac9216/PriFly/internal/estimates"
)

// held names the bounds of an envelope that a forecast is compared with.
var held = [2]string{"attempts", "worker_minutes"}

// holds returns what the ExecutionEnvelope/v1 content m gives of held: 0 when it is
// not a count, -1 when it is over estimates.Max.
func holds(m map[string]any) (h [2]int64) {
	bounds, _ := m["bounds"].(map[string]any)
	for i, name := range held {
		n, ok := bounded(bounds[name])
		if h[i] = n; !ok && countRE.MatchString(numberText(bounds[name])) {
			h[i] = -1
		}
	}
	return h
}

// forecasts rejects a package proposed for execution that states no forecast, though
// a result of the correction past says what a pull request takes, a forecast that the
// Work Items, corrected and held to limit, do not give, and a mark that states
// another number of pull requests than its item is expected to take. It adds a notice
// when the forecast is over the envelopes. While an item, its size or its envelope is
// not known, no total is compared, and one that is only too large is rejected, so
// that this is never silent.
func (c *checker) forecasts(notices *checker, w workItems, past *history, limit int64) {
	if past == nil || limit < 1 {
		return
	}
	envelopes, known := w.firsts(w.enveloped), true
	items, marked, sizes := []estimates.Corrected{}, []estimates.Corrected{}, map[string]*estimates.Corrected{}
	var asked [2]int64
	for _, it := range w.enveloped {
		for i, name := range held {
			if it.body >= 0 && w.declared[it.body].holds[i] < 0 {
				c.add(it.path+".content.bounds."+name, "too-large", "want at most %d to compare a forecast with", estimates.Max)
			}
		}
	}
	for _, it := range w.items {
		if it.body < 0 || w.bodies[it.body].size == nil || !w.bodies[it.body].size.sized {
			sizes[it.id], known = nil, false
			if it.body >= 0 && w.bodies[it.body].size != nil && less(strconv.Itoa(estimates.Max), w.bodies[it.body].size.high[0]) {
				c.add(it.path+".content.predicted_size.net_lines.high", "too-large", "want at most %d to forecast it, got %s", estimates.Max, w.bodies[it.body].size.high[0])
			}
			continue
		}
		b := w.bodies[it.body]
		size, hold := past.of[b.size.basis].Apply(b.size.lines, limit), envelopes[b.envelope].holds
		items, sizes[it.id], known = append(items, size), &size, known && hold[0] > 0 && hold[1] > 0
		asked[0], asked[1] = asked[0]+hold[0], asked[1]+hold[1]
		if b.size.marked {
			marked = append(marked, size)
			if want := estimates.Plan(marked[len(marked)-1:], past.rate).PRs; b.size.expects != "" && b.size.expects != strconv.FormatInt(want, 10) {
				c.add(it.path+".content.to_divide.pull_requests", "wrong-forecast", "Work Item %s is expected to take %d pull requests, got %s", Quote(it.id), want, b.size.expects)
			}
		}
	}
	all, part := estimates.Plan(items, past.rate), estimates.Plan(marked, past.rate)
	want := map[string]int64{"pull_requests": all.PRs, "pull_requests_high": all.PRsHigh,
		"envelope_attempts": asked[0], "envelope_minutes": asked[1], "to_divide": int64(len(marked)), "to_divide_percent": part.PRs * 100 / max(1, all.PRs)}
	if past.rate.Attempts > 0 {
		want["attempts"], want["attempts_high"] = all.Attempts, all.AttemptsHigh
	} else if past.listed > 0 { // with no result at all, provisional-sizes says so
		notices.add(w.packages[0].path+".content.forecast", "no-forecast", "no earlier result says how many attempts a pull request takes")
	}
	if past.rate.Minutes > 0 {
		want["active_minutes"], want["active_minutes_high"] = all.Minutes, all.MinutesHigh
	}
	for _, l := range w.packages {
		fp := l.path + ".content.forecast"
		if !l.forecasts && past.rate.Attempts > 0 {
			c.add(fp, "missing-forecast", "a package proposed for execution states no forecast, and an earlier result says how many attempts a pull request takes")
		}
		if l.forecast == nil {
			continue // not stated, or not an object and reported as that
		}
		c.itemized(fp, l.forecast, sizes)
		for _, f := range forecast[1:] {
			got, stated := l.forecast[f.name]
			if n, given := want[f.name]; !given && stated {
				c.add(fp+"."+f.name, "wrong-forecast", "no result says how much of this a pull request takes")
			} else if known && given && (!stated && f.optional || countRE.MatchString(numberText(got)) && numberText(got) != strconv.FormatInt(n, 10)) {
				c.add(fp+"."+f.name, "wrong-forecast", "the Work Items give %d, got %s", n, Quote(got))
			}
		}
	}
	if known && (all.Attempts > asked[0] || all.Minutes > asked[1]) {
		notices.add(w.packages[0].path+".content.forecast", "forecast-over-envelope", "the Work Items are expected to take %s attempts and %s minutes, and their envelopes hold %d and %d", effort(all.Attempts), effort(all.Minutes), asked[0], asked[1])
	}
}

// effort returns n in words: 0 is what no result says.
func effort(n int64) string {
	if n == 0 {
		return "an unknown number of"
	}
	return strconv.FormatInt(n, 10)
}

// itemized rejects, in the forecast f at p, a corrected size that is not the one in
// sizes, an item listed twice or that is not in the bundle, and an item left out. A
// size in sizes that is nil is not known, and is not compared.
func (c *checker) itemized(p string, f map[string]any, sizes map[string]*estimates.Corrected) {
	list, _ := f["items"].([]any)
	seen := map[string]bool{}
	for i, v := range list {
		o, _ := v.(map[string]any)
		id := typed(o["work_item"], "wi")
		size, found := sizes[id]
		ip := fmt.Sprintf("%s.items[%d]", p, i)
		if id != "" && (!found || seen[id]) {
			c.add(ip+".work_item", "wrong-forecast", "Work Item %s is listed twice or is not in this bundle", Quote(id))
		}
		seen[id] = true
		if size == nil {
			continue
		}
		for name, want := range map[string]int64{"net_lines": size.Expected, "net_lines_high": size.High} {
			if got := numberText(o[name]); countRE.MatchString(got) && got != strconv.FormatInt(want, 10) {
				c.add(ip+"."+name, "wrong-forecast", "the correction gives %d, got %s", want, Quote(o[name]))
			}
		}
	}
	for id, size := range sizes {
		if id != "" && size != nil && !seen[id] {
			c.add(p+".items", "wrong-forecast", "Work Item %s is not listed", Quote(id))
		}
	}
}
