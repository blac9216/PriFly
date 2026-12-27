package bundle

import (
	"fmt"
	"runtime"
	"testing"
	"time"
)

// TestAgreementScales bounds the bytes allocated and the time taken per item, for
// a graph of n nodes and n edges of which half name no node, for a Work Item
// naming n profiles and n jobs against a manifest declaring n of each, and for n
// Work Items and n Estimates, one of which names n Work Items and is named by all:
// at 32,000 items to 2 and 8 times those at 2,000. A key searched for among the
// nodes, a profile or a job among those declared, or a Work Item among those an
// Estimate names, is quadratic.
func TestAgreementScales(t *testing.T) {
	perItem := func(n int) (bytes uint64, taken time.Duration) {
		nodes, edges, evaluations, capabilities := make([]any, n), make([]any, n), make([]any, n), make([]any, n)
		top := header{jobs: map[string]bool{}, profiles: map[string]bool{}}
		for i := range n {
			key := fmt.Sprint("k", i)
			nodes[i], evaluations[i], top.profiles[key] = map[string]any{"key": key}, fmt.Sprint("k", 2*i), true
			capabilities[i], top.jobs[key] = map[string]any{"job": evaluations[i]}, true
			edges[i] = map[string]any{"upstream": key, "downstream": fmt.Sprint("k", 2*i)}
		}
		w, named := workItems{}, make([]any, n)
		for i := range n {
			id := func(prefix string, i int) string { return fmt.Sprintf("%s_%032x", prefix, i) }
			named[i] = map[string]any{"id": id("wi", 2*i)}
			w.items = append(w.items, workItem{"$", id("wi", i), i})
			w.bodies = append(w.bodies, body{estimate: id("est", n-1)})
			w.estimated = append(w.estimated, workItem{"$", id("est", i), i})
		}
		estimate := map[string]any{"work_items": named}
		graph, item := map[string]any{"nodes": nodes, "edges": edges}, map[string]any{"evaluations": evaluations, "capabilities": capabilities}
		for run := range 3 {
			var c checker
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			start := time.Now()
			c.planning("$", graph)
			c.inScope("$", item, top)
			w.declared = append(make([]declaration, n-1), declaration{names: estimated(estimate)})
			c.estimates(w)
			if elapsed := time.Since(start); run == 0 || elapsed < taken {
				taken = elapsed
			}
			runtime.ReadMemStats(&after)
			bytes = (after.TotalAlloc - before.TotalAlloc) / uint64(n)
			if len(c) != min(2*n, MaxDiagnostics+1) {
				t.Fatalf("%d items: %d diagnostics held, want %d", n, len(c), min(2*n, MaxDiagnostics+1))
			}
		}
		return bytes, taken / time.Duration(n)
	}
	smallBytes, smallTaken := perItem(2000)
	largeBytes, largeTaken := perItem(32000)
	if largeBytes > 2*smallBytes || largeTaken > 8*smallTaken {
		t.Errorf("%d bytes and %v per item at 32000, %d and %v at 2000 (limits 2x and 8x)", largeBytes, largeTaken, smallBytes, smallTaken)
	}
	t.Logf("%d bytes and %v per item at 2000; %d and %v at 32000", smallBytes, smallTaken, largeBytes, largeTaken)
}
