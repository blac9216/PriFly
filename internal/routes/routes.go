// Package routes chooses which admitted subscription a job runs on (C5), and says what keeps each other one from it. Nothing
// here can name an API key: the only way to pay is a subscription.
package routes

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/blac9216/PriFly/prompts"
)

// Account is one subscription.
type Account struct {
	Harness string `json:"harness"`
	Auth    string `json:"auth"` // only "subscription"
	// Overage says that the provider doesn't sell more than the subscription: "off", or "not offered".
	Overage string `json:"overage"`
	// Refresh is "proved" once a live test showed that several harnesses may renew the sign-in at once.
	Refresh    string `json:"refresh"`
	Concurrent int    `json:"concurrent"` // how many attempts at once
	// Until is when the sign-in ends, for a harness whose sign-in doesn't say it itself.
	Until *time.Time `json:"until,omitempty"`
}

// Route is one exact way to run a job. It never changes: with another value it is another Route.
type Route struct {
	ID       string `json:"id"` // random, drawn once by whoever admits it (D3 C2)
	Harness  string `json:"harness"`
	Version  string `json:"version"`
	Image    string `json:"image"` // its exact ID
	Model    string `json:"model"` // the exact one, no alias
	Effort   string `json:"effort"`
	Account  string `json:"account"`
	Evidence string `json:"evidence"` // the live test that admitted it
}

// Table has all Routes that the operator admitted, and for each job those that may run it, the preferred one first.
type Table struct {
	Policy   string              `json:"policy"`
	Accounts map[string]Account  `json:"accounts"`
	Routes   map[string]Route    `json:"routes"`
	Jobs     map[string][]string `json:"jobs"`
}

var (
	name    = regexp.MustCompile(`^[a-z0-9][a-zA-Z0-9.\[\]-]*$`) // as prifly-worker wants a model and an effort
	routeID = regexp.MustCompile(`^rte_[0-9a-f]{32}$`)
	alias   = regexp.MustCompile(`^(default|best|opus|sonnet|haiku|fable|opusplan)(\[.*)?$|latest`)
	image   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`) // the engine's own ID, which is all that the launcher takes
	number  = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
)

// Read reads a table. Whatever it doesn't know, or can't admit, makes it no table.
func Read(raw []byte) (t Table, err error) {
	// Version 2 refuses a name that is there twice, also in capitals, where version 1 takes the last one.
	if err := json.Unmarshal(raw, &t, json.RejectUnknownMembers(true)); err != nil {
		return Table{}, err
	}
	var bad []error
	no := func(is bool, format string, args ...any) {
		if is {
			bad = append(bad, fmt.Errorf(format, args...))
		}
	}
	no(t.Policy == "", "the policy has no name")
	for _, id := range slices.Sorted(maps.Keys(t.Accounts)) {
		a := t.Accounts[id]
		no(!name.MatchString(id), "%q can't be the name of an account", id)
		no(a.Harness != "claude-code" && a.Harness != "codex-cli", "%s: %q isn't an admitted harness", id, a.Harness)
		no(a.Auth != "subscription", "%s isn't a subscription", id)
		no(a.Overage != "off" && a.Overage != "not offered", "%s could cost more than its subscription", id)
		no(a.Refresh != "proved" && a.Refresh != "not proved", "%s doesn't say if its sign-in may be renewed by several at once", id)
		no(a.Concurrent < 1 || a.Concurrent > 1 && a.Refresh != "proved", "%s can't run %d at once", id, a.Concurrent)
	}
	seen := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(t.Routes)) {
		r := t.Routes[id]
		no(!routeID.MatchString(r.ID) || seen[r.ID], "%s has no ID of its own", id)
		seen[r.ID] = true
		a, known := t.Accounts[r.Account]
		no(!known || a.Harness != r.Harness, "%s has no account for %s", id, r.Harness)
		no(!name.MatchString(r.Model) || alias.MatchString(r.Model), "%s: %q isn't the exact name of a model", id, r.Model)
		no(!name.MatchString(r.Effort) || r.Effort == "default", "%s: %q isn't an effort", id, r.Effort)
		no(!number.MatchString(r.Version) || !image.MatchString(r.Image), "%s doesn't pin its harness", id)
		no(r.Evidence == "", "nothing admits %s", id)
	}
	for _, job := range slices.Sorted(maps.Keys(t.Jobs)) {
		may := t.Jobs[job]
		_, err := prompts.ForJob(job)
		no(err != nil, "there is no job %s", job)
		for i, id := range may {
			_, known := t.Routes[id]
			no(!known || slices.Contains(may[:i], id), "%s: %s is unknown, or there twice", job, id)
		}
	}
	return t, errors.Join(bad...)
}
