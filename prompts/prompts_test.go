package prompts

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// mapping is each supported job's role text and job text. The document does not state it.
var mapping = map[string][2]string{
	"implementer.implementation/v1":           {"role.implementer/v2", "implement.new/v3"},
	"implementer.current-correction/v1":       {"role.implementer/v2", "implement.current-correction/v2"},
	"reviewer.implementation/v1":              {"role.reviewer/v2", "review.candidate/v2"},
	"rebaser.semantic-conflict-correction/v1": {"role.rebaser/v2", "rebase.resolve-conflict/v2"},
	"validator.target-execution/v1":           {"role.validator/v2", "validate.targets/v2"},
}

func document(t *testing.T) []string {
	t.Helper()
	doc, err := os.ReadFile("../docs/reference/worker-prompts.md")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(doc), "\n")
}

// after returns the lines that follow the one heading or bold label naming name, up to
// the next heading or label.
func after(t *testing.T, name string) []string {
	t.Helper()
	label := func(l string) bool { return strings.HasPrefix(l, "#") || strings.HasPrefix(l, "**`") }
	var found [][]string
	lines := document(t)
	for i, l := range lines {
		if label(l) && strings.Contains(l, "`"+name+"`") {
			rest := lines[i+1:]
			if end := slices.IndexFunc(rest, label); end >= 0 {
				rest = rest[:end]
			}
			found = append(found, rest)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the document has %d sections for %s, want 1", len(found), name)
	}
	return found[0]
}

// quoted returns every quoted line of name's section, without the quote marks.
func quoted(t *testing.T, name string) string {
	t.Helper()
	var out []string
	for _, l := range after(t, name) {
		if q, ok := strings.CutPrefix(l, ">"); ok {
			out = append(out, strings.TrimPrefix(q, " "))
		}
	}
	return strings.Join(out, "\n")
}

// rows returns the cells of every job row, by job name.
func rows(t *testing.T) map[string][]string {
	t.Helper()
	jobRow := regexp.MustCompile("^\\| `([a-z]+\\.[a-z-]+/v[0-9]+)` \\| ")
	out := map[string][]string{}
	for _, l := range document(t) {
		m := jobRow.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		cells := strings.Split(strings.Trim(l, "| "), " | ")
		if len(cells) != 5 || out[m[1]] != nil {
			t.Fatalf("row of %s has %d cells or is repeated", m[1], len(cells))
		}
		out[m[1]] = cells
	}
	if len(out) != 35 {
		t.Fatalf("read %d job rows, want the document's 35", len(out))
	}
	return out
}

func equal[T string | []string](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

// TestJobsMatchDocument compares each job's texts, inputs and tool categories with
// worker-prompts.md, and its text names with the mapping above.
func TestJobsMatchDocument(t *testing.T) {
	table := rows(t)
	for name, want := range mapping {
		j, err := ForJob(name)
		if err != nil {
			t.Error(err)
			continue
		}
		equal(t, name+" names", []string{j.Name, j.Shared.Name, j.Role.Name, j.Module.Name},
			[]string{name, "worker-contract/v2", want[0], want[1]})
		equal(t, name+" shared text", j.Shared.Body, quoted(t, "worker-contract/v2")+"\n")
		equal(t, name+" role text", j.Role.Body, quoted(t, want[0])+"\n")
		row := table[want[1]]
		if row == nil {
			t.Fatalf("the document has no row for %s", want[1])
		}
		equal(t, name+" inputs", j.Inputs, strings.Split(strings.Trim(row[1], "`"), "`, `"))
		equal(t, name+" tools", j.Tools, strings.Split(row[2], "; "))
		equal(t, name+" job text", j.Module.Body, row[3]+"\n")
	}
}

// TestPilotMatchesDocument compares Pilot's text and context names with its section.
func TestPilotMatchesDocument(t *testing.T) {
	const name = "pilot-intake-and-release/v3"
	p := ForPilot()
	equal(t, "name", p.Text.Name, name)
	equal(t, "text", p.Text.Body, quoted(t, name)+"\n")
	var names []string
	for _, l := range after(t, name) {
		if strings.HasPrefix(l, "| `") {
			cell, _, _ := strings.Cut(l[2:], " | ")
			names = append(names, strings.Split(strings.Trim(cell, "`"), "`, `")...)
		}
	}
	equal(t, "context", p.Context, names)
}

// TestJobsAreTheBundleSet reads the job set internal/bundle supports from its source,
// because the package does not export it.
func TestJobsAreTheBundleSet(t *testing.T) {
	src, err := os.ReadFile("../internal/bundle/bundle.go")
	if err != nil {
		t.Fatal(err)
	}
	sets := regexp.MustCompile(`(?m)^var jobs = \[\]string\{([^}]*)\}$`).FindAllSubmatch(src, -1)
	if len(sets) != 1 {
		t.Fatalf("found %d job sets in internal/bundle, want 1", len(sets))
	}
	var want []string
	for _, m := range regexp.MustCompile(`"([^"]*)"`).FindAllSubmatch(sets[0][1], -1) {
		want = append(want, string(m[1]))
	}
	equal(t, "jobs", Jobs(), want)
	if len(mapping) != len(want) {
		t.Errorf("the mapping has %d jobs, want %d", len(mapping), len(want))
	}
}

// TestOnlyTheseTexts holds the folder to the eleven texts that the tests above compare.
func TestOnlyTheseTexts(t *testing.T) {
	want := []string{"worker-contract.v2.md", "pilot-intake-and-release.v3.md"}
	for _, m := range mapping {
		for _, name := range m {
			want = append(want, strings.Replace(name, "/", ".", 1)+".md")
		}
	}
	slices.Sort(want)
	got, err := filepath.Glob("*.md")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "texts", got, slices.Compact(want))
}

func TestOtherNamesAreRefused(t *testing.T) {
	names := []string{"", "implementer.implementation", "implementer.implementation/v2", "implementer.implementation/v10",
		"implementer.implementation/v", "Implementer.implementation/v1", " implementer.implementation/v1",
		"implementer.implementation/v1 ", "implement.new/v1", "role.implementer/v2", "worker-contract/v2",
		"pilot-intake-and-release/v3", "pilot"}
	for name := range rows(t) {
		names = append(names, name)
	}
	for _, name := range names {
		if j, err := ForJob(name); err == nil || j.Name != "" || j.Module.Body != "" || j.Inputs != nil {
			t.Errorf("ForJob(%q) = %q, %v; want nothing and a refusal", name, j.Name, err)
		}
	}
}

// TestCallersCannotChangeTheTable changes what one lookup returned and looks again.
func TestCallersCannotChangeTheTable(t *testing.T) {
	const name = "reviewer.implementation/v1"
	first, _ := ForJob(name)
	first.Inputs[0], first.Tools[0] = "x", "x"
	ForPilot().Context[0] = "x"
	Jobs()[0] = "x"
	second, err := ForJob(name)
	if err != nil {
		t.Fatal(err)
	}
	if second.Inputs[0] == "x" || second.Tools[0] == "x" || ForPilot().Context[0] == "x" || Jobs()[0] == "x" {
		t.Error("a caller changed the table")
	}
}
