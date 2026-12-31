package candidate

import (
	"fmt"

	"github.com/blac9216/PriFly/internal/github"
)

// draft is the pull request's text, from what the submission says and nothing else.
func (s Submission) draft(limitations []string) github.Draft {
	d := github.Draft{Title: s.Draft.Title, Summary: s.Draft.Problem + " " + s.Draft.Change, Validation: s.Draft.Validation, Docs: s.Draft.Documentation, Linked: s.Draft.Related}
	for _, o := range s.Outcomes {
		d.Outcomes = append(d.Outcomes, o.Key+" ("+o.Status+"): "+o.How)
	}
	for _, c := range s.Checks {
		text := fmt.Sprintf("%s (%s, exit code %d): %s", c.Command, c.Evidence, c.ExitCode, c.Observed)
		if c.Control != nil {
			text += " It fails where it has to: " + c.Control.How + ": " + c.Control.Observed
		}
		d.Tests = append(d.Tests, text)
	}
	for _, k := range s.Skipped {
		d.Tests = append(d.Tests, "Skipped: "+k.Check+": "+k.Reason)
	}
	d.Limits = append([]string{"Risk: " + s.Draft.Risk, "Rollback: " + s.Draft.Rollback}, s.limits(limitations)...)
	return d
}
