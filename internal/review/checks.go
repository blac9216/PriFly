package review

import (
	"fmt"
	"slices"
	"time"

	"github.com/blac9216/PriFly/internal/results"
)

// ended is how a check went if that wasn't as it has to, or "". The review keeps it among its limits.
func (c Check) ended() string {
	if c.ExitCode == c.ExpectedExit {
		return ""
	}
	return fmt.Sprintf("check %q (%q) ended with %d, and had to with %d", c.Evidence, c.Command, c.ExitCode, c.ExpectedExit)
}

// checks says what is missing of what the Reviewer ran itself, and what keeps the candidate from being approved: something that it was
// told to run, and that failed. bad has the evidence of each check that went otherwise than it has to.
func (s Submission) checks(g Given, b results.Body, say func(string, ...any), explained func(what, text string)) (against []string, bad map[string]bool) {
	basis, ran, covered := map[string]string{}, map[string]bool{}, map[string]bool{}
	bad = map[string]bool{}
	for _, e := range b.Evidence {
		basis[e.ID] = e.Basis
	}
	for _, c := range s.Checks {
		name := fmt.Sprintf("check %q", c.Evidence)
		if basis[c.Evidence] == "" {
			say("a check names %q, which is no evidence", c.Evidence)
		} else if basis[c.Evidence] != "EXECUTED" {
			say("%s names evidence that is only %s", name, basis[c.Evidence])
		}
		if ran[c.Evidence] {
			say("%s is there twice", name)
		}
		ran[c.Evidence] = true
		if c.Commit != g.Subject.Commit {
			say("%s ran on %s, which isn't the candidate", name, c.Commit)
		}
		from, err := time.Parse(time.RFC3339Nano, c.StartedAt)
		to, err2 := time.Parse(time.RFC3339Nano, c.EndedAt)
		if err != nil || err2 != nil || to.Before(from) {
			say("%s has impossible times: %s to %s", name, c.StartedAt, c.EndedAt)
		}
		explained("what "+name+" expects", c.Expected)
		explained("what "+name+" observed", c.Observed)
		for _, what := range c.Covers {
			covered[what] = true
		}
		if len(c.Covers) > 0 && c.ExpectedExit != 0 {
			say("%s covers what has to pass, and expects %d", name, c.ExpectedExit)
		}
		if why := c.ended(); why != "" {
			bad[c.Evidence] = true
			if len(c.Covers) > 0 {
				against = append(against, why)
			}
		}
	}
	for _, what := range g.Again {
		if !covered[what] {
			say("the Reviewer has to run %q itself", what)
		}
	}
	for _, e := range b.Evidence {
		if e.Basis == "EXECUTED" && !ran[e.ID] {
			say("evidence %q was executed, and no check says what ran", e.ID)
		}
	}
	return against, bad
}

// limits are those that the review names, and each check that went otherwise than it has to.
func (s Submission) limits(named []string) []string {
	for _, c := range s.Checks {
		if why := c.ended(); why != "" && !slices.Contains(named, why) {
			named = append(named, why)
		}
	}
	return named
}
