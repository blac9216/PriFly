package packets

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/prompts"
)

// Field is one named input. It holds exactly one of three things: a text, one or more
// references in their order, or the reason why it is empty.
type Field struct {
	Text       string
	References []Reference
	Empty      string
}

// Value is a field in a packet. References holds names in the packet's references.
type Value struct {
	Text       string   `json:"text,omitempty"`
	References []string `json:"references,omitempty"`
	Empty      string   `json:"empty,omitempty"`
}

// Fields holds a group's fields by name.
type Fields map[string]Field

// group says which fields a group has. Every one of them must be given.
type group struct {
	refs, text []string
	empty      []string // the fields that may be empty
	// instead, if set, names a field that stands for the whole group and gives the reason
	// for its absence. Only the fields in keep are given beside it.
	instead string
	keep    []string
}

func words(s string) []string { return strings.Fields(s) }

// mayBeEmpty holds the inputs that each job may be given empty, with a reason. The document
// leaves this to the job's descriptor; its examples are the history of a first review and
// the baseline of a new product.
var mayBeEmpty = map[string][]string{
	"implementer.implementation/v1":           words("vocabulary repository_instructions dependency_versions pr_template"),
	"implementer.current-correction/v1":       words("vocabulary repository_instructions dependency_versions pr_template"),
	"reviewer.implementation/v1":              words("vocabulary repository_instructions prior_reviews correction_responses finding_set"),
	"rebaser.semantic-conflict-correction/v1": words("vocabulary repository_instructions prior_review"),
	"validator.target-execution/v1":           words("vocabulary repository_instructions evaluations fixture_and_secret_handles"),
}

// jobInputs returns the input groups of j.
func jobInputs(j prompts.Job) map[string]group {
	return map[string]group{
		"inputs.common": {refs: words("governing vocabulary repository_instructions evaluations"), empty: mayBeEmpty[j.Name]},
		"inputs.task":   {refs: j.Inputs, empty: mayBeEmpty[j.Name]},
	}
}

// pilotInputs returns Pilot's input groups. Only the orientation may never be empty.
func pilotInputs() map[string]group {
	var names []string
	for _, c := range prompts.ForPilot().Context {
		if name, ok := strings.CutPrefix(c, "inputs."); ok {
			names = append(names, name)
		}
	}
	return map[string]group{"inputs": {refs: names, empty: words("intake project_baseline attention review_package owner_action")}}
}

// contents is what a set of groups resolved to.
type contents struct {
	groups     map[string]map[string]Value
	references map[string]Resolved
}

// resolve checks given against the declared groups and reads every reference.
func resolve(ctx context.Context, declared map[string]group, given map[string]Fields, readers map[string]Reader) (contents, error) {
	out := contents{map[string]map[string]Value{}, map[string]Resolved{}}
	for _, name := range slices.Sorted(maps.Keys(given)) {
		if _, ok := declared[name]; !ok {
			return contents{}, refuse(name, Undeclared)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if given[name] == nil {
			return contents{}, refuse(name, Missing)
		}
		if err := out.add(ctx, name, declared[name], given[name], readers); err != nil {
			return contents{}, err
		}
	}
	return out, nil
}

func (c contents) add(ctx context.Context, name string, g group, given Fields, readers map[string]Reader) error {
	only := "" // a field that must give a reason
	if _, ok := given[g.instead]; ok && g.instead != "" {
		only = g.instead
		g = group{text: append(words(only), g.keep...), empty: words(only)}
	}
	for _, field := range slices.Sorted(maps.Keys(given)) {
		if !slices.Contains(g.refs, field) && !slices.Contains(g.text, field) {
			return refuse(name+"."+field, Undeclared)
		}
	}
	c.groups[name] = map[string]Value{}
	for _, field := range slices.Concat(g.refs, g.text) {
		place, f := name+"."+field, given[field]
		v := Value{Text: f.Text, Empty: f.Empty}
		var why Reason
		switch isText := slices.Contains(g.text, field); {
		case f.Text == "" && f.References == nil && f.Empty == "":
			why = Missing
		case f.Empty != "" && (f.Text != "" || len(f.References) > 0), f.Text != "" && (!isText || field == only), len(f.References) > 0 && isText:
			why = Malformed
		case f.Text != "":
			why = flaw(f.Text)
		case len(f.References) == 0 && strings.TrimSpace(f.Empty) == "":
			why = NoReason
		case f.Empty != "" && !slices.Contains(g.empty, field):
			why = NotEmptiable
		case f.Empty != "":
			why = flaw(f.Empty)
		}
		if why != "" {
			return refuse(place, why)
		}
		for i, r := range f.References {
			resolved, why := r.resolve(ctx, readers)
			if why != "" {
				return refuse(place, why)
			}
			ref := fmt.Sprintf("%s.%d", place, i+1)
			c.references[ref] = resolved
			v.References = append(v.References, ref)
		}
		c.groups[name][field] = v
	}
	return nil
}
