// Package review says what a Reviewer's result lacks. Only a complete review can decide anything.
package review

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/schemas/worker"
)

// Submission is the contents of a Reviewer's result, as schemas/worker/reviewer.1.json defines them. All of it is the
// Reviewer's own word.
type Submission struct {
	Subject                        Subject
	Verdict, Platform              string
	Quality, Conformance, Workflow []Judged
	Accepted                       []struct {
		Evidence string
		Revision int64
		Reason   string
	}
	Checks []Check
	Probes []Probe
	Prior  []struct {
		Finding             string
		Revision            int64
		Disposition, Reason string
	}
}

// Subject is what is reviewed: a candidate, and the pull request that shows it.
type Subject struct {
	Candidate, Commit, Tree, Base string
	PullRequest                   int64 `json:"pull_request"`
}

// Criterion is one question of a quality profile.
type Criterion struct{ Profile, Version, Criterion string }

// Judged is the answer to a criterion, an obligation or a condition: it has one of the three.
type Judged struct {
	Criterion
	Obligation, Condition, Result, Reason string
	Support
}

func (j Judged) name() string {
	switch {
	case j.Obligation != "":
		return fmt.Sprintf("obligation %q", j.Obligation)
	case j.Condition != "":
		return fmt.Sprintf("condition %q", j.Condition)
	}
	return fmt.Sprintf("criterion %q of %q %q", j.Criterion.Criterion, j.Profile, j.Version)
}

// Support is what an answer rests on: evidence of the Reviewer's own, stored evidence that it accepted, and Findings, which are
// its own or earlier ones that are still open.
type Support struct{ Evidence, Accepted, Findings []string }

// Check is something that the Reviewer ran.
type Check struct {
	Evidence, Command, Commit, Expected, Observed string
	StartedAt                                     string `json:"started_at"`
	EndedAt                                       string `json:"ended_at"`
	ExitCode                                      int64  `json:"exit_code"`
	ExpectedExit                                  int64  `json:"expected_exit"`
	Covers                                        []string
}

// Attack is one probe of an attack profile.
type Attack struct {
	Profile, Version, Probe string
	ProbeVersion            string `json:"probe_version"`
}

func (a Attack) name() string {
	return fmt.Sprintf("probe %q %q of %q %q", a.Probe, a.ProbeVersion, a.Profile, a.Version)
}

// Probe is what became of an attack.
type Probe struct {
	Attack
	Outcome, Coverage, Reason string
	Support
	Inspected, Limitations []string
}

// Given is what a review has to answer, all of it and only that. Evidence is what it may accept, and Again names what the Reviewer
// has to run itself, whoever ran it before.
type Given struct {
	// Contents is the SHA-256 of its result's contents schema, in hex, as its manifest names it.
	Contents                string
	Subject                 Subject
	Quality                 []Criterion
	Obligations, Conditions []string
	Attacks                 []Attack
	Evidence, Prior         []store.Ref
	Branch                  string // of the pull request
	Again                   []string
}

// Register adds the Reviewer's contents schema to r, for job.
func Register(r *results.Registry, job string) error {
	schema, err := worker.Files.ReadFile("reviewer.1.json")
	if err != nil {
		return err
	}
	return r.Register(job, schema, false)
}

// Read reads a Reviewer's result. That it can be read says nothing of whether the review is complete.
func Read(r *results.Registry, p results.Promise, m attempts.Message) (s Submission, b results.Body, err error) {
	read, err := r.Parse(p, m)
	if err == nil {
		err = json.Unmarshal(read.Contents, &s)
	}
	return s, read.Body, err
}

// Complete reads a Reviewer's result, and names everything that keeps it from being a complete review of what was given, each
// thing once. A result that can't be read gets only the reason. Of any other, what was read is returned too, complete or not.
func Complete(r *results.Registry, p results.Promise, m attempts.Message, g Given) (s Submission, b results.Body, missing []string) {
	s, b, err := Read(r, p, m)
	if err != nil {
		return s, b, []string{"the result can't be read: " + err.Error()}
	}
	missing = s.missing(g, b)
	b.Limitations = s.limits(b.Limitations)
	return s, b, missing
}

// empty is a text that gives no reason.
var empty = regexp.MustCompile(`(?i)^[^\pL\pN]*(to[ -]?do|tbd|tbc|fixme|n[^\pL\pN]*a|not applicable|none|nothing|unknown|placeholder|(see|as) (above|below)|ok(ay)?|yes|done|pass(ed)?|fail(ed)?|fine|good|lgtm|(looks|is) (ok|fine|good)( to me)?)?[^\pL\pN]*$`)

func (s Submission) missing(g Given, b results.Body) []string {
	out, said := []string{}, map[string]bool{}
	say := func(format string, args ...any) {
		if text := fmt.Sprintf(format, args...); !said[text] {
			said[text] = true
			out = append(out, text)
		}
	}
	// names says once which of ids are not fine. A line for each would repeat a long name thousands of times.
	names := func(name, what string, ids []string, fine func(string) bool) {
		if ids = slices.DeleteFunc(slices.Clone(ids), fine); len(ids) > 0 {
			say("%s names what %s: %q", name, what, ids)
		}
	}
	explained := func(what, text string) {
		if empty.MatchString(text) {
			say("%s gives no reason: %q", what, text)
		}
	}
	if s.Subject != g.Subject {
		say("it reviewed %+v, and was given %+v", s.Subject, g.Subject)
	}
	var answers, may, asked []string // each by its name, as in what is said of it
	accepted := map[string]bool{}
	for _, a := range s.Accepted {
		accepted[a.Evidence] = true
		answers = append(answers, stored("evidence", a.Evidence, a.Revision))
		explained("accepting "+a.Evidence, a.Reason)
	}
	for _, r := range g.Evidence {
		may = append(may, stored("evidence", r.ID, r.Revision))
	}
	var against []string // what keeps it from being approved
	basis, seen, at, proposal := map[string]string{}, map[string]bool{}, map[string]string{}, map[string]string{}
	for _, e := range b.Evidence {
		basis[e.ID], seen[e.ID], at[e.ID] = e.Basis, e.Basis == "EXECUTED" || e.Basis == "READ", e.ObservedAt
	}
	for _, f := range b.Findings {
		name := fmt.Sprintf("Finding %q", f.ID)
		if blocks(f.Proposal) {
			against = append(against, name+" is a "+f.Proposal)
		}
		proposal[f.ID] = f.Proposal
		explained("the severity of "+name, f.Severity.Reason)
		names(name, "doesn't say when it was seen", f.Evidence, func(id string) bool { return at[id] != "" })
		if !slices.ContainsFunc(f.Evidence, func(id string) bool { return seen[id] }) {
			say("%s rests on nothing that the Reviewer ran or read", name)
		}
	}
	for _, f := range s.Prior { // a defect that is still there needs no second Finding
		if f.Disposition == "UNRESOLVED" {
			proposal[f.Finding] = "CURRENT_CORRECTION"
		}
	}
	// shown says whether something that was seen or accepted is in on, and names what can't be there.
	shown := func(name string, on Support) bool {
		names(name, "is no evidence", on.Evidence, func(id string) bool { return basis[id] != "" })
		names(name, "is only assumed or supplied", on.Evidence, func(id string) bool { return basis[id] != "ASSUMED" && basis[id] != "SUPPLIED" })
		names(name, "it didn't accept", on.Accepted, func(id string) bool { return accepted[id] })
		names(name, "is no Finding of its own, and no open one", on.Findings, func(id string) bool { return proposal[id] != "" })
		return slices.ContainsFunc(on.Evidence, func(id string) bool { return seen[id] }) || slices.ContainsFunc(on.Accepted, func(id string) bool { return accepted[id] })
	}
	failed, bad := s.checks(g, b, say, explained)
	against = append(against, failed...)
	for _, j := range slices.Concat(s.Quality, s.Conformance, s.Workflow) {
		name := j.name()
		answers = append(answers, name)
		explained(name, j.Reason)
		if !shown(name, j.Support) && (j.Result == "PASS" || j.Result == "FAIL") {
			say("nothing shows that %s is %s", name, j.Result)
		} else if j.Result == "PASS" && !slices.ContainsFunc(j.Evidence, func(id string) bool { return seen[id] && !bad[id] }) && !slices.ContainsFunc(j.Accepted, func(id string) bool { return accepted[id] }) {
			say("only a check that failed shows that %s is PASS", name)
		}
		if j.Result == "FAIL" && !slices.ContainsFunc(j.Findings, func(id string) bool { return blocks(proposal[id]) }) {
			say("%s is FAIL, and no Finding asks for its correction", name)
		}
		if j.Result == "FAIL" || j.Result == "UNKNOWN" {
			against = append(against, name+" is "+j.Result)
		}
	}
	for _, p := range s.Probes {
		name := p.name()
		answers = append(answers, name)
		shown(name, p.Support)
		found := p.Outcome == "FOUND"
		if found || p.Outcome == "FOUND_NOTHING" {
			if !slices.ContainsFunc(p.Inspected, func(text string) bool { return !empty.MatchString(text) }) {
				say("%s doesn't say what was inspected", name)
			}
			if found != (len(p.Findings) > 0) {
				say("%s is %s, and names %d Findings", name, p.Outcome, len(p.Findings))
			}
			if !found {
				explained("the coverage of "+name, p.Coverage)
			}
			continue
		}
		explained(name, p.Reason)
		if p.Outcome == "NOT_PROBED" {
			against = append(against, name+" is NOT_PROBED")
		}
	}
	unresolved := false
	for _, f := range s.Prior {
		name := stored("Finding", f.Finding, f.Revision)
		answers = append(answers, name)
		explained(name, f.Reason)
		if f.Disposition == "UNRESOLVED" {
			unresolved = true
			against = append(against, name+" is UNRESOLVED")
		}
	}
	for _, c := range g.Quality {
		asked = append(asked, Judged{Criterion: c}.name())
	}
	for _, key := range g.Obligations {
		asked = append(asked, Judged{Obligation: key}.name())
	}
	for _, key := range g.Conditions {
		asked = append(asked, Judged{Condition: key}.name())
	}
	for _, a := range g.Attacks {
		asked = append(asked, a.name())
	}
	for _, r := range g.Prior {
		asked = append(asked, stored("Finding", r.ID, r.Revision))
	}
	count := map[string]int{}
	for _, name := range answers {
		if count[name]++; count[name] > 1 {
			say("%s is there twice", name)
		} else if !slices.Contains(asked, name) && !slices.Contains(may, name) {
			say("%s was not given", name)
		}
	}
	for _, name := range asked {
		if count[name] == 0 {
			say("nothing is said of %s", name)
		}
	}
	if s.Verdict == "APPROVED" {
		for _, why := range against {
			say("it can't be approved: %s", why)
		}
	} else if !unresolved && !slices.ContainsFunc(b.Findings, func(f results.Finding) bool { return blocks(f.Proposal) }) {
		say("changes are requested, and no Finding asks for one")
	}
	return out
}

func stored(what, id string, revision int64) string {
	return fmt.Sprintf("%s %s of revision %d", what, id, revision)
}

// blocks reports whether a Finding with this proposal asks for a correction, of the candidate or of its plan.
func blocks(proposal string) bool {
	return proposal == "CURRENT_CORRECTION" || proposal == "PLANNING_CHANGE"
}
