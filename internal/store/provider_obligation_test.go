package store

import (
	"errors"
	"maps"
	"strings"
	"testing"
)

// obligation is obligation n as it is at step, with what that step has to say.
func obligation(t *testing.T, n int, revision int64, step string) map[string]any {
	rec := fixtureRecord(t, "provider_obligation", 1, tid("pob", n), revision, map[string]any{"step": step, "conflict": "one", "target": tid("pob", n), "source": Ref{"work_item", tid("wi", 1), 1}.json()})
	said := map[string]map[string]any{"SEND_ARMED": {"armed_by": 7}, "UNKNOWN": {"unknown": "no reply", "armed_by": 7}, "SUCCEEDED": {"evidence": "e", "armed_by": 7}, "FAILED": {"evidence": "e"}}
	maps.Copy(rec, said[step])
	if revision > 2 {
		maps.Copy(rec, said["SEND_ARMED"])
	}
	return rec
}

func TestAnObligationsSteps(t *testing.T) {
	steps := []string{"PREPARED", "SEND_ARMED", "UNKNOWN", "SUCCEEDED", "FAILED"}
	for from, way := range map[string][]string{"PREPARED": nil, "SEND_ARMED": {"SEND_ARMED"}, "UNKNOWN": {"SEND_ARMED", "UNKNOWN"}, "SUCCEEDED": {"SEND_ARMED", "SUCCEEDED"}, "FAILED": {"SEND_ARMED", "FAILED"}} {
		may := map[string]string{"PREPARED": "SEND_ARMED FAILED", "SEND_ARMED": "UNKNOWN SUCCEEDED FAILED", "UNKNOWN": "SUCCEEDED FAILED"}[from]
		for _, to := range steps {
			d, _ := opened(t)
			must(t, d, everyKind(t))
			must(t, d, change(2, obligation(t, 1, 1, "PREPARED")))
			n := int64(2)
			for _, step := range way {
				must(t, d, change(int(n)+1, obligation(t, 1, n, step)))
				n++
			}
			rec := obligation(t, 1, n, to)
			if from == "UNKNOWN" {
				rec["unknown"] = "no reply"
			}
			said := maps.Clone(rec)
			if said["payload"] = "another"; from != to {
				if _, err := d.Write(ctx, change(8, said)); err == nil {
					t.Errorf("%s changes the payload", to)
				}
			}
			_, err := d.Write(ctx, change(9, rec))
			if ok := strings.Contains(may, to); ok && err != nil || !ok && !errors.Is(err, ErrStep) && (to != "PREPARED" || err == nil) { // that is only a first revision
				t.Errorf("%s after %s: %v", to, from, err)
			}
			if err == nil { // a proved outcome gives the scope back, and nothing else does
				_, err = d.Write(ctx, change(10, obligation(t, 2, 1, "PREPARED")))
				if proved := to == "SUCCEEDED" || to == "FAILED"; proved != (err == nil) {
					t.Errorf("the scope after %s: %v", to, err)
				}
			}
		}
	}
}
