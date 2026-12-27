package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOutcomeObligations pins the lines printed for one Work Item whose outcomes
// name obligations their Baselines declare, lack, or leave unknown.
func TestOutcomeObligations(t *testing.T) {
	const valid = "bsl_6e73c229223db574a3c8fa28dd5a1a5a"
	dir := bundleCopy(t, "valid")
	raw, err := os.ReadFile(filepath.Join(dir, "artifacts/baseline.json"))
	if err != nil {
		t.Fatal(err)
	}
	head, rest, _ := strings.Cut(string(raw), `"obligations": [`)
	_, tail, found := strings.Cut(rest, `], `)
	if !found {
		t.Fatal("the valid Baseline has no obligations to replace")
	}
	declaring := func(obligations string) string { return head + obligations + tail }
	bsl := func(n int) string { return fmt.Sprintf("bsl_%032x", n) }
	outcomes := []string{}
	for _, o := range [][2]string{
		{valid, "AT-08"},              // [0] declared
		{valid, `caf\u00e9\u001b[2K`}, // [1] declared by no Baseline
		{valid, "fixture statement"},  // [2] a statement, not a key
		{valid, "at-08"},              // [3] another case
		{bsl(0), `caf\u00e9`},         // [4] declared second
		{bsl(0), "AT-08"},             // [5] declared by the valid Baseline only
		{bsl(1), `caf\u00e9`},         // [6] declared, in bytes shared with bsl0
		{bsl(1), "AT-08"},             // [7] as [5]
		{bsl(2), "x"},                 // [8] an empty list
		{bsl(3), "x"},                 // [9] unknown: no list
		{bsl(4), "x"},                 // [10] unknown: a list of another type
		{bsl(5), "x"},                 // [11] unknown: an item with no key
		{bsl(6), "x"},                 // [12] unknown: an item with an empty key
		{bsl(7), "x"},                 // [13] unknown: not an object
		{bsl(8), "x"},                 // [14] unknown: the first entry of the ID is an unreadable file
		{valid, "later"},              // [15] declared by the entry repeating the ID
		{wiN(-1), "x"},                // [16] an invalid ID, as bsl10's entry has
	} {
		outcomes = append(outcomes, `{"baseline": "`+o[0]+`", "obligation": "`+o[1]+`"`+stated+`}`)
	}
	declares := func(keys ...string) string {
		items := []string{}
		for _, key := range keys {
			items = append(items, `{"key": "`+key+`", "statement": "s"}`)
		}
		return declaring(`"obligations": [` + strings.Join(items, ", ") + `], `)
	}
	err = errors.Join(
		addArtifacts(dir, "bsl", "Baseline/v1", declares("a", `caf\u00e9`), declares("a", `caf\u00e9`), declares(), declaring(""), declaring(`"obligations": {}, `),
			declaring(`"obligations": [{"key": "a", "statement": "s"}, {"statement": "s"}], `), declares("a", ""), `[]`, declares("a"), declares("later"), declares("a"), declares("a")),
		os.Remove(filepath.Join(dir, "artifacts/bsl8.json")), replaceIn(dir, `"`+bsl(9)+`"`, `"`+valid+`"`), replaceIn(dir, `"`+bsl(10)+`"`, `"`+wiN(-1)+`"`), replaceIn(dir, `"`+bsl(11)+`"`, `"`+bsl(8)+`"`),
		addItems(dir, strings.Replace(slice(), traced, `"outcomes": [`+strings.Join(outcomes, ", ")+`], `+bound, 1)))
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"bundle", "inspect", dir}, &stdout, &stderr)
	at := func(n int, rest string) string { return fmt.Sprintf("$.artifacts[%d]%s", n+5, rest) } // bsl0 is $.artifacts[5]
	lacks := func(k int, id, obligation string) string {
		return "unresolved-obligation " + at(12, fmt.Sprintf(`.content.outcomes[%d].obligation: Baseline/v1 artifact "%s" declares no obligation "%s"`, k, id, obligation))
	}
	want := strings.Join([]string{
		"missing-field " + at(5, ".content.obligations[1].key: required field is absent"),
		"empty-text " + at(6, ".content.obligations[1].key: want a non-empty string"),
		"invalid-content " + at(7, ".content: want one JSON object with unique keys and exact strings"),
		"unreadable-artifact " + at(8, `.path: "artifacts/bsl8.json" does not resolve to a file inside the bundle directory`),
		"duplicate-id " + at(9, `.id: artifact ID "`+valid+`" is already declared at $.artifacts[1].id`),
		"invalid-id " + at(10, `.id: want bsl_<32 lowercase hex>, got "`+wiN(-1)+`"`),
		"duplicate-id " + at(11, `.id: artifact ID "`+bsl(8)+`" is already declared at $.artifacts[13].id`),
		lacks(15, valid, "later"),
		"invalid-id " + at(12, `.content.outcomes[16].baseline: want bsl_<32 lowercase hex>, got "`+wiN(-1)+`"`),
		lacks(1, valid, `caf\u00e9\x1b[2K`), lacks(2, valid, "fixture statement"), lacks(3, valid, "at-08"),
		lacks(5, bsl(0), "AT-08"), lacks(7, bsl(1), "AT-08"), lacks(8, bsl(2), "x"),
		"empty-list " + at(2, ".content.obligations: want 1 or more items"),
		"missing-field " + at(3, ".content.obligations: required field is absent"),
		"invalid-type " + at(4, ".content.obligations: want array"),
		"result: invalid diagnostics=18 (nothing staged or started)"}, "\n") + "\n"
	if code != 1 || stdout.String() != want || stderr.Len() > 0 {
		t.Errorf("exit=%d stdout:\n%s\nstderr: %q; want exit 1:\n%s", code, stdout.String(), stderr.String(), want)
	}
	printableASCII(t, "inspect output", stdout.String())
}
