package validation

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/schemas/worker"
)

// Job is the Validator's.
const Job = "validator.target-execution/v1"

// Submission is the contents of a Validator's result, as schemas/worker/validator.1.json defines them. All of it is the
// Validator's own word.
type Submission struct {
	Run, Platform string
	Versions      []Version
	Services      []string
	Conditions    []string `json:"external_conditions"`
	Scenarios     []Scenario
	Checks        []Check
}

// Version is the code of one repository.
type Version struct{ Repository, Commit, Tree string }

// Scenario is what was seen of one scenario of a target.
type Scenario struct {
	Target                               string
	Revision                             int64
	Scenario, Result, Reason, Workaround string
	Findings                             []string
}

// Check is something that the Validator ran for a scenario.
type Check struct {
	Evidence, Target, Scenario, Command, Expected, Observed string
	StartedAt                                               string `json:"started_at"`
	EndedAt                                                 string `json:"ended_at"`
	ExitCode                                                int64  `json:"exit_code"`
	ExpectedExit                                            int64  `json:"expected_exit"`
}

// Asked is what a run asks: with this code, each scenario of each target, by the target's ID.
type Asked struct {
	Run       string
	Versions  []Version
	Targets   []store.Ref
	Scenarios map[string][]string
}

// Register adds the Validator's contents schema to r.
func Register(r *results.Registry) error {
	schema, _ := worker.Files.ReadFile("validator.1.json") // it is embedded, and an empty one is refused
	return r.Register(Job, schema, false)
}

// Complete reads a Validator's result, and names everything that keeps it from counting for what was asked, each thing once. A
// result that can't be read gets only the reason. Of any other, what was read is returned too, complete or not.
// Nothing may use it before the second part of #717: it doesn't ask yet whether the result shows what it says.
func Complete(r *results.Registry, p results.Promise, m attempts.Message, a Asked) (s Submission, b results.Body, missing []string) {
	read, err := r.Parse(p, m)
	if err == nil {
		err = json.Unmarshal(read.Contents, &s)
	}
	if err != nil {
		return s, read.Body, []string{"the result can't be read: " + err.Error()}
	}
	return s, read.Body, s.unasked(a)
}

// about names a scenario of a target.
type about struct{ target, scenario string }

func (k about) String() string { return fmt.Sprintf("scenario %q of %s", k.scenario, k.target) }

// lacks are the things that keep a result from counting, each once.
type lacks []string

func (l *lacks) say(format string, args ...any) {
	if text := fmt.Sprintf(format, args...); !slices.Contains(*l, text) {
		*l = append(*l, text)
	}
}

// unasked is what a result says of something else than was asked, and what it leaves out.
func (s Submission) unasked(a Asked) (l lacks) {
	if s.Run != a.Run {
		l.say("it is about %s, and was given %s", s.Run, a.Run)
	}
	if len(s.Versions) != len(a.Versions) || slices.ContainsFunc(a.Versions, func(v Version) bool { return !slices.Contains(s.Versions, v) }) {
		l.say("it ran %+v, and was given %+v", s.Versions, a.Versions)
	}
	if candidate.Empty(s.Platform) {
		l.say("it doesn't say what it ran on: %q", s.Platform)
	}
	asked, order, answered := map[about]int64{}, []about{}, map[about]bool{}
	for _, t := range a.Targets {
		for _, name := range a.Scenarios[t.ID] {
			k := about{t.ID, name}
			asked[k], order = t.Revision, append(order, k)
		}
	}
	for _, one := range s.Scenarios {
		k := about{one.Target, one.Scenario}
		if answered[k] {
			l.say("%s is there twice", k)
		}
		if answered[k] = true; asked[k] != one.Revision { // 0 if it wasn't asked, and no revision is 0
			l.say("%s, revision %d, was not given", k, one.Revision)
		}
		if candidate.Empty(one.Reason) {
			l.say("%s: its reason explains nothing: %q", k, one.Reason)
		}
	}
	for _, k := range order {
		if !answered[k] {
			l.say("nothing is said of %s", k)
		}
	}
	return l
}
