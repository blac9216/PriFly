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

// Packet is everything that one job, or Pilot, is given beside its instructions.
type Packet struct {
	// JSON is the canonical encoding, whose length the size limit is held to. A field such as
	// authority.release is an object in it with a text, the reason in empty, or the names of
	// its references, such as authority.release.1, which are members of the group references.
	JSON []byte
	// Digest is the SHA-256 of JSON without its member identity.digest, which holds it.
	Digest string
	fields map[string]ResolvedInput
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

// newWork is the job that states how large its change will be before it changes a file.
const newWork = "implementer.implementation/v1"

// ForJob puts together what the job that planning bundles call name is given. Each field is
// given by its full name, such as authority.release or inputs.task.work_item. The Job's ID is
// identity.job_id: identity.job is name. A first attempt gives the field continuation, with
// the reason, in place of that whole group. A tool is given under a short name of the
// caller's, such as tools.read_record.input, which readers and reports' destinations use. The
// name that the Worker calls is in its exposed_name, and its need is required or optional. One
// that the job lacks has only a category, a purpose and the reason in unavailable. The limit
// is in bytes of JSON, so it doesn't count content that is read through a reader. The job has
// ArtifactWrite exactly if files says that its result contract asks for separate files. New
// implementation work also has io.progress, for its size statement, and the change size limit
// beside the references of its envelope, with the reason why its Work Item is an exception, and
// the size statement that counts, or why there is none.
func ForJob(ctx context.Context, name string, given map[string]Input, readers map[string]Reader, limit int, files bool) (Packet, error) {
	j, err := prompts.ForJob(name)
	if err != nil {
		return Packet{}, refuse("job", Undeclared) // err quotes the name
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
	if name == newWork {
		addReports(declared, "progress")
		add(declared, "inputs.task.implementation_envelope", "", "change_size_limit size_exception size_statement", "size_exception size_statement")
	}
	if _, first := given["continuation"]; first {
		declared["continuation"] = rule{"", true}
	} else {
		add(declared, "continuation", "checkpoints evidence current_subject",
			"completed_work unresolved_requests remaining_allowance changes", "evidence unresolved_requests changes")
	}
	tools := append(slices.DeleteFunc(j.Tools, func(kind string) bool { return kind == "ArtifactWrite" }), "ContextRead")
	if files {
		tools = append(tools, "ArtifactWrite")
	}
	return assemble(ctx, declared, given, readers, limit, tools, true, map[string]string{"role": j.Role.Name, "job": j.Name,
		"shared_text": j.Shared.Name, "job_text": j.Module.Name})
}

// pilotTools holds the kinds of tool that the document names for Pilot.
var pilotTools = words("session_registration orientation query intake_write work_request action_preparation status")

// ForPilot puts together what Pilot is given, in the same way. Pilot may lack a kind of tool
// if it is named as unavailable. For the items in inputs.attention it is told the parts of their
// questions, what waits for them, their age and their Owner Actions, or why there are none.
func ForPilot(ctx context.Context, given map[string]Input, readers map[string]Reader, limit int) (Packet, error) {
	declared := pilotInputs()
	add(declared, "identity", "", "session factory", "")
	add(declared, "authority", "", "permissions", "")
	addReports(declared, "registration orientation status")
	parts := "question owner_actions waiting_work age"
	add(declared, "inputs.attention", "question owner_actions", "waiting_work age", parts)
	return assemble(ctx, declared, given, readers, limit, pilotTools, false, map[string]string{"pilot_text": prompts.ForPilot().Text.Name})
}

// assemble resolves and encodes the declared fields and the tools of the given categories,
// each of which must be there, if needed is set, or be named. It adds fixed to the identity.
func assemble(ctx context.Context, declared map[string]rule, given map[string]Input, readers map[string]Reader, limit int,
	categories []string, needed bool, fixed map[string]string) (Packet, error) {
	if limit <= 0 {
		return Packet{}, refuse("limit", NoLimit)
	}
	if err := addTools(declared, given); err != nil {
		return Packet{}, err
	}
	fields, err := resolveInputs(ctx, declared, given, readers)
	if err == nil {
		err = checkTools(fields, categories, needed)
	}
	if err != nil {
		return Packet{}, err
	}
	references := map[string]any{}
	top := map[string]any{"references": references}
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
		return Packet{}, err
	}
	sum := sha256.Sum256(bare)
	digest := hex.EncodeToString(sum[:])
	put(top, "identity.digest.text", digest)
	full, err := store.Canonical(top)
	if err != nil {
		return Packet{}, err
	}
	if len(full) > limit {
		return Packet{}, refuse("limit", TooLarge)
	}
	return Packet{full, digest, fields}, nil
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
