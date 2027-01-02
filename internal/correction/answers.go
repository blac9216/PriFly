//go:build linux

package correction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/schemas/worker"
)

// Register adds the contents schema of a correction to r, for job: an Implementer's, and what a correction has beside it.
func Register(r *results.Registry, job string) error {
	var all, more map[string]any
	first, err := worker.Files.ReadFile("implementer.1.json")
	second, err2 := worker.Files.ReadFile("correction.1.json")
	if err := errors.Join(err, err2, json.Unmarshal(first, &all), json.Unmarshal(second, &more)); err != nil {
		return err
	}
	maps.Copy(all["properties"].(map[string]any), more["properties"].(map[string]any))
	all["required"] = append(all["required"].([]any), more["required"].([]any)...)
	all["$id"], all["description"] = more["$id"], more["description"]
	schema, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return r.Register(job, schema, false)
}

// correction is what the contents of a correction have beside an Implementer's, and the checks that it names.
type correction struct {
	Corrects string
	Answers  []struct {
		Finding     string
		Revision    int64
		Status, How string
		Checks      []string // local IDs of evidence
	}
	Checks []candidate.Check
}

// Answers names everything that a result's contents lack as an answer to what the attempt was given to correct. An attempt
// that was given nothing to correct lacks nothing here, and neither do contents that can't be read: whoever reads the whole
// result says so. It is candidate.Judge's Answers.
func Answers(ctx context.Context, v *store.View, attempt string, contents json.RawMessage) (missing []string, err error) {
	rec, err := candidate.Record(ctx, v, attempt)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(rec["inputs"])
	var given []store.Ref
	if err := errors.Join(err, json.Unmarshal(raw, &given)); err != nil {
		return nil, err
	}
	var of string
	var findings []store.Ref
	for _, r := range given {
		switch r.Kind {
		case "candidate":
			of = r.ID
		case "finding":
			findings = append(findings, r)
		}
	}
	if of == "" && len(findings) == 0 {
		return nil, nil
	}
	before, err := candidate.Record(ctx, v, of)
	if err != nil {
		return nil, fmt.Errorf("what %s was to correct: %w", attempt, err)
	}
	var said correction
	if json.Unmarshal(contents, &said) != nil {
		return nil, nil
	}
	say := func(format string, args ...any) { missing = append(missing, fmt.Sprintf(format, args...)) }
	if said.Corrects != before["commit"] {
		say("it corrects %s, and %v was given", said.Corrects, before["commit"])
	}
	answered := map[string]bool{}
	for _, a := range said.Answers {
		if !slices.Contains(findings, store.Ref{Kind: "finding", ID: a.Finding, Revision: a.Revision}) {
			say("it answers %s in revision %d, which was not given", a.Finding, a.Revision)
		}
		if answered[a.Finding] {
			say("it answers %s twice", a.Finding)
		}
		answered[a.Finding] = true
		if candidate.SaysNothing(a.How) {
			say("the answer to %s says nothing: %q", a.Finding, a.How)
		}
		for _, id := range a.Checks {
			if i := slices.IndexFunc(said.Checks, func(c candidate.Check) bool { return c.Evidence == id }); i < 0 {
				say("the answer to %s names %q, which is no check", a.Finding, id)
			} else if code := said.Checks[i].ExitCode; code != 0 {
				say("the answer to %s names check %q, which ended with %d", a.Finding, id, code)
			}
		}
		if a.Status == "FIXED" && len(a.Checks) == 0 {
			say("no check shows that %s is fixed", a.Finding)
		}
	}
	for _, f := range findings {
		if !answered[f.ID] {
			say("nothing is said of %s", f.ID)
		}
	}
	return missing, nil
}
