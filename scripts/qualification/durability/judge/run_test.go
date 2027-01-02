package judge

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/scripts/qualification/judged"
)

var zero = time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)

func at(minutes float64) time.Time { return zero.Add(time.Duration(minutes * float64(time.Minute))) }

// sound is the evidence of a made-up run in which everything went as it must.
func sound() *Run {
	return &Run{Schema: Schema, ID: "prifly-963-a", Commit: strings.Repeat("a1", 20), Storage: R2, Until: at(60), Allowed: Amount{7<<20 + 20, 6}, Evidence: Amount{1 << 20, 1},
		Programs: map[string]string{"litestream": strings.Repeat("b2", 32), "driver": strings.Repeat("c3", 32)},
		Requests: []Request{
			{at(1), "litestream", "PUT", "db/0000/1.ltx", []string{}, []string{"Content-Type"}, 6 << 20, 200},
			{at(2), "factory", "PUT", "x", []string{}, []string{"If-None-Match"}, 10, 200},
			{at(3), "factory", "PUT", "x", []string{}, []string{"If-Match"}, 10, 200},
			{at(4), "factory", "GET", "x", []string{}, []string{"Range"}, 0, 206},
			{at(5), "factory", "GET", "", []string{"list-type", "continuation-token"}, []string{}, 0, 200},
		},
	}
}

func judge(t *testing.T, evidence any) Report {
	t.Helper()
	b, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Judge(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestASoundRunPasses(t *testing.T) {
	r := judge(t, sound())
	if r.Is != judged.Pass || len(r.Criteria) != 2 || r.Run != "prifly-963-a" || r.Label == judged.Local {
		t.Errorf("%+v", r)
	}
	local := sound()
	local.Storage = "stand-in"
	if r := judge(t, local); r.Is != judged.Pass || r.Label != judged.Local {
		t.Errorf("a stand-in: %s, %s", r.Is, r.Label)
	}
}
