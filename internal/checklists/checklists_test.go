package checklists

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// asked is what each version keeps for good: the start of its digest, and its record ID. A changed question needs a new
// version, and a new line here. The line of a version that left its document moves to "retired".
var asked = map[string]map[string]string{
	"retired": {},
	"quality-rubrics.md": {
		"acceptance-quality/v1":               "21c0f2309c64cb14 rbp_46637d396493417149e33cd587983ff9",
		"architecture-description-quality/v1": "604d0887d0f20263 rbp_3365819b74faa32a050bb8480eb20c90",
		"architecture-evaluation-quality/v1":  "5572e4d45199b982 rbp_5968e1efefc1329bb3d3793bc2cd1a91",
		"change-impact-quality/v1":            "bbe41aedd703b2bf rbp_a198946047e808bc0386c9a6f7f4629d",
		"closure-quality/v1":                  "764c8e0faee9ce9d rbp_652076e8efee6d50e776cb9f1f3dded4",
		"documentation-quality/v1":            "c4ce86c4f881a669 rbp_6f53ded8c31fa1e4ada59cd338a48965",
		"estimate-quality/v1":                 "7f3e1fc7cf8c4047 rbp_f17d7a650ba7861accedc8d1dd125a1a",
		"evidence-provenance-quality/v1":      "023f3b89050eaf5d rbp_098a758dff296feb3faaa27e2fcf22c4",
		"implementation-quality/v1":           "557e3ee31ed5cac6 rbp_26be6135a921c273526cb6e8251acc9a",
		"plan-quality/v1":                     "ab551480340fc0e4 rbp_dccf88702714c41529a0e93086e0449a",
		"product-quality-evaluation/v1":       "5712c24f8ba9781b rbp_ae245d4c792be4240943e11af01d6210",
		"quality-requirement-quality/v1":      "d297d94c31e6ad0e rbp_ccb66f23c9fe112bde792343fe7dde19",
		"requirement-quality/v1":              "8dc56dd9a885e092 rbp_56b3102bb82d5e7c9487fd00d95e2a6d",
		"review-inspection-quality/v1":        "2950ef9e861ebc3d rbp_a6ed1e159b7293cada9c8e141c9818e2",
		"risk-record-quality/v1":              "46354774296fb3c8 rbp_9a94f84a0e1c9cc79a95e0d8e4865d37",
		"security-engineering-quality/v1":     "92000ca807b0835f rbp_d08e6fcda834b01be66750474d18ca34",
		"stakeholder-need-quality/v1":         "d202e39c904aa99b rbp_fb24eab9c5350d3e60914c863b6b447b",
		"validation-plan-quality/v1":          "aacdc351e28082a8 rbp_c3c49dea56c0874e19620982bd0971df",
		"verification-plan-quality/v1":        "9037f7e321ede078 rbp_e83aaf215d94bdd9b6091ff11e648596",
	},
	"attack-profiles.md": {
		"ai-code-traps/v1":    "933637792dfa35fe rbp_aa77de97fe4ff8623f248ba98427574b",
		"candidate-probes/v1": "16f8d1272ac6bf9a rbp_3c3b07fabb5464a94081798b086f73b3",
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
		a + q + "## Next\n" + q:                 "AB-01 is in no profile",
		q:                                       "AB-01 is in no profile",
		a + q + "### B: b/v1\n" + q:             "AB-01 is in no profile", // a name that isn't marked as one
		a + q + a + "| AB-02 | b |\n":           "a/v1 twice",
		a + q + q:                               "AB-01 twice",
		a + q + "### B: `b/v1`\n" + q:           "AB-01 twice",
		a + head + "## Next\n":                  "a/v1 has no question",
		a + q + "| AB-2 | b |\n":                "line 3, in a/v1",
		a + q + "| **AB-02 | b |\n":             "line 3, in a/v1",
		a + q + "| AB-02 — x** | b |\n":         "line 3, in a/v1",
		a + q + "| AB-02 | |\n":                 "line 3, in a/v1",
		a + q + "| AB-02 |   |\n":               "line 3, in a/v1",
		a + q + "| AB-02 | b\n":                 "line 3, in a/v1",
		a + q + "AB-02 | b\n":                   "line 3, in a/v1",
		a + q + " | AB-02 | b |\n":              "line 3, in a/v1",
		a + q + "| AB-02 | b |\r\n":             "line 3, in a/v1",
		a + q + "| ID AB-02 | b |\n":            "line 3, in a/v1",
		a + "| ID AB-02 | b |\n|---|---|\n" + q: "line 2, in a/v1",
		a + head + "| ID | b |\n" + q:           "line 4, in a/v1",
		a + head + "|---|---|\n" + q:            "line 4, in a/v1",
		a + "| ID | b |":                        "line 2, in a/v1",
		a + "|---|---|\n" + q:                   "line 2, in a/v1",
		a + q + head:                            "line 3, in a/v1",
		a + q + "| | b |\n":                     "line 3, in a/v1",
	} {
		if _, err := parse("f", text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestEveryVersionKeepsItsQuestions(t *testing.T) {
	seen, ids := map[string]bool{}, map[string]bool{}
	for name, id := range IDs { // a version that is in no document any more keeps its ID too
		if !regexp.MustCompile(`^rbp_[0-9a-f]{32}$`).MatchString(id) || seen[id] {
			t.Fatalf("%s has the ID %q", name, id)
		}
		seen[id] = true
	}
	kept := map[string]string{}
	for file, want := range asked {
		got := map[string]string{}
		for name, both := range want {
			kept[name] = both[17:]
		}
		if file == "retired" {
			continue
		}
		all, err := read(file)
		if err != nil {
			t.Fatal(err)
		}
		for name, p := range all {
			got[name] = p.Digest()[:16] + " " + p.ID()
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
	if !maps.Equal(IDs, kept) {
		t.Errorf("the record IDs are %q", IDs)
	}
}
