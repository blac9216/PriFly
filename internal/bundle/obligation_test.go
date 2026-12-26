package bundle

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// TestObligationsMemory bounds the bytes allocated per entry by reading n
// Baseline entries that share one content of n obligations, and one Work Item of
// n outcomes that each name another entry, and running graph: at 3,200 entries
// to twice those at 200. A list parsed, held or searched per entry is quadratic.
func TestObligationsMemory(t *testing.T) {
	perEntry := func(n int) uint64 {
		var c checker
		w := workItems{digest: map[string]int{}, schemaIDs: map[string]bool{}}
		keys, outcomes := make([]string, n), make([]string, n)
		for i := range n {
			id := fmt.Sprintf("bsl_%032x", i)
			w.schemaIDs["Baseline/v1 "+id] = true
			keys[i] = fmt.Sprintf(`{"key": "k%d", "statement": "s"}`, i)
			outcomes[i] = fmt.Sprintf(`{"baseline": "%s", "obligation": "k%d", "statement": "s", "verification": "v", "evidence": "e"}`, id, i+1) // the last names one more than there are
		}
		baseline := []byte(`{"obligations": [` + strings.Join(keys, ", ") + `]}`)
		item := []byte(`{"outcomes": [` + strings.Join(outcomes, ", ") + `]}`)
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		for i := range n {
			w.baselines = append(w.baselines, workItem{"$", fmt.Sprintf("bsl_%032x", i), w.read(&c, "$", "Baseline/v1", "b", baseline)})
		}
		w.items = append(w.items, workItem{"$", "", w.read(&c, "$", "WorkItem/v1", "w", item)})
		c.graph(w)
		runtime.ReadMemStats(&after)
		var lacking []string
		for _, d := range c {
			if d.Code == "unresolved-obligation" {
				lacking = append(lacking, d.Path)
			}
		}
		if want := fmt.Sprintf("[$.content.outcomes[%d].obligation]", n-1); fmt.Sprint(lacking) != want {
			t.Errorf("%d entries: unresolved obligations at %v, want %s", n, lacking, want)
		}
		return (after.TotalAlloc - before.TotalAlloc) / uint64(n)
	}
	if small, large := perEntry(200), perEntry(3200); large > 2*small {
		t.Errorf("%d bytes per entry for 3200, %d for 200 (limit 2x)", large, small)
	} else {
		t.Logf("%d bytes per entry for 3200, %d for 200", large, small)
	}
}
