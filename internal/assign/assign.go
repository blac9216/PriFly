//go:build linux

package assign

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/correction"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/review"
	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/internal/workspaces"
)

// limit is for the packet itself. A Worker reads it in parts. It has room for some 80 records beside what every job is given.
const limit = 120_000

// Filler fills in what attempts of a Work Item are given.
type Filler struct {
	Factory    string // store.DB.Factory's
	Table      routes.Table
	Generation int64
	Lasting    time.Duration
	// Plan gives the exact plan records that a step's attempt works by, the last release the one that covers its Work Item (#769), and
	// the commit of the target branch that its work is compared with: correction.Plan (#930).
	Plan func(ctx context.Context, v *store.View, s correction.Step) (refs []store.Ref, base string, err error)
	// Allowance says what is left for the Work Item (#83).
	Allowance func(ctx context.Context, v *store.View, item string) (string, error)
	Reader    review.Reader
	// Exact reads one revision of a record, as store.View.Revision does. found is false if it isn't saved.
	Exact func(ctx context.Context, v *store.View, r store.Ref) (raw []byte, found bool, err error)
	// Fixtures are the test runs of each job's instructions, by job (#111).
	Fixtures map[string]*packets.Pin
}

// Assign is routes.Equipper's.
func (a *Filler) Assign(ctx context.Context, v *store.View, attempt string, s correction.Step, c routes.Choice) (out packets.Assignment, err error) {
	if s.Job == correction.Review {
		return out, errors.New("a Reviewer isn't told of its job yet")
	}
	item, err := candidate.Record(ctx, v, s.Item)
	if err != nil {
		return out, err
	}
	refs, base, err := a.Plan(ctx, v, s)
	if err != nil {
		return out, err
	}
	head := base
	if s.Of.ID != "" {
		head = s.Of.Commit
	}
	f := &filling{ctx: ctx, v: v, exact: a.Exact, given: map[string]packets.Input{}}
	baseline, project, raw := map[string]any{}, map[string]any{}, []byte(nil)
	plan := map[string][]store.Ref{}
	for _, r := range refs {
		plan[r.Kind] = append(plan[r.Kind], r)
	}
	for to, id := range map[*map[string]any]string{&baseline: candidate.ID(item["delivery_baseline"]), &project: candidate.ID(item["project"])} {
		if *to, err = candidate.Record(ctx, v, id); err != nil {
			return out, err
		}
	}
	subject := store.Ref{Kind: "work_item", ID: s.Item}
	if raw, _, err = v.Record(ctx, subject.ID); err == nil {
		err = json.Unmarshal(raw, &subject)
	}
	if err != nil {
		return out, err
	}
	f.records("assignment.subject", "governing", subject)
	digest := f.given["assignment.subject"].References
	out = packets.Assignment{Given: f.given, Limit: limit, Folder: workspaces.GivenAt, Tool: "given", Fixtures: a.Fixtures[s.Job]}
	if len(digest) == 1 {
		out.Subject = attempts.Subject{ID: subject.ID, Revision: subject.Revision, Digest: digest[0].Digest}
	}
	route, content := a.Table.Routes[c.Name], sha256.Sum256(a.Table.Content(c.Name))
	out.Harness = &packets.Pin{ID: c.Route, Revision: 1, Digest: hex.EncodeToString(content[:])}

	f.identity(a.Factory, attempt, a.Generation, project)
	writes := s.Job != correction.Review
	f.assignment(item, baseline, s.Job)
	f.authority(append([]store.Ref{{}}, plan["phase_release"]...)[len(plan["phase_release"])], writes, a.Lasting) // the last one, or none
	f.environment(route, base, head, s.After != "")
	f.reports(s.Job)
	f.tools(route.Harness, s.Job)
	f.common(item, baseline, plan)
	f.task(item, plan, s, base, head)
	left, err := a.Allowance(ctx, v, s.Item)
	if err != nil {
		return out, err
	}
	f.text("authority.execution_allowance", "This attempt: %s, then it is stopped. The Work Item: %s", a.Lasting, left)
	told, err := correction.Told(ctx, v, s, a.Reader)
	if err != nil {
		return out, err
	}
	maps.Copy(f.given, told)
	if _, first := told["continuation"]; !first {
		f.continuation(left)
	}
	return out, f.err
}

// refs reads a record's references to exact others.
func (f *filling) refs(rec map[string]any, field string) (out []store.Ref) {
	all, many := rec[field].([]any)
	if !many && rec[field] != nil {
		all = []any{rec[field]}
	}
	raw, err := json.Marshal(all)
	f.err = errors.Join(f.err, err, json.Unmarshal(raw, &out))
	return out
}

// common fills in what every job gets.
func (f *filling) common(item, baseline map[string]any, plan map[string][]store.Ref) {
	f.records("inputs.common.governing", "governing", slices.Concat(f.refs(item, "requirements"), f.refs(item, "constraints"), f.refs(baseline, "policies"), plan["planning_record"])...)
	lists, err := review.Pages()
	f.err = errors.Join(f.err, err)
	for _, l := range lists { // an Implementer sees too what its work is judged by
		f.refer("inputs.common.evaluations", about("rubric_profile", l.ID(), "the approved checklists of this version of PriFly", "governing", 1, "", []byte(l.Text())))
	}
}

// task fills in the job's own records, but for those that correction.Told gives.
func (f *filling) task(item map[string]any, plan map[string][]store.Ref, s correction.Step, base, head string) {
	const task = "inputs.task."
	f.given[task+"work_item"] = f.given["assignment.subject"]
	f.records(task+"verification_plan", "governing", plan["verification_plan"]...)
	design := "design_baseline"
	if s.Job == correction.Rebase {
		design = "governing_design"
	} else {
		f.records(task+"delivery_baseline", "governing", plan["delivery_baseline"]...)
	}
	if f.records(task+design, "governing", plan["design_baseline"]...); len(plan["design_baseline"]) == 0 {
		f.records(task+design, "governing", plan["delivery_baseline"]...) // the approved design is part of it
	}
	f.records(task+"implementation_envelope", "governing", f.refs(item, "implementation_envelope")...)
	f.refer(task+"workspace_handoff", about("workspace_handoff", "workspace_handoff", "Factory", "governing", 0, head,
		[]byte(f.given["environment.expected_state"].Text+" No other attempt has this workspace while yours runs.")))
}

func (f *filling) continuation(left string) {
	f.given["continuation.current_subject"] = f.given["assignment.subject"]
	f.text("continuation.completed_work", "What the attempt in checkpoints committed is in the workspace. Its record says how it ended. That a commit is there doesn't say that it is right.")
	f.none("continuation.evidence", "Nothing is attached here. What it lacked is in continuation.changes. If you correct a candidate, the evidence of that candidate is in inputs.task.")
	f.none("continuation.unresolved_requests", "Its requests ended with it. Ask again for what you still need.")
	f.text("continuation.remaining_allowance", left)
}
