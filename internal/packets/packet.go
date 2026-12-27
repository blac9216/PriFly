package packets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/prompts"
)

// Packet is everything one job, or Pilot, is given beside its instructions.
type Packet struct {
	// Groups holds every group but references, by its name, such as inputs.common,
	// io.result or tools. and a tool's exposed name.
	Groups     map[string]map[string]Value
	References map[string]Resolved
	// JSON is the packet's canonical encoding, whose length the size limit is held to.
	JSON []byte
}

// callable is the tool group. A tool that the job lacks is named with the reason instead.
var callable = group{
	refs:    words("input output"),
	text:    words("category purpose effects invocation errors"),
	instead: "unavailable", keep: words("category purpose"),
}

// route is the group of one kind of report: its schema, an example, where it goes (a
// tool's name or an absolute path) and the receipt to expect.
var route = group{refs: words("schema example"), text: words("destination receipt")}

// reports holds the kinds of report whose routes every Worker has.
var reports = words("result context_request blocker submission_status contract_error")

// pilotTools holds the kinds of tool that Pilot's table names. Each must be given or be
// named as unavailable.
var pilotTools = words("session_registration orientation query intake_write work_request action_preparation status")

// ForJob builds the packet of the job that planning bundles call name. The groups given are
// identity, assignment, authority, inputs.common, inputs.task, environment, continuation,
// io.<report> and tools.<exposed name>. The references group is made from the others.
func ForJob(ctx context.Context, name string, given map[string]Fields, readers map[string]Reader, limit int) (Packet, error) {
	j, err := prompts.ForJob(name)
	if err != nil {
		return Packet{}, refuse("job", Undeclared)
	}
	declared := jobInputs(j)
	declared["identity"] = group{text: words("factory project attempt run generation snapshot")}
	declared["assignment"] = group{
		refs:  words("subject"),
		text:  words("goal scope exclusions deliverable success_conditions stopping_conditions parent_scope"),
		empty: words("exclusions parent_scope"),
	}
	declared["authority"] = group{
		refs:  words("release delegation"),
		text:  words("phase allowed_actions protected_surfaces execution_allowance cancellation"),
		empty: words("delegation protected_surfaces"),
	}
	environment := group{
		refs:  words("dependency_manifests"),
		text:  words("roots baseline_and_head expected_state output_locations runtime services restrictions"),
		empty: words("dependency_manifests services"),
	}
	if !slices.Contains(j.Tools, "RepositoryWrite") {
		environment.empty = append(environment.empty, "roots", "baseline_and_head", "expected_state")
	}
	declared["environment"] = environment
	declared["continuation"] = group{
		refs:    words("checkpoints evidence current_subject"),
		text:    words("completed_work unresolved_requests remaining_allowance changes"),
		empty:   words("evidence unresolved_requests changes"),
		instead: "none",
	}
	for _, report := range reports {
		declared["io."+report] = route
	}
	return build(ctx, declared, given, readers, limit, append(j.Tools, "ContextRead"), false, map[string]string{
		"role": j.Role.Name, "job": j.Name, "shared_text": j.Shared.Name, "role_text": j.Role.Name, "job_text": j.Module.Name,
	})
}

// ForPilot builds Pilot's packet. The groups given are identity, authority, inputs,
// io.registration, io.orientation, io.status and tools.<exposed name>.
func ForPilot(ctx context.Context, given map[string]Fields, readers map[string]Reader, limit int) (Packet, error) {
	declared := pilotInputs()
	declared["identity"] = group{text: words("session factory")}
	declared["authority"] = group{text: words("permissions")}
	declared["io.status"] = route
	done := route // both may have been completed already
	done.instead = "none"
	declared["io.registration"], declared["io.orientation"] = done, done
	return build(ctx, declared, given, readers, limit, pilotTools, true, map[string]string{"text": prompts.ForPilot().Text.Name})
}

// build checks and encodes one packet. categories holds the kinds of tool it must have, and
// mayLack whether one that is named as unavailable is enough.
func build(ctx context.Context, declared map[string]group, given map[string]Fields, readers map[string]Reader, limit int,
	categories []string, mayLack bool, fixed map[string]string) (Packet, error) {
	if limit <= 0 {
		return Packet{}, refuse("packet", NoLimit)
	}
	for name := range given {
		if tool, ok := strings.CutPrefix(name, "tools."); ok {
			if !plainName.MatchString(tool) || slices.Contains(categories, tool) {
				return Packet{}, refuse(name, Unresolved)
			}
			declared[name] = callable
		}
	}
	c, err := resolve(ctx, declared, given, readers)
	if err != nil {
		return Packet{}, err
	}
	if err := c.checkTools(categories, mayLack); err != nil {
		return Packet{}, err
	}
	for name, text := range fixed {
		c.groups["identity"][name] = Value{Text: text}
	}
	c.groups["identity"]["schema_version"] = Value{Text: "1"}
	bare, err := c.encode()
	if err != nil {
		return Packet{}, err
	}
	// A packet can't hold its own digest, so this is the digest without this field.
	sum := sha256.Sum256(bare)
	c.groups["identity"]["digest"] = Value{Text: hex.EncodeToString(sum[:])}
	full, err := c.encode()
	if err != nil {
		return Packet{}, err
	}
	if len(full) > limit {
		return Packet{}, refuse("packet", TooLarge)
	}
	return Packet{c.groups, c.references, full}, nil
}

// checkTools refuses a kind of tool that is absent or not the job's, and any reader or
// destination that is not one of the tools given.
func (c contents) checkTools(categories []string, mayLack bool) error {
	given, names := map[string]bool{}, slices.Sorted(maps.Keys(c.groups))
	exists := func(tool string) bool {
		g := c.groups["tools."+tool]
		return g != nil && g["unavailable"].Empty == ""
	}
	for _, name := range names {
		if tool, ok := strings.CutPrefix(name, "tools."); ok {
			category := c.groups[name]["category"].Text
			if !slices.Contains(categories, category) {
				return refuse(name+".category", Undeclared)
			}
			given[category] = given[category] || mayLack || exists(tool)
		}
	}
	for _, category := range categories {
		if !given[category] {
			return refuse("tools."+category, Missing)
		}
	}
	for _, name := range names {
		to, ok := c.groups[name]["destination"]
		if ok && !strings.HasPrefix(to.Text, "/") && !exists(to.Text) {
			return refuse(name+".destination", Unresolved)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.references)) {
		if r := c.references[name].Reader; r != "" && !exists(r) {
			return refuse(name, Unresolved)
		}
	}
	return nil
}

// encode returns the canonical JSON of the packet, with the group a.b as member b of a.
func (c contents) encode() ([]byte, error) {
	top := map[string]any{"references": c.references}
	for name, fields := range c.groups {
		outer, inner, nested := strings.Cut(name, ".")
		if !nested {
			top[name] = fields
			continue
		}
		if top[outer] == nil {
			top[outer] = map[string]any{}
		}
		top[outer].(map[string]any)[inner] = fields
	}
	b, err := json.Marshal(top)
	if err != nil {
		return nil, err
	}
	var plain any
	if err := json.Unmarshal(b, &plain); err != nil {
		return nil, err
	}
	return store.Canonical(plain)
}
