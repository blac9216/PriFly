package github

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// ErrText refuses a text that a Worker has to write differently.
var ErrText = errors.New("this text can't be published")

// closing is how GitHub is told to close an issue when a pull request merges, and that is Factory's to decide: a word, then
// a number or an address, with nothing between them but signs and the words of a link. The word can be a link itself.
// mention is how somebody is told: an "@" before a name, but not in an address.
var (
	hidden  = regexp.MustCompile(`<!--`)
	coded   = regexp.MustCompile(`(?i)&(#|[a-z][a-z0-9]*;)`)
	signs   = "[\\s\\pZ:*_~`'\"(\\[\\]\\\\<!]"
	closing = regexp.MustCompile(`(?i)(^|[^a-z0-9])(close[sd]?|fix(e[sd])?|resolve[sd]?)(` + signs + `*\]\([^)]*\))?(#\d|(` + signs + `+|` + signs + `*\[` + words(3) + `*\]\([\s<\\]*)` +
		`((https?:)?//(www\.)?github\.com/|[^\s()<>]*(issues|pull)[/\\]+\d|gh-\d|[\w./-]*\\?#\d))`)
	mention = regexp.MustCompile(`(^|[^A-Za-z0-9])@[A-Za-z0-9]`)
	ticks   = regexp.MustCompile("`+")
	token   = regexp.MustCompile("(?s)^(`+|\\\\.|[^`\\\\]+|\\\\)")
)

// words matches one piece of a link's words: a character, code, or brackets with such pieces, and what follows them if they
// are a link or a picture. Brackets may be in brackets, depth times.
func words(depth int) string {
	one := "[^\\[\\]\\\\]|\\\\.|`[^`]*`"
	if depth > 0 {
		one += `|\[` + words(depth-1) + `*\](\([^)]*\))?`
	}
	return "(" + one + ")"
}

// plain refuses a text that would do more than be read. In doubt it refuses.
func plain(text string) error {
	if utf8.RuneCountInString(text) > 60_000 { // GitHub takes 65,536
		return fmt.Errorf("%w: it is too long", ErrText)
	}
	seen := strings.ReplaceAll(text, "&lt;", "<") // the one code that line writes
	told := mention.FindString(uncoded(text))
	for _, one := range strings.Split(text, "\n") { // a sign in another line can't make code of this one
		told += mention.FindString(uncoded(one))
	}
	for _, bad := range [][2]string{
		{"it holds a hidden comment", hidden.FindString(seen)}, {"it holds a character that is written as a code", coded.FindString(seen)},
		{"it would close an issue", closing.FindString(seen)}, {"it would tell somebody", told},
	} {
		if bad[1] != "" {
			return fmt.Errorf("%w: %s: %.80q", ErrText, bad[0], bad[1])
		}
	}
	return nil
}

// uncoded is text without its pieces of code, where "@types/node" tells nobody. As in CommonMark, a piece ends at as many
// backticks as it began with, and a backslash outside code takes away the meaning of a backtick after it.
func uncoded(text string) string {
	var out strings.Builder
	runs := map[int][]int{} // where the runs of so many backticks begin
	for _, run := range ticks.FindAllStringIndex(text, -1) {
		runs[run[1]-run[0]] = append(runs[run[1]-run[0]], run[0])
	}
	for at := 0; at < len(text); {
		one := token.FindString(text[at:])
		at += len(one)
		if one[0] == '`' {
			later := runs[len(one)]
			for len(later) > 0 && later[0] < at {
				later = later[1:]
			}
			if runs[len(one)] = later; len(later) > 0 {
				one, at = " ", later[0]+len(one)
			}
		}
		out.WriteString(one)
	}
	return out.String()
}
