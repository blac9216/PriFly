package checklists

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// asked is what each version asks for good: the start of its digest. A changed question needs a new
// version, and a new line here.
var asked = map[string]map[string]string{
	"quality-rubrics.md": {
		"acceptance-quality/v1":               "21c0f2309c64cb14",
		"architecture-description-quality/v1": "604d0887d0f20263",
		"architecture-evaluation-quality/v1":  "5572e4d45199b982",
		"change-impact-quality/v1":            "bbe41aedd703b2bf",
		"closure-quality/v1":                  "764c8e0faee9ce9d",
		"documentation-quality/v1":            "c4ce86c4f881a669",
		"estimate-quality/v1":                 "7f3e1fc7cf8c4047",
		"evidence-provenance-quality/v1":      "023f3b89050eaf5d",
		"implementation-quality/v1":           "557e3ee31ed5cac6",
		"plan-quality/v1":                     "ab551480340fc0e4",
		"product-quality-evaluation/v1":       "5712c24f8ba9781b",
		"quality-requirement-quality/v1":      "d297d94c31e6ad0e",
		"requirement-quality/v1":              "8dc56dd9a885e092",
		"review-inspection-quality/v1":        "2950ef9e861ebc3d",
		"risk-record-quality/v1":              "46354774296fb3c8",
		"security-engineering-quality/v1":     "92000ca807b0835f",
		"stakeholder-need-quality/v1":         "d202e39c904aa99b",
		"validation-plan-quality/v1":          "aacdc351e28082a8",
		"verification-plan-quality/v1":        "9037f7e321ede078",
	},
	"attack-profiles.md": {
		"ai-code-traps/v1":    "933637792dfa35fe",
		"candidate-probes/v1": "16f8d1272ac6bf9a",
	},
}

func TestOnlyWhatIsThere(t *testing.T) {
	two, err := Of(true, "ai-code-traps/v1", "candidate-probes/v1")
	if err != nil || len(two) != 2 || len(two[0].Questions) != 8 || len(two[1].Questions) != 10 || two[0].Questions[7].ID != "AA-08" || two[0].ID() == two[1].ID() {
		t.Error(two, err)
	}
	if one, err := Of(false, "implementation-quality/v1"); err != nil || one[0].Name != "implementation-quality" || one[0].Version != "v1" || len(one[0].Questions) != 8 || !strings.HasPrefix(one[0].Questions[0].Text, "Was the applicable coding") {
		t.Error(one, err)
	}
	for _, name := range []string{"implementation-quality/v2", "ai-code-traps/v1", ""} {
		if _, err := Of(false, name); err == nil {
			t.Errorf("%q is there", name)
		}
	}
}

func TestATextThatIsUnclear(t *testing.T) {
	const a, q = "### A: `a/v1`\n", "| **AB-01 — x** | Is it? |\n"
	const head = "| ID | Question |\n|---|---|\n"
	if all, err := parse("f", a+"Words.\n"+head+q+"| AB-02 | And it? | Or not. |\n## Next\n| ID | b |\n| c | d |\n"); err != nil ||
		!slices.Equal(all["a/v1"].Questions, []Question{{"AB-01", "x | Is it?"}, {"AB-02", "And it? | Or not."}}) {
		t.Error(all, err)
	}
	for text, want := range map[string]string{
		a + q + "## Next\n" + q:         "AB-01 is in no profile",
		q:                               "AB-01 is in no profile",
		a + q + "### B: b/v1\n" + q:     "AB-01 is in no profile", // a name that isn't marked as one
		a + q + a + "| AB-02 | b |\n":   "a/v1 twice",
		a + q + q:                       "AB-01 twice",
		a + q + "### B: `b/v1`\n" + q:   "AB-01 twice",
		a + head + "## Next\n":          "a/v1 has no question",
		a + q + "| AB-2 | b |\n":        "line 3, in a/v1",
		a + q + "| **AB-02 | b |\n":     "line 3, in a/v1",
		a + q + "| AB-02 — x** | b |\n": "line 3, in a/v1",
		a + q + "| AB-02 | |\n":         "line 3, in a/v1",
		a + q + "| AB-02 |   |\n":       "line 3, in a/v1",
		a + q + "| AB-02 | b\n":         "line 3, in a/v1",
		a + q + "AB-02 | b\n":           "line 3, in a/v1",
		a + q + " | AB-02 | b |\n":      "line 3, in a/v1",
		a + q + "| AB-02 | b |\r\n":     "line 3, in a/v1",
		a + q + "| | b |\n":             "line 3, in a/v1",
	} {
		if _, err := parse("f", text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestEveryVersionKeepsItsQuestions(t *testing.T) {
	seen, ids := map[string]bool{}, map[string]bool{}
	for file, want := range asked {
		all, err := read(file)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for name, p := range all {
			got[name] = p.Digest()[:16]
			if id := p.ID(); !regexp.MustCompile(`^rbp_[0-9a-f]{32}$`).MatchString(id) || seen[id] {
				t.Errorf("%s has the ID %q", name, id)
			}
			seen[p.ID()] = true
			for _, q := range p.Questions {
				if ids[q.ID] {
					t.Errorf("%s is there twice", q.ID)
				}
				ids[q.ID] = true
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s: %q", file, got)
		}
	}
}
