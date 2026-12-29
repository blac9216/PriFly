// Package candidate says what an Implementer's result lacks. Only a complete one can go to review.
package candidate

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/schemas/worker"
)

// Submission is the contents of an Implementer's result, as schemas/worker/implementer.1.json defines them. All of it is
// the Implementer's own word.
type Submission struct {
	Candidate struct {
		Commit, Tree, Base string
		Paths              []string
	}
	Outcomes []struct {
		Key, Status, How string
		Checks           []string // local IDs of evidence
	}
	Checks      []Check
	Skipped     []struct{ Check, Reason string }
	Platform    string
	TestChanges []string `json:"test_changes"`
	Deviations  []string
	Draft       struct {
		Title, Problem, Change, Risk, Rollback string
		Validation, Documentation, Related     []string
	}
}

// Check is something that was run. Control is the same check where it had to fail.
type Check struct {
	Evidence, Command, Commit, Expected, Observed string
	StartedAt                                     string `json:"started_at"`
	EndedAt                                       string `json:"ended_at"`
	ExitCode                                      int64  `json:"exit_code"`
	Control                                       *struct {
		How, Observed string
		ExitCode      int64 `json:"exit_code"`
	}
}

// Register adds the Implementer's contents schema to r, for job.
func Register(r *results.Registry, job string) error {
	schema, err := worker.Files.ReadFile("implementer.1.json")
	if err != nil {
		return err
	}
	return r.Register(job, schema, false)
}

// Complete reads an Implementer's result, and names what keeps it from being complete by itself. required has the keys of
// its Work Item's Required Outcomes. A result that the reader refuses gets only the reason. Of any other, what was read is
// returned too, complete or not.
func Complete(r *results.Registry, p results.Promise, m attempts.Message, required []string) (s Submission, b results.Body, missing []string) {
	read, err := r.Parse(p, m)
	if err == nil {
		err = json.Unmarshal(read.Contents, &s)
	}
	if err != nil {
		return s, read.Body, []string{"the result can't be read: " + err.Error()}
	}
	return s, read.Body, s.missing(required, read.Evidence)
}

func (s Submission) missing(required []string, evidence []results.Evidence) (out []string) {
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if len(s.Checks) == 0 {
		say("nothing was run")
	}
	checks := map[string]bool{}
	for _, c := range s.Checks {
		name := fmt.Sprintf("check %q", c.Evidence)
		if checks[c.Evidence] {
			say("%s is there twice", name)
		}
		checks[c.Evidence] = true
		if !slices.ContainsFunc(evidence, func(e results.Evidence) bool { return e.ID == c.Evidence && e.Basis == "EXECUTED" }) {
			say("%s names no evidence that was executed", name)
		}
	}
	said := map[string]bool{}
	for _, o := range s.Outcomes {
		name := fmt.Sprintf("outcome %q", o.Key)
		if said[o.Key] {
			say("%s is there twice", name)
		}
		said[o.Key] = true
		if !slices.Contains(required, o.Key) {
			say("%s is none of the Work Item's", name)
		}
		for _, id := range o.Checks {
			if !checks[id] {
				say("%s names %q, which is no check", name, id)
			}
		}
		if o.Status == "NOT_MET" {
			say("%s is not met: %s", name, o.How)
		} else if o.Status == "MET" && len(o.Checks) == 0 {
			say("no check shows %s", name)
		}
	}
	for _, key := range required {
		if !said[key] {
			say("nothing is said of outcome %q", key)
		}
	}
	return out
}
