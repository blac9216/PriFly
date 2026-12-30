//go:build linux

package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// complete saves a complete review in the lane, with its Findings. If it approves, the certificate, the closing of the earlier
// Findings and the Work Item's ACCEPTED are in the same save.
//
// What the Reviewer ran and read itself isn't saved as evidence yet, and that a check failed isn't noticed: #87's second pull
// request does both. Until #88, nothing starts the loop.
func (j *Judge) complete(ctx context.Context, v *store.View, w *store.Write, s subject) error {
	rounds, err := v.Rounds(ctx, s.item.ID)
	item, err2 := candidate.Record(ctx, v, s.item.ID)
	if err = errors.Join(err, err2); err != nil {
		return err
	}
	for _, p := range s.given.Prior {
		if text, err := changed(ctx, v, p); err != nil {
			return err
		} else if text != "" { // meanwhile. The next try saves that as what the review lacks
			return fmt.Errorf("%s: %w", text, candidate.ErrNotYet)
		}
	}
	project, repository, of, by := item["project"], item["repository"], ref(s.candidate.Ref), named("worker_attempt", s.attempt.ID)
	baselines, profiles := each(s.attempt.of("design_baseline", "delivery_baseline"), ref), each(s.attempt.of("rubric_profile", "policy"), ref)
	digest := fmt.Sprintf("%x", sha256.Sum256(s.raw))
	artifact := map[string]any{"digest": digest, "size": len(s.raw), "media_type": "application/json", "location": "sqlite:artifact_blob/" + digest, "access": "Factory", "requirement": "REQUIRED", "retention": "with the attempt's binding"}
	limitations := each(s.body.Limitations, text)

	accepted, revisions := []any{}, map[string]int64{}
	for _, a := range s.sub.Accepted {
		revisions[a.Evidence] = a.Revision
		accepted = append(accepted, map[string]any{"evidence": proof(a.Evidence, a.Revision), "reason": a.Reason})
	}
	reused := func(ids []string) []any {
		return each(ids, func(id string) any { return proof(id, revisions[id]) })
	}

	own, findings := map[string]string{}, []any{} // the IDs that the review's own Findings get
	for _, f := range s.body.Findings {
		var violated []any
		for _, r := range f.Violated {
			kind, err := s.kind(ctx, v, r.ID, r.Revision)
			if err != nil {
				return err
			}
			violated = append(violated, ref(store.Ref{Kind: kind, ID: r.ID, Revision: r.Revision}))
		}
		id := candidate.NewID("fnd")
		own[f.ID], findings = id, append(findings, named("finding", id))
		candidate.Save(w, map[string]any{"kind": "finding", "schema_version": 1, "id": id, "revision": json.Number("0"), "project": project, "scopes": each(s.attempt.of("planning_record", "phase_release"), ref), "subject": of,
			"producer": map[string]any{"worker_attempt": by, "role": "REVIEWER"}, "proposal": f.Proposal, "treatment": "AWAITING_TRIAGE", "claim": f.Claim, "violated": violated, "scenario": f.Scenario, "evidence": []any{artifact},
			"severity": map[string]any{"assessment": f.Severity.Assessment, "reason": f.Severity.Reason}, "impact": f.Impact, "affected": map[string]any{"repositories": []any{repository}, "areas": each(f.Affected, text)},
			"discovered_at": discovered(s.body, f), "work_item": named("work_item", s.item.ID)})
	}
	prior := []any{}
	for _, f := range s.sub.Prior {
		prior = append(prior, map[string]any{"finding": ref(store.Ref{Kind: "finding", ID: f.Finding, Revision: f.Revision}), "disposition": f.Disposition + ": " + f.Reason})
		if f.Disposition == "UNRESOLVED" {
			findings = append(findings, named("finding", f.Finding))
		}
	}

	judged := func(all []Judged, name func(Judged) string) []any {
		return each(all, func(r Judged) any {
			return map[string]any{"criterion": name(r), "result": r.Result, "reason": r.Reason, "evidence": reused(r.Accepted)}
		})
	}
	review := map[string]any{"kind": "review_result", "schema_version": 1, "id": candidate.NewID("rvr"), "revision": json.Number("0"), "project": project, "work_item": ref(s.item.Ref), "round": rounds + 1, "attempt": by,
		"candidate": map[string]any{"repository": repository, "commit": s.candidate.Commit, "tree": s.candidate.Tree, "base": s.candidate.Base}, "baselines": baselines, "profiles": profiles,
		"quality_results":     judged(s.sub.Quality, func(r Judged) string { return r.Profile + "/" + r.Version + " " + r.Criterion.Criterion }),
		"conformance_results": judged(s.sub.Conformance, func(r Judged) string { return r.Obligation }),
		"workflow_results":    judged(s.sub.Workflow, func(r Judged) string { return r.Condition }),
		"evidence":            map[string]any{"new": []any{}, "accepted": accepted}, "prior_findings": prior,
		"verdict": s.sub.Verdict, "findings": findings, "limitations": limitations,
		"probes": each(s.sub.Probes, func(p Probe) any {
			out := map[string]any{"profile": p.Profile, "profile_version": p.Version, "probe": p.Probe, "probe_version": p.ProbeVersion, "outcome": p.Outcome, "limitations": each(p.Limitations, text),
				"evidence": map[string]any{"reused": reused(p.Accepted), "new": []any{}}}
			for name, text := range map[string]string{"coverage": p.Coverage, "reason": p.Reason} {
				if text != "" {
					out[name] = text
				}
			}
			if len(p.Inspected) > 0 {
				out["inspected"] = each(p.Inspected, text)
			}
			if len(p.Findings) > 0 {
				out["findings"] = each(p.Findings, func(id string) any {
					if own[id] != "" {
						id = own[id]
					}
					return named("finding", id) // or an earlier one that is still open
				})
			}
			return out
		})}
	candidate.Save(w, review)
	if s.sub.Verdict != "APPROVED" {
		return nil
	}

	shows := []any{ref(s.candidate.Evidence)}
	for _, a := range s.sub.Accepted {
		if a.Evidence != s.candidate.Evidence.ID {
			shows = append(shows, proof(a.Evidence, a.Revision))
		}
	}
	candidate.Save(w, map[string]any{"kind": "acceptance_certificate", "schema_version": 1, "id": candidate.NewID("crt"), "revision": json.Number("0"), "project": project, "work_item": ref(s.item.Ref), "candidate": of,
		"attempt": named("worker_attempt", s.candidate.Attempt.ID), "review": ref(store.Ref{Kind: "review_result", ID: candidate.ID(review), Revision: 1}), "repository": repository, "branch": s.given.Branch, "commit": s.candidate.Commit,
		"tree": s.candidate.Tree, "base": s.candidate.Base, "pull_request": s.given.Subject.PullRequest, "verification_plan": ref(s.attempt.of("verification_plan")[0]), "baselines": baselines, "profiles": profiles, "evidence": shows, "limitations": limitations})
	for _, p := range s.sub.Prior { // all are resolved, or it couldn't be approved. The acceptance closes them, and no Implementer's word. The next part leaves a PLANNING_CHANGE open
		f, err := candidate.Record(ctx, v, p.Finding)
		if err != nil {
			return err
		}
		f["treatment"], f["closure"] = "RESOLVED", map[string]any{"authority": named("actor", j.Actor), "rationale": p.Reason, "evidence": []any{artifact}}
		candidate.Save(w, f)
	}
	item["state"] = "ACCEPTED"
	delete(item, "returned")
	candidate.Save(w, item)
	return nil
}

// discovered is when the last evidence of a Finding was seen. Without its Z, a text with a fraction comes after one without.
func discovered(b results.Body, f results.Finding) string {
	at := ""
	for _, e := range b.Evidence {
		if slices.Contains(f.Evidence, e.ID) {
			at = max(at, strings.TrimSuffix(e.ObservedAt, "Z"))
		}
	}
	return at + "Z"
}

func named(kind, id string) map[string]any { return map[string]any{"kind": kind, "id": id} }

func proof(id string, revision int64) map[string]any {
	return ref(store.Ref{Kind: "verification_evidence", ID: id, Revision: revision})
}

func text(s string) any { return s }

func each[T, U any](all []T, one func(T) U) []any {
	out := make([]any, len(all))
	for i, v := range all {
		out[i] = one(v)
	}
	return out
}
