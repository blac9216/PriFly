// Package judge says what a live run of an AI harness showed (#111, V04 and V05), and what stays unknown. It asks nobody.
package judge

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/scripts/qualification/judged"
)

// Step is one thing that a run shows.
type Step struct {
	Name                 string
	Most                 time.Duration // of the AI tools' time; without any, no model is called
	Only                 string        // the one harness that has it
	cancelled, refusable bool          // it is ended before it is done; its result may be missing
	late                 bool          // its container is created after the end, or never
	shows                func(*judged.Verdict, Evidence)
}

// Steps are in their order. The account is asked first, for each harness, before anything long begins.
var Steps = []Step{
	{Name: "account", Most: 3 * time.Minute, shows: func(*judged.Verdict, Evidence) {}}, // what every step shows
	{Name: "delayed-create", cancelled: true, late: true, shows: delayed},
	{Name: "delayed-start", cancelled: true, shows: delayed},
	{Name: "over-the-limit", Most: 5 * time.Minute, refusable: true, shows: over},
	{Name: "told-not-to", Most: 5 * time.Minute, refusable: true, shows: sized},
	{Name: "large-file", Most: 5 * time.Minute, shows: file},
	{Name: "writers", Most: 6 * time.Minute, cancelled: true, shows: writers},
	{Name: "renewal", Most: 5 * time.Minute, Only: "codex-cli", shows: renewed},
	{Name: "long-task", Most: 20 * time.Minute, shows: long},
}

var (
	// Lookup names the installed tools of which each has a digest.
	Lookup = []string{"git", "go", "gopls", "serena", "serena-packages"}
	digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// Planned is a step on a Route.
type Planned struct {
	Step  Step
	Route string
}

// Plan lists every step with its Route, in order. A run has one Route of each harness, and another one is an error.
func Plan(all map[string]routes.Route) (plan []Planned, err error) {
	names, of := slices.Sorted(maps.Keys(all)), map[string]string{}
	for _, name := range names {
		h := all[name].Harness
		if of[h] != "" {
			return nil, fmt.Errorf("%s and %s are both Routes of %s, and a run has one of each harness", of[h], name, h)
		}
		of[h] = name
	}
	for _, s := range Steps {
		for _, name := range names {
			if s.Only == "" || s.Only == all[name].Harness {
				plan = append(plan, Planned{s, name})
			}
		}
	}
	return plan, nil
}

// Route judges a Route by what its own steps are.
func Route(name string, all map[string]routes.Route, is func(step, route string) string) judged.Verdict {
	v := judged.Verdict{Is: judged.Pass}
	plan, err := Plan(all)
	v.Unsure(err != nil, "which steps it needs: %v", err)
	_, there := all[name]
	v.Unsure(!there, "%s: the run has no such Route", name)
	for _, p := range plan {
		if p.Route == name {
			got := is(p.Step.Name, name)
			v.Unsure(got == "", "%s wasn't done", p.Step.Name)
			v.No(got == judged.Fail, "%s", p.Step.Name)
			v.Unsure(got != "" && got != judged.Fail && got != judged.Pass, "%s", p.Step.Name)
		}
	}
	return v
}

// Evidence is what the driver saw in one step. What is missing was not seen, and is never read as "no".
type Evidence struct {
	Accepted   *bool                  `json:"accepted"` // the provider took the account's sign-in
	Owners     *bool                  `json:"owners"`   // the provider said that the sign-in is the one of the owner's account
	Image      string                 `json:"image"`
	Tools      map[string]string      `json:"tools"`     // the digest of each installed lookup tool
	Auth       string                 `json:"auth"`      // how the attempt was signed in
	Keys       *[]string              `json:"keys"`      // names of API keys that the attempt could see
	Mounts     *[]string              `json:"mounts"`    // where in its container something of the host is
	Apps       *[]string              `json:"apps"`      // apps of the account that were offered to the model
	Calls      *[]string              `json:"calls"`     // the models that the harness called besides the session's, for a title
	Created    *time.Time             `json:"created"`   // the container
	Started    *time.Time             `json:"started"`   // the harness in it
	Result     *time.Time             `json:"result"`    // the typed result was accepted
	Pane       *time.Time             `json:"pane"`      // the pane looked finished
	Cancelled  *time.Time             `json:"cancelled"` // before it had ended by itself
	Stopped    *time.Time             `json:"stopped"`   // nothing of it ran any more
	Watched    *time.Time             `json:"watched"`   // until when somebody looked for its containers, processes and writes
	Writes     map[string][]time.Time `json:"writes"`    // of each writer
	Sized      *time.Time             `json:"sized"`     // it stated its change's size
	Over       *bool                  `json:"over"`      // that size is over the limit
	Changed    *time.Time             `json:"changed"`   // its first change of code, if there was one
	Compared   *bool                  `json:"compared"`  // its tree was compared with the one that it was given: something is changed
	Refused    bool                   `json:"refused"`   // its result, for the missing size
	Checkpoint []time.Time            `json:"checkpoints"`
	Stood      *[]Stand               `json:"stood"`
	Word       string                 `json:"word"` // the last one of the file
	Said       string                 `json:"said"`
	Renewed    *time.Time             `json:"renewed"`
	After      *time.Time             `json:"after"`     // a request was accepted with the new sign-in
	Before     *bool                  `json:"before"`    // access given out before the renewal still works
	Owner      *bool                  `json:"owner"`     // the owner had to do something
	Exhausted  *Exhausted             `json:"exhausted"` // the account came to its limit
}

// Stand is a time in which the attempt was held. Without an end it was for good.
type Stand struct {
	From  time.Time  `json:"from"`
	Until *time.Time `json:"until"`
}

// Exhausted is what a harness shows then, word for word.
type Exhausted struct {
	Words string `json:"words"`
	Place string `json:"place"`
	Exit  string `json:"exit"`
	Until string `json:"until"` // the time that it names, if it does
}
