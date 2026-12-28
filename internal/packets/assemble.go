package packets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/prompts"
)

// The reasons that concern the whole.
const (
	NoLimit  Reason = "no_size_limit"
	TooLarge Reason = "over_the_size_limit"
)

// Incomplete is everything that one job, or Pilot, is given but its tools. It says so itself
// and must not be used to start a Worker.
type Incomplete struct {
	// JSON is the canonical encoding, whose length the size limit is held to. A field such as
	// authority.release is an object in it with a text, the reason in empty, or the names of
	// its references, such as authority.release.1, which are members of the group references.
	JSON []byte
	// Digest is the SHA-256 of JSON without its member identity.digest, which holds it.
	Digest string
}

// add declares the fields of one group: those that hold references, those that hold a
// text, and which of them may be empty.
func add(declared map[string]rule, group, references, texts, empty string) {
	for _, field := range words(references + " " + texts) {
		holds := "text"
		if slices.Contains(words(references), field) {
			holds = "references"
		}
		declared[group+"."+field] = rule{holds, slices.Contains(words(empty), field)}
	}
}

// addReports declares the contracts of the reports called names: the schema, an example,
// where the report goes and the receipt to expect.
func addReports(declared map[string]rule, names string) {
	for _, name := range words(names) {
		add(declared, "io."+name, "schema example", "destination receipt", "")
	}
}

// ForJob puts together what the job that planning bundles call name is given. Each field is
// given by its full name, such as authority.release or inputs.task.work_item. The Job's ID is
// identity.job_id: identity.job is name. A first attempt gives the field continuation, with
// the reason, in place of that whole group. The limit is in bytes of JSON, so it doesn't
// count content that is read through a reader.
func ForJob(ctx context.Context, name string, given map[string]Input, readers map[string]Reader, limit int) (Incomplete, error) {
	j, err := prompts.ForJob(name)
	if err != nil {
		return Incomplete{}, refuse("job", Undeclared) // err quotes the name
	}
	declared := jobInputs(j)
	add(declared, "identity", "", "factory project job_id attempt run generation snapshot", "")
	add(declared, "assignment", "subject", "goal scope exclusions deliverable success_conditions stopping_conditions parent_scope",
		"exclusions parent_scope")
	add(declared, "authority", "release delegation", "phase allowed_actions protected_surfaces execution_allowance cancellation",
		"delegation protected_surfaces")
	empty := "dependency_manifests services"
	if !slices.Contains(j.Tools, "ProjectRead") {
		empty += " roots baseline_and_head"
	}
	if !slices.Contains(j.Tools, "RepositoryWrite") {
		empty += " expected_state"
	}
	add(declared, "environment", "dependency_manifests",
		"roots baseline_and_head expected_state output_locations runtime services restrictions", empty)
	addReports(declared, "result context_request blocker submission_status contract_error")
	if _, first := given["continuation"]; first {
		declared["continuation"] = rule{"", true}
	} else {
		add(declared, "continuation", "checkpoints evidence current_subject",
			"completed_work unresolved_requests remaining_allowance changes", "evidence unresolved_requests changes")
	}
	return assemble(ctx, declared, given, readers, limit, map[string]string{"role": j.Role.Name, "job": j.Name,
		"shared_text": j.Shared.Name, "job_text": j.Module.Name})
}

// ForPilot puts together what Pilot is given, in the same way.
func ForPilot(ctx context.Context, given map[string]Input, readers map[string]Reader, limit int) (Incomplete, error) {
	declared := pilotInputs()
	add(declared, "identity", "", "session factory", "")
	add(declared, "authority", "", "permissions", "")
	addReports(declared, "registration orientation status")
	return assemble(ctx, declared, given, readers, limit, map[string]string{"pilot_text": prompts.ForPilot().Text.Name})
}

// assemble resolves and encodes the declared fields. It adds fixed to the identity.
func assemble(ctx context.Context, declared map[string]rule, given map[string]Input, readers map[string]Reader, limit int, fixed map[string]string) (Incomplete, error) {
	if limit <= 0 {
		return Incomplete{}, refuse("limit", NoLimit)
	}
	fields, err := resolveInputs(ctx, declared, given, readers)
	if err != nil {
		return Incomplete{}, err
	}
	references := map[string]any{}
	top := map[string]any{"references": references, "incomplete": "the tools are missing"}
	fixed["schema_version"] = "1"
	for name, text := range fixed {
		put(top, "identity."+name+".text", text)
	}
	for name, field := range fields {
		var used []any // store.Canonical takes no []string
		for i, r := range field.References {
			used = append(used, fmt.Sprintf("%s.%d", name, i+1))
			references[used[i].(string)] = r.encode()
		}
		switch {
		case used != nil:
			put(top, name+".references", used)
		case field.Text != "":
			put(top, name+".text", field.Text)
		default:
			put(top, name+".empty", field.Empty)
		}
	}
	bare, err := store.Canonical(top)
	if err != nil {
		return Incomplete{}, err
	}
	sum := sha256.Sum256(bare)
	digest := hex.EncodeToString(sum[:])
	put(top, "identity.digest.text", digest)
	full, err := store.Canonical(top)
	if err != nil {
		return Incomplete{}, err
	}
	if len(full) > limit {
		return Incomplete{}, refuse("limit", TooLarge)
	}
	return Incomplete{full, digest}, nil
}

// put sets the member of top called name, where a.b is the member b of the member a.
func put(top map[string]any, name string, value any) {
	outer, rest, nested := strings.Cut(name, ".")
	if !nested {
		top[name] = value
		return
	}
	if top[outer] == nil {
		top[outer] = map[string]any{}
	}
	put(top[outer].(map[string]any), rest, value)
}

// encode returns r's members. The text of attached content is there even if it is empty.
func (r Resolved) encode() map[string]any {
	m := map[string]any{"kind": r.Kind, "id": r.ID, "source": r.Source, "authority": r.Authority, "scope": r.Scope, "digest": r.Digest}
	if r.Commit != "" {
		m["commit"] = r.Commit
	} else {
		m["revision"] = r.Revision
	}
	if r.Reader != "" {
		var args map[string]any // null if there are none
		if r.Args != nil {
			args = map[string]any{}
		}
		for name, arg := range r.Args {
			args[name] = arg
		}
		m["reader"], m["arguments"] = r.Reader, args
	} else {
		m["text"] = r.Text
	}
	return m
}
