// Package review reads what a Reviewer hands in. It doesn't say yet whether that is a complete review.
package review

import (
	"encoding/json"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/schemas/worker"
)

// Submission is the contents of a Reviewer's result, as schemas/worker/reviewer.1.json defines them. All of it is the
// Reviewer's own word.
type Submission struct {
	Subject                        Subject
	Verdict, Platform              string
	Quality, Conformance, Workflow []Judged
	Accepted                       []struct {
		Evidence string
		Revision int64
		Reason   string
	}
	Checks []Check
	Probes []Probe
	Prior  []struct {
		Finding             string
		Revision            int64
		Disposition, Reason string
	}
}

// Subject is what is reviewed: a candidate, and the pull request that shows it.
type Subject struct {
	Candidate, Commit, Tree, Base string
	PullRequest                   int64 `json:"pull_request"`
}

// Criterion is one question of a quality profile.
type Criterion struct{ Profile, Version, Criterion string }

// Judged is the answer to a criterion, an obligation or a condition: it has one of the three.
type Judged struct {
	Criterion
	Obligation, Condition, Result, Reason string
	Support
}

// Support is what an answer rests on: evidence of the Reviewer's own, stored evidence that it accepted, and its Findings.
type Support struct{ Evidence, Accepted, Findings []string }

// Check is something that the Reviewer ran.
type Check struct {
	Evidence, Command, Commit, Expected, Observed string
	StartedAt                                     string `json:"started_at"`
	EndedAt                                       string `json:"ended_at"`
	ExitCode                                      int64  `json:"exit_code"`
	ExpectedExit                                  int64  `json:"expected_exit"`
	Covers                                        []string
}

// Attack is one probe of an attack profile.
type Attack struct {
	Profile, Version, Probe string
	ProbeVersion            string `json:"probe_version"`
}

// Probe is what became of an attack.
type Probe struct {
	Attack
	Outcome, Coverage, Reason string
	Support
	Inspected, Limitations []string
}

// Register adds the Reviewer's contents schema to r, for job.
func Register(r *results.Registry, job string) error {
	schema, err := worker.Files.ReadFile("reviewer.1.json")
	if err != nil {
		return err
	}
	return r.Register(job, schema, false)
}

// Read reads a Reviewer's result. That it can be read says nothing of whether the review is complete.
func Read(r *results.Registry, p results.Promise, m attempts.Message) (s Submission, b results.Body, err error) {
	read, err := r.Parse(p, m)
	if err == nil {
		err = json.Unmarshal(read.Contents, &s)
	}
	return s, read.Body, err
}
