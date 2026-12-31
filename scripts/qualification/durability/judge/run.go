// Package judge says what a live run showed of the storage's own rules (#110: V03, V10 and V12), and what stays unknown.
package judge

import (
	"strings"
	"time"

	"github.com/blac9216/PriFly/scripts/qualification/judged"
)

// Schema names the form of a run's evidence. R2 is the only storage that can qualify anything.
const Schema, R2 = "prifly/qualification/durability/v1", "R2"

// Run is all that was observed in one run. Every value has to be there: one that is missing was not observed.
type Run struct {
	Schema   string            `json:"schema"`
	ID       string            `json:"run_id"`
	Commit   string            `json:"commit"`
	Storage  string            `json:"storage"`  // R2, or the name of the stand-in
	Programs map[string]string `json:"programs"` // the SHA-256 of litestream and of the program that made this
	Until    time.Time         `json:"until"`    // in the owner's word
	Allowed  Amount            `json:"allowed"`  // to this run, by the check before it (#109)
	Evidence Amount            `json:"evidence"` // what the upload of this will use, which can't be among the requests
	Requests []Request         `json:"requests"` // every one that was sent, in the order of sending
}

// Amount is what of the storage is used.
type Amount struct {
	Bytes    int64 `json:"bytes"`
	Requests int64 `json:"requests"`
}

// Request is one request that went out, as the transport told it.
type Request struct {
	At      time.Time `json:"at"`
	Client  string    `json:"client"`
	Method  string    `json:"method"`
	Key     string    `json:"key"`
	Query   []string  `json:"query"`   // the names in it
	Headers []string  `json:"headers"` // the names of all but those of the signature
	Bytes   int64     `json:"bytes"`   // of a write's body
	Status  int       `json:"status"`  // 0: no answer
}

// Report is what is known after a run.
type Report struct {
	judged.Report
	Run string `json:"run_id"`
}

// Judge judges a run's evidence.
func Judge(evidence []byte) (r Report, err error) {
	var run Run
	r.Report, err = judged.Judge(evidence, &run, func(run *Run) string {
		if run.Storage == R2 {
			return "observed on R2, which promises nothing by it"
		}
		return judged.Local
	}, []judged.Criterion[Run]{
		{Name: "subject", Needs: []string{"schema", "run_id", "commit", "storage", "programs"}, Judge: subject},
	})
	r.Run = run.ID
	return r, err
}

func subject(run *Run, v *judged.Verdict) {
	digits := func(s string, n int) bool { return len(s) == n && strings.Trim(s, "0123456789abcdef") == "" }
	v.No(run.Schema != Schema, "the evidence has the form %q", run.Schema)
	v.Unsure(run.ID == "" || run.Storage == "" || !digits(run.Commit, 40), "it doesn't say which run, storage and commit it is of")
	for _, p := range []string{"litestream", "driver"} {
		v.Unsure(!digits(run.Programs[p], 64), "the digest of %s is not recorded", p)
	}
}
