package judge

import (
	"strings"
	"testing"

	"github.com/blac9216/PriFly/scripts/qualification/judged"
)

// Each fault is noticed by the criterion that it belongs to, with this verdict and these words.
func TestEachFaultIsNoticed(t *testing.T) {
	for _, f := range []struct {
		criterion, is, says string
		how                 func(*Run)
	}{
		{"subject", judged.Fail, "has the form", func(r *Run) { r.Schema = "v0" }},
		{"subject", judged.Unknown, "which run", func(r *Run) { r.ID = "" }},
		{"subject", judged.Unknown, "which run", func(r *Run) { r.Storage = "" }},
		{"subject", judged.Unknown, "which run", func(r *Run) { r.Commit = "main" }},
		{"subject", judged.Unknown, "litestream is not recorded; UNKNOWN: the digest of driver is", func(r *Run) { r.Programs = map[string]string{"litestream": strings.Repeat("G", 64)} }},

		{"no secret", judged.Fail, "looks like a key", func(r *Run) { r.Requests[0].Key = "AWS4-HMAC-SHA256" }},
	} {
		r := sound()
		f.how(r)
		report := judge(t, r)
		v := report.Criteria[f.criterion]
		if says := strings.Join(v.Reasons, "; "); v.Is != f.is || !strings.Contains(says, f.says) || report.Is == judged.Pass {
			t.Errorf("%s, %q: it is %s (%s), because of %.300s", f.criterion, f.says, v.Is, report.Is, says)
		}
	}
}
