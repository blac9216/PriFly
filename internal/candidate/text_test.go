package candidate

import (
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/store"
)

func TestTheText(t *testing.T) {
	s, body, _ := complete(t, example(t))
	s.Checks[1].ExitCode = 3 // of a check that no outcome names
	s.Draft.Problem, s.Draft.Change = "The problem.", "The change."
	title, text, err := s.draft(body.Limitations).Render(store.Ref{}, s.Candidate.Commit)
	for _, want := range []string{"The problem. The change.", "O1 (MET)", "O2 (UNCHECKED)", "exit code 0", "exit code 3", "try it on two machines", "a name is needed", "that added names", "It fails where it has to", "Skipped: ", "Risk: ", "Rollback: ", "Different from the Work Item: ", "a limit of this change", "e2 ended with 3, and no outcome names it"} {
		if err != nil || title != s.Draft.Title || !strings.Contains(text, want) {
			t.Errorf("%q has no %q: %v\n%s", title, want, err, text)
		}
	}
}
