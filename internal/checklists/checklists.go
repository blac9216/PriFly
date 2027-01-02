// Package checklists reads the quality rubrics and the attack profiles out of the approved documents.
package checklists

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/blac9216/PriFly/docs/reference"
)

// Question is one criterion of a rubric, or one probe of an attack profile. Its text is all that its row says after the ID:
// a probe's name, and each further column after " | ".
type Question struct{ ID, Text string }

// Profile is one version of a checklist.
type Profile struct {
	Name, Version string
	Questions     []Question
}

// Digest is over everything that the profile asks. A test holds each version to its digest, so a question can't change
// without a new version.
func (p Profile) Digest() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", p))
	return hex.EncodeToString(sum[:])
}

// Text is the checklist for whoever has to answer it.
func (p Profile) Text() string {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s/%s\n", p.Name, p.Version)
	for _, q := range p.Questions {
		fmt.Fprintf(&out, "\n- %s: %s\n", q.ID, q.Text)
	}
	return out.String()
}

// ID is the record ID that stands for this version.
func (p Profile) ID() string { return IDs[p.Name+"/"+p.Version] }

// IDs has a random ID for each version, drawn once (D3 C2). A new version gets a new line, and no line changes or goes.
var IDs = map[string]string{
	"acceptance-quality/v1":               "rbp_46637d396493417149e33cd587983ff9",
	"ai-code-traps/v1":                    "rbp_aa77de97fe4ff8623f248ba98427574b",
	"architecture-description-quality/v1": "rbp_3365819b74faa32a050bb8480eb20c90",
	"architecture-evaluation-quality/v1":  "rbp_5968e1efefc1329bb3d3793bc2cd1a91",
	"candidate-probes/v1":                 "rbp_3c3b07fabb5464a94081798b086f73b3",
	"change-impact-quality/v1":            "rbp_a198946047e808bc0386c9a6f7f4629d",
	"closure-quality/v1":                  "rbp_652076e8efee6d50e776cb9f1f3dded4",
	"documentation-quality/v1":            "rbp_6f53ded8c31fa1e4ada59cd338a48965",
	"estimate-quality/v1":                 "rbp_f17d7a650ba7861accedc8d1dd125a1a",
	"evidence-provenance-quality/v1":      "rbp_098a758dff296feb3faaa27e2fcf22c4",
	"implementation-quality/v1":           "rbp_26be6135a921c273526cb6e8251acc9a",
	"plan-quality/v1":                     "rbp_dccf88702714c41529a0e93086e0449a",
	"product-quality-evaluation/v1":       "rbp_ae245d4c792be4240943e11af01d6210",
	"quality-requirement-quality/v1":      "rbp_ccb66f23c9fe112bde792343fe7dde19",
	"requirement-quality/v1":              "rbp_56b3102bb82d5e7c9487fd00d95e2a6d",
	"review-inspection-quality/v1":        "rbp_a6ed1e159b7293cada9c8e141c9818e2",
	"risk-record-quality/v1":              "rbp_9a94f84a0e1c9cc79a95e0d8e4865d37",
	"security-engineering-quality/v1":     "rbp_d08e6fcda834b01be66750474d18ca34",
	"stakeholder-need-quality/v1":         "rbp_fb24eab9c5350d3e60914c863b6b447b",
	"validation-plan-quality/v1":          "rbp_c3c49dea56c0874e19620982bd0971df",
	"verification-plan-quality/v1":        "rbp_e83aaf215d94bdd9b6091ff11e648596",
}

var (
	heading = regexp.MustCompile("^#{3,4} .*`([a-z-]+)/(v[0-9]+)`$")
	row     = regexp.MustCompile(`^\| (?:([A-Z]{2}-[0-9]{2})|\*\*([A-Z]{2}-[0-9]{2}) — ([^*|]+)\*\*) \| (\S.*) \|$`)
	head    = regexp.MustCompile(`^\| ID( and [a-z]+)? \| .*\|$`)
	rule    = regexp.MustCompile(`^\|(---\|)+$`) // stands right under a table's head
)

// read returns every profile in a document, by name and version.
func read(file string) (map[string]Profile, error) {
	raw, err := reference.Files.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return parse(file, string(raw))
}

// parse refuses a text that it can't read clearly, because a checklist must never lose a question unnoticed.
func parse(file, text string) (map[string]Profile, error) {
	out, now, seen := map[string]Profile{}, "", map[string]bool{}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if m := heading.FindStringSubmatch(line); m != nil {
			now = m[1] + "/" + m[2]
			if _, twice := out[now]; twice {
				return nil, fmt.Errorf("%s has %s twice", file, now)
			}
			out[now] = Profile{Name: m[1], Version: m[2]}
		} else if strings.HasPrefix(line, "#") {
			now = ""
		} else if m := row.FindStringSubmatch(line); m != nil {
			q := Question{ID: m[1] + m[2], Text: m[4]}
			if m[3] != "" {
				q.Text = m[3] + " | " + m[4]
			}
			p, known := out[now]
			if !known {
				return nil, fmt.Errorf("%s: %s is in no profile", file, q.ID)
			} else if seen[q.ID] {
				return nil, fmt.Errorf("%s has %s twice", file, q.ID)
			}
			seen[q.ID], p.Questions = true, append(p.Questions, q)
			out[now] = p
		} else if now != "" && strings.Contains(line, "|") {
			if len(out[now].Questions) == 0 && (head.MatchString(line) && i+1 < len(lines) && rule.MatchString(lines[i+1]) || rule.MatchString(line) && head.MatchString(lines[i-1])) {
				continue
			}
			return nil, fmt.Errorf("%s: line %d, in %s, is no question that can be read", file, i+1, now)
		}
	}
	for name, p := range out {
		if len(p.Questions) == 0 {
			return nil, fmt.Errorf("%s: %s has no question", file, name)
		}
	}
	return out, nil
}

// Of returns the named versions of quality rubrics, or of attack profiles, in this order.
func Of(attacks bool, names ...string) ([]Profile, error) {
	file := "quality-rubrics.md"
	if attacks {
		file = "attack-profiles.md"
	}
	all, err := read(file)
	if err != nil {
		return nil, err
	}
	var out []Profile
	for _, name := range names {
		p, known := all[name]
		if !known {
			return nil, fmt.Errorf("%s has no %s", file, name)
		}
		out = append(out, p)
	}
	return out, nil
}
