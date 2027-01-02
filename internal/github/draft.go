// Package github is what PriFly does at GitHub. It signs in as an App that is installed for one repository (C7), and makes
// the text of a pull request, and refuses one that would do more than be read.
package github

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/blac9216/PriFly/internal/store"
)

// Draft is what a pull request says of a change (schemas.md, PR Draft).
type Draft struct {
	Title, Summary                                              string
	Outcomes, Tests, Evidence, Limits, Validation, Docs, Linked []string
}

// starts finds what is no plain text at the start of a line: a heading, a block of code, the hidden definition of a link, a
// box to tick, or nothing but signs, which can be a line across the page.
// tag finds the start of HTML.
var (
	starts = regexp.MustCompile("^([\\s>+*\\d.)-]*?)(#{1,6}( |$)|```|~~~|\\[([^\\]\\\\]|\\\\.)+\\]:|\\[[ xX]\\]( |$)|[-+*_>][-+*_>\\s]*$)")
	tag    = regexp.MustCompile(`<([A-Za-z/!?])`)
)

// line makes one line of a text, which can't look like a part that the draft doesn't have.
func line(text string) string {
	return tag.ReplaceAllString(starts.ReplaceAllString(strings.Join(strings.Fields(text), " "), `$1\$2`), "&lt;$1")
}

// Render gives a pull request's title and text. The same draft always gives the same. source is what the change was made
// for. Its error is an ErrText.
func (d Draft) Render(source store.Ref, commit string) (title, body string, err error) {
	var out strings.Builder
	fmt.Fprintf(&out, "%s\n", line(d.Summary))
	for _, part := range []struct {
		name  string
		lines []string
		must  bool
	}{{"Outcomes", d.Outcomes, true}, {"Tests", d.Tests, true}, {"Evidence", d.Evidence, false}, {"Limits and risks", d.Limits, true},
		{"To validate", d.Validation, false}, {"Documentation", d.Docs, false}, {"Related", d.Linked, false}} {
		var lines strings.Builder
		for _, text := range part.lines {
			if text = line(text); text != "" {
				fmt.Fprintf(&lines, "- %s\n", text)
			}
		}
		if lines.Len() > 0 {
			fmt.Fprintf(&out, "\n## %s\n%s", part.name, &lines)
		} else if part.must {
			return "", "", fmt.Errorf("%w: it says nothing under %q", ErrText, part.name)
		}
	}
	fmt.Fprintf(&out, "\n---\nMade by PriFly for `%s` (%s, revision %d), at %s.", source.ID, source.Kind, source.Revision, commit)
	title = strings.Join(strings.Fields(d.Title), " ")
	if err := plain(title + "\n" + out.String()); err != nil {
		return "", "", err
	}
	if len(title) > 200 {
		return "", "", fmt.Errorf("%w: a title has at most 200 bytes", ErrText)
	}
	return title, out.String(), nil
}
