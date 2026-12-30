// Package prompts holds the instruction texts of the supported Worker jobs and of
// Pilot, and the table that says which texts, task inputs and tool categories each
// job uses. The texts and the table's cells are copies: their wording belongs to
// docs/reference/worker-prompts.md, and the tests compare the two.
package prompts

import (
	"embed"
	"fmt"
	"slices"
	"strings"
)

// Text is one instruction module. Body is the whole file, with its final newline.
type Text struct{ Name, Body string }

// Job is what one supported Worker job is given.
type Job struct {
	// Name is the job's name in planning bundles, such as implementer.implementation/v1.
	Name string
	// Shared, Role and Module are the job's instructions, in reading order.
	Shared, Role, Module Text
	// Inputs names the required records of the packet's inputs.task.
	Inputs []string
	// Tools holds the tool categories the job has besides ContextRead, which every
	// Worker has. A category is not a callable tool name.
	Tools []string
}

// Pilot is what the owner's conversational session is given. Pilot is not a Worker:
// it has no role or shared Worker text, and the document gives it no tool categories.
type Pilot struct {
	Text Text
	// Context names the parts of pilot_context.
	Context []string
}

//go:embed *.md
var files embed.FS

// text reads the module called name from its file: role.reviewer/v2 is
// role.reviewer.v2.md. Every call is made at package start, so a missing file
// stops the program there rather than reaching a Worker as an empty text.
func text(name string) Text {
	body, err := files.ReadFile(strings.Replace(name, "/", ".", 1) + ".md")
	if err != nil {
		panic(err)
	}
	return Text{name, string(body)}
}

var (
	shared      = text("worker-contract/v2")
	implementer = text("role.implementer/v2")
	pilot       = Pilot{
		Text: text("pilot-intake-and-release/v3"),
		Context: []string{"identity", "authority", "tools", "io", "inputs.orientation", "inputs.intake",
			"inputs.project_baseline", "inputs.attention", "inputs.review_package", "inputs.owner_action"},
	}
)

var jobs = []Job{
	{
		Name: "implementer.implementation/v1", Shared: shared, Role: implementer,
		Module: text("implement.new/v3"),
		Inputs: []string{"work_item", "design_baseline", "delivery_baseline", "implementation_envelope",
			"workspace_handoff", "verification_plan", "dependency_versions", "pr_template"},
		Tools: []string{"ProjectRead", "RepositoryWrite", "CheckRun"},
	},
	{
		Name: "implementer.current-correction/v1", Shared: shared, Role: implementer,
		Module: text("implement.current-correction/v2"),
		Inputs: []string{"work_item", "design_baseline", "delivery_baseline", "implementation_envelope",
			"workspace_handoff", "current_candidate", "prior_review", "finding_set", "prior_evidence",
			"verification_plan", "dependency_versions", "pr_template"},
		Tools: []string{"ProjectRead", "RepositoryWrite", "CheckRun"},
	},
	{
		Name: "reviewer.implementation/v1", Shared: shared, Role: text("role.reviewer/v2"),
		Module: text("review.candidate/v2"),
		Inputs: []string{"candidate", "base_and_head", "diff", "work_item", "design_baseline",
			"delivery_baseline", "pr_draft", "verification_plan", "supplied_evidence", "prior_reviews",
			"correction_responses", "finding_set", "repository_review_policy"},
		Tools: []string{"ProjectRead", "CheckRun", "ArtifactWrite"},
	},
	{
		Name: "rebaser.semantic-conflict-correction/v1", Shared: shared, Role: text("role.rebaser/v2"),
		Module: text("rebase.resolve-conflict/v2"),
		Inputs: []string{"work_item", "governing_design", "implementation_envelope", "workspace_handoff",
			"candidate", "target_commit", "conflict_inventory", "prior_review", "prior_evidence",
			"verification_plan"},
		Tools: []string{"ProjectRead", "RepositoryWrite", "CheckRun"},
	},
	{
		Name: "validator.target-execution/v1", Shared: shared, Role: text("role.validator/v2"),
		Module: text("validate.targets/v2"),
		Inputs: []string{"validation_run", "target_revisions", "integrated_version_set", "scenarios",
			"starting_environment", "fixture_and_secret_handles", "expected_results", "operator_instructions"},
		Tools: []string{"ScenarioRun", "ArtifactWrite"},
	},
}

// Jobs returns the names of the supported jobs.
func Jobs() []string {
	names := make([]string, len(jobs))
	for i, j := range jobs {
		names[i] = j.Name
	}
	return names
}

// ForJob returns the job that planning bundles call name. Any other name or version
// is refused, Pilot's and the instruction modules' own names included: there is no
// default and no nearest match. The caller may change what it gets.
func ForJob(name string) (Job, error) {
	for _, j := range jobs {
		if j.Name == name {
			j.Inputs, j.Tools = slices.Clone(j.Inputs), slices.Clone(j.Tools)
			return j, nil
		}
	}
	return Job{}, fmt.Errorf("prompts: job %+q is not supported", name)
}

// ForPilot returns what Pilot is given. The caller may change what it gets.
func ForPilot() Pilot {
	p := pilot
	p.Context = slices.Clone(p.Context)
	return p
}
