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

// Input is what the caller gives for one input: references in their order, or the reason
// why there are none.
type Input struct {
	References []Reference
	Empty      string
}

// ResolvedInput is an input whose every reference was read and is the assigned content.
type ResolvedInput struct {
	References []Resolved
	Empty      string
}

func words(s string) []string { return strings.Fields(s) }

// mayBeEmpty holds the inputs that each job may be given empty, with a reason. No other may.
var mayBeEmpty = map[string][]string{
	"implementer.implementation/v1":           words("dependency_versions pr_template"),
	"implementer.current-correction/v1":       words("dependency_versions pr_template"),
	"reviewer.implementation/v1":              words("prior_reviews correction_responses finding_set"),
	"rebaser.semantic-conflict-correction/v1": words("prior_review"),
	"validator.target-execution/v1":           words("evaluations fixture_and_secret_handles"),
}

// JobInputs resolves the inputs of the job that planning bundles call name. They are given
// by their full names, such as inputs.common.governing and inputs.task.work_item. This is
// not everything that a Worker is given.
func JobInputs(ctx context.Context, name string, given map[string]Input, readers map[string]Reader) (map[string]ResolvedInput, error) {
	j, err := prompts.ForJob(name)
	if err != nil {
		return nil, refuse("job", Undeclared) // err quotes the name
	}
	empty := append(words("vocabulary repository_instructions"), mayBeEmpty[name]...)
	declared := map[string]bool{}
	for _, input := range words("governing vocabulary repository_instructions evaluations") {
		declared["inputs.common."+input] = slices.Contains(empty, input)
	}
	for _, input := range j.Inputs {
		declared["inputs.task."+input] = slices.Contains(empty, input)
	}
	return resolveInputs(ctx, declared, given, readers)
}

// PilotInputs resolves Pilot's inputs, such as inputs.orientation, the only one that may
// not be empty.
func PilotInputs(ctx context.Context, given map[string]Input, readers map[string]Reader) (map[string]ResolvedInput, error) {
	declared := map[string]bool{}
	for _, name := range prompts.ForPilot().Context {
		if strings.HasPrefix(name, "inputs.") {
			declared[name] = name != "inputs.orientation"
		}
	}
	return resolveInputs(ctx, declared, given, readers)
}

// resolveInputs checks given against declared, which says for each input whether it may be
// empty. Nothing is read unless every declared input, and no other, is given or rightly marked
// empty. Each reference is then checked in turn, after the ones before it were read.
func resolveInputs(ctx context.Context, declared map[string]bool, given map[string]Input, readers map[string]Reader) (map[string]ResolvedInput, error) {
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
		in := ResolvedInput{Empty: given[name].Empty}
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
func (in Input) flaw(mayBeEmpty bool) Reason {
	switch {
	case in.References == nil && in.Empty == "":
		return Missing
	case len(in.References) > 0 && in.Empty != "":
		return Malformed
	case len(in.References) > 0:
		return ""
	case !mayBeEmpty:
		return NotEmptiable
	case strings.TrimSpace(in.Empty) == "":
		return NoReason
	}
	return flaw(in.Empty)
}
