package packets

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/prompts"
)

// The reasons that concern a whole input. The others are those of a reference in it.
const (
	Missing    Reason = "missing"
	Undeclared Reason = "undeclared"
	// NotEmptiable is an input marked empty where the job does not allow that, and
	// NoReason one that is empty without saying why.
	NotEmptiable Reason = "may_not_be_empty"
	NoReason     Reason = "empty_without_reason"
)

// Refusal is the error for an input that was refused. It holds the input's name and never
// its value.
type Refusal struct {
	Input  string
	Reason Reason
}

func (r *Refusal) Error() string { return "packets: " + r.Input + ": " + string(r.Reason) }

var plainName = regexp.MustCompile(`^[a-z0-9_.]{1,60}$`)

// refuse names input only if it looks like a name: an undeclared one is the caller's text.
func refuse(input string, why Reason) error {
	if !plainName.MatchString(input) {
		input = "an input whose name is not plain"
	}
	return &Refusal{input, why}
}

// Input is what the caller gives for one input or other field: references in their order, a
// text where the field holds one, or the reason why it is empty.
type Input struct {
	References []Reference
	Text       string
	Empty      string
}

// ResolvedInput is an input whose every reference was read and is the assigned content.
type ResolvedInput struct {
	References []Resolved
	Text       string
	Empty      string
}

// rule says what a field holds, "references", "text" or only the reason why it is empty, and
// whether it may be empty.
type rule struct {
	holds      string
	mayBeEmpty bool
}

func words(s string) []string { return strings.Fields(s) }

// mayBeEmpty holds the inputs that each job may be given empty, with a reason, beside
// vocabulary and repository_instructions, which every job may. No other input may be empty.
var mayBeEmpty = map[string][]string{
	"implementer.implementation/v1":           words("dependency_versions pr_template"),
	"implementer.current-correction/v1":       words("dependency_versions pr_template"),
	"reviewer.implementation/v1":              words("prior_reviews correction_responses finding_set"),
	"rebaser.semantic-conflict-correction/v1": words("prior_review"),
	"validator.target-execution/v1":           words("evaluations fixture_and_secret_handles"),
}

// jobInputs returns the rules for the inputs of j, by their full names, such as
// inputs.common.governing and inputs.task.work_item.
func jobInputs(j prompts.Job) map[string]rule {
	empty := append(words("vocabulary repository_instructions"), mayBeEmpty[j.Name]...)
	declared := map[string]rule{}
	for _, input := range words("governing vocabulary repository_instructions evaluations") {
		declared["inputs.common."+input] = rule{"references", slices.Contains(empty, input)}
	}
	for _, input := range j.Inputs {
		declared["inputs.task."+input] = rule{"references", slices.Contains(empty, input)}
	}
	return declared
}

// pilotInputs returns the rules for Pilot's inputs. Only inputs.orientation may not be empty.
func pilotInputs() map[string]rule {
	declared := map[string]rule{}
	for _, name := range prompts.ForPilot().Context {
		if strings.HasPrefix(name, "inputs.") {
			declared[name] = rule{"references", name != "inputs.orientation"}
		}
	}
	return declared
}

// resolveInputs checks given against the rules in declared. Nothing is read unless every
// declared field, and no other, is given or rightly marked empty. Each reference is then
// checked in turn, after the ones before it were read.
func resolveInputs(ctx context.Context, declared map[string]rule, given map[string]Input, readers map[string]Reader) (map[string]ResolvedInput, error) {
	for _, name := range slices.Sorted(maps.Keys(given)) {
		if _, ok := declared[name]; !ok {
			return nil, refuse(name, Undeclared)
		}
	}
	names := slices.Sorted(maps.Keys(declared))
	for _, name := range names {
		if why := given[name].flaw(declared[name]); why != "" {
			return nil, refuse(name, why)
		}
	}
	out := map[string]ResolvedInput{}
	for _, name := range names {
		in := ResolvedInput{Text: given[name].Text, Empty: given[name].Empty}
		for _, r := range given[name].References {
			resolved, why := r.resolve(ctx, readers)
			if why != "" {
				return nil, refuse(name, why)
			}
			in.References = append(in.References, resolved)
		}
		out[name] = in
	}
	return out, nil
}

// flaw says what is wrong with in before anything is read, or returns "". An input that was
// not given at all is Missing, never empty.
func (in Input) flaw(r rule) Reason {
	switch {
	case in.References == nil && in.Text == "" && in.Empty == "":
		return Missing
	case len(in.References) > 0 && (r.holds != "references" || in.Empty != ""),
		in.Text != "" && (r.holds != "text" || in.Empty != ""):
		return Malformed
	case len(in.References) > 0:
		return ""
	case in.Text != "":
		return flaw(in.Text)
	case !r.mayBeEmpty:
		return NotEmptiable
	case strings.TrimSpace(in.Empty) == "":
		return NoReason
	}
	return flaw(in.Empty)
}
