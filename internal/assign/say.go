//go:build linux

// Package assign fills in what a Worker is told of its job, all of it from saved records, the repository's commit and the
// chosen Route. Whatever isn't saved yet stops the start: nothing here is made up or left out.
package assign

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/internal/workspaces"
)

// The jobs that can be assigned, by the names that planning bundles use.
const (
	newWork = "implementer.implementation/v1"
	correct = "implementer.current-correction/v1"
	rebase  = "rebaser.semantic-conflict-correction/v1"
	review  = "reviewer.implementation/v1"
)

// filling is one packet. The first error stays.
type filling struct {
	ctx   context.Context
	v     *store.View
	exact func(ctx context.Context, v *store.View, r store.Ref) ([]byte, bool, error)
	given map[string]packets.Input
	err   error
}

func (f *filling) text(field, format string, args ...any) {
	if len(args) > 0 {
		format = fmt.Sprintf(format, args...)
	}
	f.given[field] = packets.Input{Text: format}
}

func (f *filling) none(field, why string) { f.given[field] = packets.Input{Empty: why} }

// refer adds references to a field.
func (f *filling) refer(field string, refs ...packets.Reference) {
	in := f.given[field]
	in.References = append(in.References, refs...)
	f.given[field] = in
}

// records adds the exact revisions of saved records to a field. One that isn't saved stops the start.
func (f *filling) records(field, authority string, refs ...store.Ref) {
	for _, r := range refs {
		if f.err != nil {
			return
		}
		raw, found, err := f.exact(f.ctx, f.v, r)
		if err == nil && !found {
			err = fmt.Errorf("%s, revision %d, isn't saved: %w", r.ID, r.Revision, candidate.ErrNotYet)
		}
		f.err = err
		f.refer(field, about(r.Kind, r.ID, "Factory's records", authority, r.Revision, "", raw))
	}
}

// about is content that is attached, of a revision or of a commit.
func about(kind, id, source, authority string, revision int64, commit string, b []byte) packets.Reference {
	sum := sha256.Sum256(b)
	digest := hex.EncodeToString(sum[:])
	r := packets.Reference{Kind: kind, ID: id, Source: source, Authority: authority, Scope: "all of it", Commit: commit, Digest: digest,
		Attached: &packets.Content{Bytes: b, Digest: digest, Revision: commit}}
	if commit == "" {
		r.Revision = strconv.FormatInt(revision, 10)
		r.Attached.Revision = r.Revision
	}
	return r
}

func (f *filling) identity(factory, attempt string, generation int64, project map[string]any) {
	f.text("identity.factory", factory)
	f.text("identity.project", "%s, %s", candidate.ID(project), project["name"])
	f.text("identity.job_id", "job_"+strings.TrimPrefix(attempt, "att_"))
	f.text("identity.attempt", attempt)
	f.text("identity.run", "run_"+strings.TrimPrefix(attempt, "att_"))
	f.text("identity.generation", strconv.FormatInt(generation, 10))
	f.text("identity.snapshot", "published sequence %d", f.v.Sequence())
}

// list says each of a record's entries on a line of its own.
func list[T any](rec map[string]any, field string, say func(T) string) string {
	var out []string
	all, _ := rec[field].([]any)
	for _, one := range all {
		if is, ok := one.(T); ok {
			out = append(out, "- "+say(is))
		}
	}
	return strings.Join(out, "\n")
}

// deliver says what each job hands in.
var deliver = map[string]string{
	newWork: "One commit in the workspace, on top of what you found there, and a result that names it, with its evidence and a complete PR Draft.",
	correct: "One commit in the workspace on top of the current candidate, and a result that names it, answers each Finding, and has the evidence and the updated PR Draft.",
	rebase:  "One merge commit in the workspace that joins the target commit to the candidate, and a result that names it, with the evidence and how each conflict was settled.",
	review:  "A result with a verdict about the candidate, every answer that success_conditions asks for, and your Findings. Change nothing in the candidate.",
}

func (f *filling) assignment(item, baseline map[string]any, job string) {
	outcomes := list(item, "required_outcomes", func(o map[string]any) string { return fmt.Sprintf("%s: %s", o["key"], o["statement"]) })
	goal, _ := item["goal"].(string)
	f.text("assignment.goal", "%s\n\nRequired Outcomes:\n%s", goal, outcomes)
	f.text("assignment.scope", "This Work Item's Outcomes, inside its Implementation Envelope. The plan expects changes in:\n%s", list(item, "predicted_footprint", func(p string) string { return p }))
	f.text("assignment.exclusions", "All that the Outcomes don't need. What you find beside them is a FOLLOW_UP Finding.")
	f.text("assignment.deliverable", deliver[job])
	f.text("assignment.success_conditions", "Each Outcome is met, and shown in the way that the plan names:\n%s", list(item, "verification", func(m map[string]any) string { return fmt.Sprintf("%v: %s", m["outcomes"], m["method"]) }))
	f.text("assignment.stopping_conditions", "Stop when the result is released. Stop too, and say why in a result with the status incomplete, when an input is missing or contradicts another, or when an Outcome needs what the Implementation Envelope doesn't allow.")
	scope, _ := baseline["scope"].(string)
	f.text("assignment.parent_scope", scope)
}

// authority names the owner's release for execution that the start was given. The release in a Delivery Baseline is another
// one: planning was done under it, and it allows no work.
func (f *filling) authority(release store.Ref, writes bool, lasting time.Duration) {
	if release.Kind != "phase_release" {
		f.err = errors.Join(f.err, fmt.Errorf("no release allows this work: %w", candidate.ErrNotYet))
	}
	f.records("authority.release", "governing", release)
	if f.err == nil {
		var is struct{ Phase string }
		if err := json.Unmarshal(f.given["authority.release"].References[0].Attached.Bytes, &is); err != nil {
			f.err = fmt.Errorf("%s: %w", release.ID, err)
		} else if is.Phase != "EXECUTION" {
			f.err = fmt.Errorf("%s is a release for %s, and allows no execution: %w", release.ID, is.Phase, candidate.ErrNotYet)
		}
	}
	f.none("authority.delegation", "Nothing was delegated. The release itself allows this Work Item.")
	f.text("authority.phase", "EXECUTION, under the release that is named here.")
	may := "Read the candidate and its history, run checks on it, and send messages. You may write only outside the repository, under /tmp."
	if writes {
		may = "Read and change files in " + workspaces.TreeAt + ", commit there with Git, run checks, and send messages."
	}
	f.text("authority.allowed_actions", may+" Never push, and never change anything at a provider.")
	f.text("authority.protected_surfaces", "What the Implementation Envelope protects, and "+workspaces.GivenAt+".")
	f.text("authority.cancellation", "PriFly stops this attempt after %s, when the owner cancels it, or when its subject changes. Nothing sent after that counts.", lasting)
}

// environment says where the attempt works. continues is that another one worked in the same tree before it.
func (f *filling) environment(r routes.Route, base, head string, continues bool) {
	f.text("environment.roots", "The repository is in %s, and caches are in %s. What PriFly gave you is in %s, which nobody can write to.", workspaces.TreeAt, workspaces.CacheAt, workspaces.GivenAt)
	f.text("environment.baseline_and_head", "base %s\nhead %s", base, head)
	state := "The tree is at head, and nothing in it is changed."
	if continues {
		state = "The tree is as the attempt before this one left it: maybe with more commits than head, and with files that aren't committed. Look before you change it."
	}
	f.text("environment.expected_state", state)
	f.text("environment.output_locations", "Commit in %s. Write the files that you send under /tmp.", workspaces.TreeAt)
	f.text("environment.runtime", "%s %s with the model %s, in the image %s. Go is installed.", r.Harness, r.Version, r.Model, r.Image)
	f.none("environment.services", "This attempt has no service to call beside PriFly's own socket.")
	f.text("environment.restrictions", "You are no administrator, and have no Docker. You hold no credentials for a provider. Your home folder and /tmp end with this attempt.")
}
