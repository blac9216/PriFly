// Package candidate says what an Implementer's result lacks. Only a complete one can go to review.
package candidate

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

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

// unproved says why a check that passed shows nothing, or "".
func (c Check) unproved() string {
	switch {
	case c.Control == nil:
		return "was never seen to fail"
	case c.Control.ExitCode == 0:
		return "did not fail where it had to"
	case slices.Equal(strings.Fields(c.Control.Observed), strings.Fields(c.Observed)):
		return "says the same when it fails"
	}
	return ""
}

// Register adds the Implementer's contents schema to r, for job.
func Register(r *results.Registry, job string) error {
	schema, err := worker.Files.ReadFile("implementer.1.json")
	if err != nil {
		return err
	}
	return r.Register(job, schema, false)
}

// Complete reads an Implementer's result, and names everything that keeps it from being complete by itself, each thing once.
// required has the keys of its Work Item's Required Outcomes. A result that the reader refuses gets only the reason. Of any
// other, what was read is returned too, complete or not.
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

// Lacks says what keeps a result that was read from being complete, but for what only Git can show.
func Lacks(r results.Result, required []string) []string {
	var s Submission
	if err := json.Unmarshal(r.Contents, &s); err != nil {
		return []string{err.Error()}
	}
	return s.missing(required, r.Evidence)
}

// empty is a text that says nothing.
var empty = regexp.MustCompile(`(?i)^[^\pL\pN]*(to[ -]?do|tbd|tbc|fixme|n[^\pL\pN]*a|not applicable|none|nothing|unknown|placeholder|(see|as) (above|below))?[^\pL\pN]*$`)

// Empty reports whether a text that has to explain something says nothing.
func Empty(text string) bool { return empty.MatchString(text) }

func (s Submission) missing(required []string, evidence []results.Evidence) []string {
	var out []string
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	explained := func(what, text string) {
		if Empty(text) {
			say("%s says nothing: %q", what, text)
		}
	}
	if len(s.Checks) == 0 {
		say("nothing was run")
	}
	checks := map[string]Check{}
	for _, c := range s.Checks {
		name := fmt.Sprintf("check %q", c.Evidence)
		if _, twice := checks[c.Evidence]; twice {
			say("%s is there twice", name)
		}
		checks[c.Evidence] = c
		if !slices.ContainsFunc(evidence, func(e results.Evidence) bool { return e.ID == c.Evidence && e.Basis == "EXECUTED" }) {
			say("%s names no evidence that was executed", name)
		}
		if c.Commit != s.Candidate.Commit {
			say("%s ran on %s, which is not the commit that is handed in", name, c.Commit)
		}
		from, err := time.Parse(time.RFC3339, c.StartedAt)
		to, err2 := time.Parse(time.RFC3339, c.EndedAt)
		if err != nil || err2 != nil || to.Before(from) {
			say("%s has impossible times: %s to %s", name, c.StartedAt, c.EndedAt)
		}
		explained("the command of "+name, c.Command)
		explained("what is expected of "+name, c.Expected)
		explained("what was observed of "+name, c.Observed)
		if c.Control != nil {
			explained("where "+name+" had to fail", c.Control.How)
			explained("what was observed where "+name+" had to fail", c.Control.Observed)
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
		explained(name, o.How)
		shown, why := false, []string{}
		for _, id := range o.Checks {
			if c, ok := checks[id]; !ok {
				say("%s names %q, which is no check", name, id)
			} else if c.ExitCode != 0 { // whatever the outcome's status, and whatever else shows it
				say("%s names check %q, which ended with %d", name, id, c.ExitCode)
			} else if not := c.unproved(); not != "" {
				why = append(why, fmt.Sprintf(": check %q %s", id, not))
			} else {
				shown = true
			}
		}
		if o.Status == "NOT_MET" {
			say("%s is not met: %s", name, o.How)
		} else if o.Status == "MET" && !shown && (len(why) > 0 || len(o.Checks) == 0) { // else the reason is given already
			say("no check shows %s%s", name, strings.Join(why, ""))
		}
	}
	for _, key := range required {
		if !said[key] {
			say("nothing is said of outcome %q", key)
		}
	}
	for _, k := range s.Skipped {
		explained(fmt.Sprintf("why %q was skipped", k.Check), k.Reason)
	}
	explained("the platform", s.Platform)
	d := s.Draft
	for _, part := range [][2]string{{"title", d.Title}, {"problem", d.Problem}, {"change", d.Change}, {"risk", d.Risk}, {"rollback", d.Rollback}} {
		explained("the draft's "+part[0], part[1])
	}
	return distinct(out)
}

// limits is what a reader must know of a complete submission: what body says, each outcome that was not checked, each
// failed check, which no outcome names, and each deviation.
func (s Submission) limits(body []string) []string {
	out := slices.Clone(body)
	for _, o := range s.Outcomes {
		if o.Status == "UNCHECKED" {
			out = append(out, o.Key+" was not shown: "+o.How)
		}
	}
	for _, c := range s.Checks {
		if c.ExitCode != 0 {
			out = append(out, fmt.Sprintf("%s ended with %d, and no outcome names it: %s", c.Evidence, c.ExitCode, c.Command))
		}
	}
	for _, v := range s.Deviations {
		out = append(out, "Different from the Work Item: "+v)
	}
	return distinct(out)
}

// distinct is all without repeats, and never nil: a stored record refuses both a repeat and a null.
func distinct(all []string) []string {
	out := []string{}
	for _, v := range all {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
