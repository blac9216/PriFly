package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle"
)

// TestPredictedSizes pins what is printed for a bundle whose two Work Items state
// sizes and whose Review Packages propose a phase: each fault PF-PLAN-11 names, on
// either side of the limit, with and without a release, and that an exception is
// a notice which leaves the bundle valid.
func TestPredictedSizes(t *testing.T) {
	const enabler, limit = "wi_95dbf730a48380c035df32a112c222ba", `, "change_size_limit": {"net_lines": 400, "files": 15}`
	const read = `"basis": {"code": [{"path": "p", "commit": "5555555555555555555555555555555555555555"}]}`
	span := func(high string) string { return `{"low": 0, "expected": 0, "high": ` + high + `}` }
	size := func(lines, files, rest string) string {
		return `"predicted_size": {"net_lines": ` + span(lines) + `, "files": ` + span(files) + `, ` + rest + `}, `
	}
	const long = "1844674407370955161600000"
	fits, planned := size("400", "15", read), func(id string) string { return `"basis": {"planned": ["` + id + `"]}` }
	draft := func(added, removed string) string {
		return `"rests_on": "TRIAL", "draft": {"sha256": "` + wiSHA + `", "commit": "` + strings.Repeat("5", 40) + `", "lines_added": ` + added + `, "lines_removed": ` + removed + `, "files": 1}`
	}
	waits := ownerQuestion("b", "b", `, "confirms": "a"`) // recommends another option than the one that confirming chooses
	pkg := func(phase, limit string) string {
		return `{"package_kind": "FEATURE", "inputs": [{"id": "bsl_6e73c229223db574a3c8fa28dd5a1a5a", "revision": 1, "sha256": "` + bslSHA + `"}],
			"baseline_commits": [{"repository": "r", "commit": "5555555555555555555555555555555555555555"}], "manifest": [{"path": "p", "kind": "k", "form": "SOURCE", "sha256": "` + wiSHA + `"}],
			"required_reviews": ["plan-quality/v1"], "annotations": [], "unresolved_questions": [], ` + noResults + `, "proposed_release": "` + phase + `", "question": ` + waits + limit + `}`
	}
	execution := []string{pkg("EXECUTION", limit)}
	at := func(n int, code, rest string) string {
		return fmt.Sprintf("%s $.artifacts[%d].content.%s", code, n, rest)
	}
	over := func(field, high, unit, most string) string {
		return at(0, "oversized-work-item", "predicted_size."+field+".high: Work Item \""+wiN(-1)+`" predicts up to `+high+" "+unit+", over the change size limit of "+most)
	}
	overOther := at(2, "oversized-work-item", `predicted_size.net_lines.high: Work Item "`+enabler+`" predicts up to 400 net lines, over the change size limit of 300`)
	noSize := func(n int, id string) string {
		return at(n, "missing-size", `predicted_size: Work Item "`+id+`" is proposed for execution and states no predicted size`)
	}
	noLimit := func(n int) string {
		return at(n, "missing-size-limit", "change_size_limit: a package proposed for execution states no change size limit")
	}
	noBasis := at(0, "missing-size-basis", `predicted_size.basis: Work Item "`+wiN(-1)+`" names neither the code its size was read against nor another Work Item that will create it`)
	except := `, "exception": "caf\u00e9"`
	notice := "notice: " + at(0, "size-exception", `predicted_size.exception: Work Item "`+wiN(-1)+`" names itself an exception to the change size limit: "caf\u00e9"`)
	for _, c := range []struct {
		name        string
		item, other string // the fields added to the SLICE and to the ENABLER
		packages    []string
		released    bool
		want        []string
	}{
		{"no package", "", "", nil, false, nil},
		{"an earlier phase", size("401", "16", read), "", []string{pkg("ARCHITECTURE", ""), pkg("DELIVERY_PLANNING", limit)}, false, nil},
		{"at the limit", fits, size("0", "0", planned(wiN(-1))), execution, false, nil},
		{"no size", "", "", execution, false, []string{noSize(0, wiN(-1)), noSize(2, enabler)}},
		{"no question", fits, fits, []string{strings.Replace(execution[0], `"question": `+waits+", ", "", 1)}, false, []string{strings.Replace(noQuestion, " ", " $.artifacts[5].content", 1)}},
		{"no limit", fits, size("9999", "99", read), []string{pkg("EXECUTION", "")}, false, []string{noLimit(5)}},
		{"no limit, released", fits, fits, []string{pkg("EXECUTION", "")}, true, []string{noLimit(5)}},
		{"over", size("401", "16", read), fits, execution, false, []string{over("files", "16", "files", "15"), over("net_lines", "401", "net lines", "400")}},
		{"files over, released", size("400", "16", read), fits, execution, true, []string{over("files", "16", "files", "15")}},
		{"lines over", size("401", "15", read), fits, execution, false, []string{over("net_lines", "401", "net lines", "400")}},
		{"past a machine integer", size(long+"1", "15", read), size(long+"0", "15", read), []string{pkg("EXECUTION", strings.Replace(limit, "400", long+"0", 1))}, false, []string{over("net_lines", long+"1", "net lines", long+"0"),
			"too-large $.artifacts[5].content.change_size_limit.net_lines: want at most 1000000, got " + long + "0"}},
		{"over the lowest limit", size("401", "15", read), size("400", "9", read), []string{pkg("EXECUTION", strings.Replace(limit, "15", "9", 1)), pkg("EXECUTION", strings.Replace(limit, "400", "300", 1)), pkg("EXECUTION", strings.Replace(limit, "400", "1000", 1)), pkg("EXECUTION", "")}, false,
			[]string{over("files", "15", "files", "9"), over("net_lines", "401", "net lines", "300"), overOther, noLimit(8)}},
		{"no basis", size("1", "1", `"basis": {}`), fits, execution, false, []string{noBasis}},
		{"basis only a draft", size("1", "1", `"basis": {`+draft("1", "0")+`}`), fits, execution, false, []string{noBasis}},
		{"one draft, a part in each", size("0", "9", read[:len(read)-1]+`, `+draft("20", "305")+`}`), size("50", "3", read[:len(read)-1]+`, `+draft("50", "0")+`}`), execution, false, nil},
		{"basis only itself", size("1", "1", planned(wiN(-1)+`", "`+wiN(-1))), fits, execution, false, []string{noBasis}},
		{"basis itself and more", size("1", "1", planned(wiN(-1)+`", "`+enabler)), size("1", "1", strings.Replace(planned(enabler), "{", "{"+read[len(`"basis": {`):len(read)-1]+", ", 1)), execution, false, nil},
		{"basis another and itself", size("1", "1", planned(enabler+`", "`+wiN(-1))), fits, execution, false, nil},
		{"unresolved basis", size("1", "1", planned(enabler+`", "`+wiN(99))), fits, execution, false,
			[]string{at(0, "unresolved-work-item", `predicted_size.basis.planned[1]: no WorkItem/v1 artifact in this bundle has ID "`+wiN(99)+`"`)}},
		{"range out of order", strings.Replace(fits, `"low": 0`, `"low": 401`, 2), fits, execution, false,
			[]string{at(0, "unordered-range", "predicted_size.files: want low <= expected <= high, got 401, 0 and 15"),
				at(0, "unordered-range", "predicted_size.net_lines: want low <= expected <= high, got 401, 0 and 400")}},
		{"exception", size("401", "16", read+except), fits, execution, false, []string{notice}},
		{"exception without a basis", size("401", "16", except[2:]), fits, execution, false, []string{noBasis, notice}},
		{"invalid ends", size("1234.5", `"12345"`, read), fits, execution, false,
			[]string{at(0, "invalid-count", `predicted_size.files.high: want integer >= 0, got "12345"`), at(0, "invalid-count", "predicted_size.net_lines.high: want integer >= 0, got 1234.5")}},
		{"invalid limit", size("-1", `"x"`, read), size("401", "16", read), []string{pkg("EXECUTION", `, "change_size_limit": {"net_lines": 0, "files": null}`)}, false,
			[]string{at(0, "invalid-count", `predicted_size.files.high: want integer >= 0, got "x"`), at(0, "invalid-count", "predicted_size.net_lines.high: want integer >= 0, got -1"),
				at(5, "invalid-count", "change_size_limit.files: want integer >= 1, got null"), at(5, "invalid-count", "change_size_limit.net_lines: want integer >= 1, got 0")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := bundleCopy(t, "valid")
			err := errors.Join(insertIn(dir, "work-item.json", c.item), insertIn(dir, "enabler.json", c.other), estimated(dir), addArtifacts(dir, "rpk", "ReviewPackage/v1", c.packages...), addArtifacts(dir, "ecr", "EstimateCorrection/v1", noResultsFile))
			if c.released {
				err = errors.Join(err, addArtifacts(dir, "rel", "PhaseRelease/v1", `{"package": {"id": "rpk_`+strings.Repeat("0", 32)+`", "revision": 1, "sha256": "`+fmt.Sprintf("%x", sha256.Sum256([]byte(c.packages[0])))+`"},
					"planning_record": {"id": "plr_11111111111111111111111111111111", "revision": 1}, "authorized_phase": "EXECUTION", "scope": "s", "budget": {"attempts": 1, "worker_minutes": 1}, "limitations": [], "baselines": [],
					"confirmation": {"confirmed_by": "o", "confirmed_at": "2026-01-02T03:04:05Z", "locator": "l"}}`))
			}
			if err != nil {
				t.Fatal(err)
			}
			inspectLines(t, dir, c.want...)
		})
	}
}

// inspectLines pins the lines printed for dir, as text and as JSON, and what they
// make of the result: only a line that is no notice refuses it.
func inspectLines(t *testing.T, dir string, lines ...string) {
	t.Helper()
	refused := 0
	for _, line := range lines {
		if !strings.HasPrefix(line, "notice: ") {
			refused++
		}
	}
	code, result := 1, fmt.Sprintf("result: invalid diagnostics=%d (nothing staged or started)", refused)
	if refused == 0 {
		manifest, _ := os.ReadFile(dir + "/bundle.json")
		code, result = 0, fmt.Sprintf("result: ok manifest_sha256=%x (nothing staged or started)", sha256.Sum256(manifest))
	}
	want := strings.Join(append(lines, result), "\n")
	var stdout, asJSON, stderr bytes.Buffer
	got, gotJSON := run([]string{"bundle", "inspect", dir}, &stdout, &stderr), run([]string{"bundle", "inspect", "--json", dir}, &asJSON, &stderr)
	if got != code || stdout.String() != want+"\n" || stderr.Len() > 0 {
		t.Errorf("exit=%d stdout:\n%s\nstderr: %q; want exit %d:\n%s", got, stdout.String(), stderr.String(), code, want)
	}
	if text := strings.Join(textOf(t, asJSON.Bytes()), "\n"); gotJSON != code || text != want {
		t.Errorf("--json: exit=%d, as text:\n%s\nwant exit %d:\n%s", gotJSON, text, code, want)
	}
}

// insertIn adds fields to the start of dir's artifact file name and declares its new digest.
func insertIn(dir, name, fields string) error {
	b, err := os.ReadFile(dir + "/artifacts/" + name)
	if err != nil {
		return err
	}
	next := bytes.Replace(b, []byte("{"), []byte("{"+fields), 1)
	return errors.Join(os.WriteFile(dir+"/artifacts/"+name, next, 0o644), replaceIn(dir, fmt.Sprintf("%x", sha256.Sum256(b)), fmt.Sprintf("%x", sha256.Sum256(next))))
}

// TestSizesOfFaultyItems pins that a Work Item with no content to judge is reported
// as that alone, and one with an invalid ID is still held to its size.
func TestSizesOfFaultyItems(t *testing.T) {
	const size = `"predicted_size": {"net_lines": {"low": 0, "expected": 0, "high": 5}, "files": {"low": 0, "expected": 0, "high": 1}, "basis": {"planned": ["wi_95dbf730a48380c035df32a112c222ba", "wi_8887ffc730f707abb82bb7cb7068e914"]}}, `
	dir := bundleCopy(t, "valid")
	err := errors.Join(insertIn(dir, "work-item.json", size), insertIn(dir, "enabler.json", size),
		addItems(dir, `[]`, strings.Replace(slice(), "{", "{"+size, 1), strings.Replace(slice(), "{", "{ "+size, 1)),
		addArtifacts(dir, "rpk", "ReviewPackage/v1", `{"proposed_release": "EXECUTION", `+noResults+`, "question": `+ownerQuestion("b", "a", "")+`, "change_size_limit": {"net_lines": 4, "files": 1}}`), addArtifacts(dir, "ecr", "EstimateCorrection/v1", noResultsFile),
		os.Remove(dir+"/artifacts/wi2.json"), replaceIn(dir, `"`+wiN(1)+`"`, `"caf\u00e9"`), estimated(dir))
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	run([]string{"bundle", "inspect", dir}, &stdout, &stderr)
	got := []string{}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if !strings.Contains(line, ": required field is absent") { // of the package
			got = append(got, line)
		}
	}
	over := func(n int, id string) string {
		return fmt.Sprintf(`oversized-work-item $.artifacts[%d].content.predicted_size.net_lines.high: Work Item "%s" predicts up to 5 net lines, over the change size limit of 4`, n, id)
	}
	want := []string{over(0, wiN(-1)), over(2, "wi_95dbf730a48380c035df32a112c222ba"), "invalid-content $.artifacts[5].content: want one JSON object with unique keys and exact strings",
		over(6, ""), `invalid-id $.artifacts[6].id: want wi_<32 lowercase hex>, got "caf\u00e9"`,
		`unreadable-artifact $.artifacts[7].path: "artifacts/wi2.json" does not resolve to a file inside the bundle directory`}
	if len(got) < 2 || !slices.Equal(got[:len(got)-2], want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestExceptionsCutShort pins that a list of notices is in order and ends with an
// entry of its own once it is cut, whether or not the diagnostics are cut too, and
// that this makes complete false and refuses nothing.
func TestExceptionsCutShort(t *testing.T) {
	const read = `"basis": {"code": [{"path": "p", "commit": "5555555555555555555555555555555555555555"}]}, `
	const cut, size = "notice: incomplete-notices $: more notices were found than are listed", `"predicted_size": {"net_lines": {"low": 0, "expected": 0, "high": 9}, ` + read + `"files": {"low": 0, "expected": 0, "high": 1}}, `
	rpk, err := os.ReadFile("../../tests/fixtures/bundles/all-schemas/artifacts/rpk.json")
	inputs := regexp.MustCompile(`"inputs": \[.*?\]`).ReplaceAllString(string(rpk), `"inputs": [{"id": "`+xenID+`", "revision": 1, "sha256": "`+xenSHA+`"}]`)
	inputs = regexp.MustCompile(`"correction": .*"split_rule"`).ReplaceAllString(inputs, noResults+`, "split_rule"`)
	for _, c := range []struct {
		items      int
		basis, end string // of every item, and how the result line starts
		marks      []string
	}{
		{bundle.MaxDiagnostics, read, "result: ok ", nil},
		{bundle.MaxDiagnostics + 1, read, "result: ok ", []string{cut}},
		{bundle.MaxDiagnostics + 1, "", "result: invalid diagnostics-listed=1001 (list incomplete", []string{incomplete, cut}},
	} {
		dir, items := bundleCopy(t, "valid"), make([]string, c.items)
		for i := range items { // each its own bytes, so its own envelope
			items[i] = strings.Replace(slice(), "{", "{"+strings.Replace(size, read, c.basis+`"exception": "e", `, 1), 1) + strings.Repeat(" ", i)
		}
		if err = errors.Join(err, insertIn(dir, "work-item.json", size), insertIn(dir, "enabler.json", size), addItems(dir, items...), addArtifacts(dir, "rpk", "ReviewPackage/v1", inputs), addArtifacts(dir, "ecr", "EstimateCorrection/v1", noResultsFile)); err != nil {
			t.Fatal(err)
		}
		var text, asJSON, stderr bytes.Buffer
		run([]string{"bundle", "inspect", dir}, &text, &stderr)
		run([]string{"bundle", "inspect", "--json", dir}, &asJSON, &stderr)
		lines := textOf(t, asJSON.Bytes())
		notices := slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return !strings.HasPrefix(line, "notice: size-exception ") })
		marks := slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return !strings.Contains(line, " $: ") })
		if len(notices) != bundle.MaxDiagnostics || !slices.IsSorted(notices) || !slices.Equal(marks, c.marks) || !strings.HasPrefix(lines[len(lines)-1], c.end) || strings.Contains(asJSON.String(), `"complete":true`) != (len(marks) == 0) || text.String() != strings.Join(lines, "\n")+"\n" {
			t.Errorf("%d items: %d notices, entries at $ %q, ending %q", c.items, len(notices), marks, lines[len(lines)-1])
		}
	}
}
