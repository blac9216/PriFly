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

// complete saves a complete review in the lane, with its Findings and what the Reviewer ran and read. If it approves, the
// certificate, the closing of the earlier Findings and the Work Item's ACCEPTED are in the same save.
//
// That a check failed isn't noticed yet: #87's second pull request does that. Until #88, nothing starts the loop.
func (j *Judge) complete(ctx context.Context, v *store.View, w *store.Write, s subject) error {
	rounds, err := v.Rounds(ctx, s.item.ID)
	item, err2 := candidate.Record(ctx, v, s.item.ID)
	attempt, err3 := candidate.Record(ctx, v, s.attempt.ID)
	if err = errors.Join(err, err2, err3); err != nil {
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

	fresh, accepted, revisions := []any{}, []any{}, map[string]int64{}
	if len(s.body.Evidence) > 0 { // else it only accepted what was there
		e := s.evidence(item, attempt, baselines, limitations, artifact)
		candidate.Save(w, e)
		fresh = append(fresh, proof(candidate.ID(e), 1))
	}
	for _, a := range s.sub.Accepted {
		revisions[a.Evidence] = a.Revision
		accepted = append(accepted, map[string]any{"evidence": proof(a.Evidence, a.Revision), "reason": a.Reason})
	}
	reused := func(ids []string) []any {
		return each(ids, func(id string) any { return proof(id, revisions[id]) })
	}
	gathered := func(ids []string) []any { return fresh[:min(len(ids), len(fresh))] } // all of it is one record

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
			return map[string]any{"criterion": name(r), "result": r.Result, "reason": r.Reason, "evidence": append(reused(r.Accepted), gathered(r.Evidence)...)}
		})
	}
	review := map[string]any{"kind": "review_result", "schema_version": 1, "id": candidate.NewID("rvr"), "revision": json.Number("0"), "project": project, "work_item": ref(s.item.Ref), "round": rounds + 1, "attempt": by,
		"candidate": map[string]any{"repository": repository, "commit": s.candidate.Commit, "tree": s.candidate.Tree, "base": s.candidate.Base}, "baselines": baselines, "profiles": profiles,
		"quality_results":     judged(s.sub.Quality, func(r Judged) string { return r.Profile + "/" + r.Version + " " + r.Criterion.Criterion }),
		"conformance_results": judged(s.sub.Conformance, func(r Judged) string { return r.Obligation }),
		"workflow_results":    judged(s.sub.Workflow, func(r Judged) string { return r.Condition }),
		"evidence":            map[string]any{"new": fresh, "accepted": accepted}, "prior_findings": prior,
		"verdict": s.sub.Verdict, "findings": findings, "limitations": limitations,
		"probes": each(s.sub.Probes, func(p Probe) any {
			out := map[string]any{"profile": p.Profile, "profile_version": p.Version, "probe": p.Probe, "probe_version": p.ProbeVersion, "outcome": p.Outcome, "limitations": each(p.Limitations, text),
				"evidence": map[string]any{"reused": reused(p.Accepted), "new": gathered(p.Evidence)}}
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

	shows := append([]any{ref(s.candidate.Evidence)}, fresh...)
	for _, a := range s.sub.Accepted {
		if a.Evidence != s.candidate.Evidence.ID {
			shows = append(shows, proof(a.Evidence, a.Revision))
		}
	}
	candidate.Save(w, map[string]any{"kind": "acceptance_certificate", "schema_version": 1, "id": candidate.NewID("crt"), "revision": json.Number("0"), "project": project, "work_item": ref(s.item.Ref), "candidate": of,
		"attempt": named("worker_attempt", s.candidate.Attempt.ID), "review": ref(store.Ref{Kind: "review_result", ID: candidate.ID(review), Revision: 1}), "repository": repository, "branch": s.given.Branch, "commit": s.candidate.Commit,
		"tree": s.candidate.Tree, "base": s.candidate.Base, "pull_request": s.given.Subject.PullRequest, "verification_plan": ref(s.attempt.of("verification_plan")[0]), "baselines": baselines, "profiles": profiles, "evidence": shows, "limitations": limitations})
	for _, p := range s.sub.Prior { // all are resolved, or it couldn't be approved. The acceptance closes them, and no Implementer's word
		f, err := candidate.Record(ctx, v, p.Finding)
		if err != nil {
			return err
		}
		if f["proposal"] != "PLANNING_CHANGE" { // triage and planning decide about that one. Until then, the certificate doesn't count
			f["treatment"], f["closure"] = "RESOLVED", map[string]any{"authority": named("actor", j.Actor), "rationale": p.Reason, "evidence": []any{artifact}}
			candidate.Save(w, f)
		}
	}
	item["state"] = "ACCEPTED"
	delete(item, "returned")
	candidate.Save(w, item)
	return nil
}

// evidence is what the Reviewer ran and read itself, as one Verification Evidence. Its artifact is the result itself.
func (s subject) evidence(item, attempt map[string]any, baselines, limitations []any, artifact map[string]any) map[string]any {
	commands, observed, ran := []any{}, []any{}, [][4]any{}
	for _, c := range s.sub.Checks {
		if run := [4]any{c.Command, c.StartedAt, c.EndedAt, c.ExitCode}; !slices.Contains(ran, run) { // one run can show more than one thing
			ran = append(ran, run)
			commands = append(commands, map[string]any{"command": c.Command, "started_at": c.StartedAt, "ended_at": c.EndedAt, "exit_code": c.ExitCode})
		}
		observed = append(observed, map[string]any{"check": c.Evidence, "expected": c.Expected, "observed": c.Observed, "comparison": "The Reviewer's own, for this candidate.", "uncertainty": "What the review doesn't name wasn't tried."})
	}
	return map[string]any{"kind": "verification_evidence", "schema_version": 1, "id": candidate.NewID("evd"), "revision": json.Number("0"), "project": item["project"], "origin": "REVIEWER",
		"subject": map[string]any{"work_item": ref(s.item.Ref), "verification_plan": ref(s.attempt.of("verification_plan")[0]), "baselines": baselines, "repository": item["repository"],
			"base": s.candidate.Base, "commit": s.candidate.Commit, "tree": s.candidate.Tree},
		"producer": map[string]any{"worker_attempt": named("worker_attempt", s.attempt.ID), "manifest": attempt["manifest"]},
		"scope": map[string]any{"requirements": item["requirements"], "outcomes": each(s.sub.Conformance, func(r Judged) any { return r.Obligation }),
			"checks": each(s.body.Evidence, func(e results.Evidence) any { return e.ID })},
		"execution":    map[string]any{"commands": commands, "skipped": []any{}},
		"environment":  map[string]any{"platform": s.sub.Platform, "configuration": attempt["manifest"], "test_data": []any{}, "services": []any{}, "external_conditions": []any{}},
		"observations": observed, "test_changes": []any{}, "limitations": limitations, "artifact": artifact}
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
