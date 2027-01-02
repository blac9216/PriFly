package github

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/store"
)

func draft() Draft {
	return Draft{Title: "x", Summary: "x", Outcomes: []string{"x"}, Tests: []string{"x"}, Limits: []string{"x"}}
}

// TestATextThatWouldDoMore tries each text by itself, and as the title and an entry of a draft.
func TestATextThatWouldDoMore(t *testing.T) {
	for why, all := range map[string][]string{
		"it holds a hidden comment":                        {"<!-- prifly: x", "x <!---->"},
		"it is too long":                                   {strings.Repeat("é", 60_001)},
		"it holds a character that is written as a code: ": {"&#64;somebody", "&#x40;somebody", "&commat;somebody", "fixes &num;1", "fixes&nbsp;#1", "fixes&Tab;#1", "&frac12;"},
		"it would close an issue: ": {"close #1", "closes #1", "closed #1", "fix #1", "Fixes #12", "fixed #1", "resolve #1", "resolves #1", "RESOLVED: one/two#3", "closes https://github.com/one/two/issues/3",
			"closes http://www.github.com/one/two/issues/3", "fix GH-7", "closes [#12](x)", "closes [this one](https://github.com/one/two/issues/3)", "fixes `#12`", "Closes:#12", "fix **#1**", "Resolves (#1)",
			"_fixes_ #1", "fixes ~#1~", "it fixes\u00a0#1", "fixes#1", `fixes \#1`, `fixes \[#1]`, `fixes one/two\#1`, "fixes\n#1", "fixes my-org/a#1", "fixes one/a.b#1", "fixes one/a_b#1", "fixes one2/a#1",
			"closes [this one]( https://github.com/o/r/issues/3)", "closes [x](<https://github.com/o/r/issues/3>)", "closes [the [old [red]] bug](https://github.com/o/r/issues/3)", `closes [a\]b](https://github.com/o/r/issues/3)`,
			"closes [a `]` b](https://github.com/o/r/issues/3)", "closes ![x](https://github.com/o/r/issues/3)", "closes [![x](y])](https://github.com/o/r/issues/3)", "closes <https://github.com/o/r/issues/1>",
			"closes [x](//github.com/o/r)", "closes[x](http://www.github.com/o/r)", "closes [x](/o/r/issues/3)", "closes [x](../pull/3)", "[**closes**](xy) #1", "[closes] #1", "**closes** [x](https://github.com/o/r/issues/3)"},
		"it would tell somebody: ": {"@somebody", "thanks to @somebody", ".@one/team", "@Somebody", "@1body", "/@somebody", "_@somebody_", "\\`@somebody`", `\@somebody`, "``@somebody`", "`@somebody``", "x` `@somebody`", "`x\\` @somebody `y`",
			"`\n\n@somebody`", "a line that is longer than the others of this list\nx`\n`@somebody`", "`x`@somebody"},
	} {
		for _, bad := range all {
			title, entry := draft(), draft()
			title.Title, entry.Docs = bad, []string{"x", bad}
			_, _, err := title.Render(store.Ref{}, "c0de")
			_, _, err2 := entry.Render(store.Ref{}, "c0de")
			for where, err := range map[string]error{"alone": plain("fine\n" + bad), "title": err, "entry": err2} {
				if strings.Contains(bad, "\n") && where != "alone" {
					continue // it is one line there
				}
				if !errors.Is(err, ErrText) || !strings.Contains(err.Error(), ": "+why) {
					t.Errorf("%s: %.50q: %v", where, bad, err)
				}
			}
		}
	}
	for _, fine := range []string{"See #12", "`@types/node`", "`a` and `@types/node`", "``x ` @types/node``", "`x\\` and `@types/node`", "a@example.com", "A@example.com", "a1@example.com", "fix [the docs](x), see [z](https://github.com/o/r)", "fixes [a] and [b](https://github.com/o/r)", "fix the bug, see [z](https://github.com/o/r/issues/3)", "a && b; c", "x?a=1&b=2", "this fixes the thing in #12", "fixture #1", "prefix #1", "closest to #1",
		"fixes the list", "a <!-", strings.Repeat("é", 59_000)} {
		d := draft()
		d.Title, d.Docs = fine[:min(len(fine), 200)], []string{fine}
		if _, _, err := d.Render(store.Ref{}, "c0de"); err != nil {
			t.Errorf("%.50q: %v", fine, err)
		}
	}
	d := draft()
	d.Title = strings.Repeat("x", 201) // PreparePull would refuse it, after the branch is there
	if _, _, err := d.Render(store.Ref{}, "c0de"); !errors.Is(err, ErrText) {
		t.Error("a long title:", err)
	}
}

// TestATextIsReadInTime would take most of a minute for each text if every piece of code were looked for in all of the rest.
func TestATextIsReadInTime(t *testing.T) {
	for _, one := range []string{"`a ", "` ``", "closes [", "closes [a](", "["} {
		start := time.Now()
		plain(strings.Repeat(one, 57_000/len(one)))
		if took := time.Since(start); took > 10*time.Second {
			t.Errorf("%q: %v", one, took)
		}
	}
}

func TestATextHasOnlyTheDraftsParts(t *testing.T) {
	source := store.Ref{Kind: "work_item", ID: "wi_1", Revision: 3}
	d := Draft{Title: " one\n title ", Summary: "# A\n\n## Tests\n- [x] <b>all</b>", Outcomes: []string{"> ## Evidence", "", " \n", "#12 stays", "- ### x", "* #### x", "+ ##### x", "1) ###### x", "<!x <?x"}, Tests: []string{"1. # x", "##", "a < b"},
		Limits: []string{"~~~", "[x]: y", `[a\]b]: y`, "[x](y) stays", "#hash", "---", "- -", "-", "+", "***", "* * *", "_ _ _", "> ---", "1. ---", "[x] done", "-5", "- x"}}
	const want = "\\# A ## Tests - [x] &lt;b>all&lt;/b>\n\n## Outcomes\n- > \\## Evidence\n- #12 stays\n- - \\### x\n- * \\#### x\n- + \\##### x\n- 1) \\###### x\n- &lt;!x &lt;?x\n\n## Tests\n- 1. \\# x\n- \\##\n- a < b\n\n## Limits and risks\n- \\~~~\n- \\[x]: y\n- \\[a\\]b]: y\n- [x](y) stays\n- #hash\n- \\---\n- \\- -\n- \\-\n- \\+\n- \\***\n- \\* * *\n- \\_ _ _\n- \\> ---\n- 1. \\---\n- \\[x] done\n- -5\n- - x\n"
	const end = "\n---\nMade by PriFly for `wi_1` (work_item, revision 3), at c0de."
	for range 2 {
		if title, body, err := d.Render(source, "c0de"); title != "one title" || body != want+end || err != nil {
			t.Errorf("%q %v\n%s", title, err, body)
		}
	}
	d.Evidence, d.Validation, d.Docs, d.Linked, d.Summary = []string{"e"}, []string{"v"}, []string{"d"}, []string{"l"}, "``` x"
	_, body, err := d.Render(source, "c0de")
	if err != nil || !strings.HasPrefix(body, "\\``` x\n") || !strings.HasSuffix(body, "\n## To validate\n- v\n\n## Documentation\n- d\n\n## Related\n- l\n"+end) || !strings.Contains(body, "\n\n## Evidence\n- e\n\n## Limits") {
		t.Errorf("%v\n%s", err, body)
	}
	d.Summary = "---"
	if _, body, err = d.Render(source, "c0de"); err != nil || !strings.HasPrefix(body, "\\---\n") {
		t.Errorf("%v\n%s", err, body)
	}
	for i, name := range []string{"Outcomes", "Tests", "Limits and risks"} {
		for _, nothing := range [][]string{nil, {" \n"}} {
			d := draft()
			*[]*[]string{&d.Outcomes, &d.Tests, &d.Limits}[i] = nothing
			if title, body, err := d.Render(source, "c0de"); !errors.Is(err, ErrText) || !strings.Contains(err.Error(), name) || title+body != "" {
				t.Errorf("%s: %q %v", name, body, err)
			}
		}
	}
}
