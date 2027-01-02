//go:build linux

package correction

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/review"
	"github.com/blac9216/PriFly/internal/store"
)

// Told is the inputs that a step's attempt gets because of what came before it: the records that it goes on from, what the
// attempt before it lacked, and for a Reviewer everything that it has to answer, from the list that judges it. Whoever
// equips the attempt adds the job's other inputs.
func Told(ctx context.Context, v *store.View, s Step, reader review.Reader) (map[string]packets.Input, error) {
	t := telling{ctx: ctx, v: v, out: map[string]packets.Input{}}
	if s.After == "" {
		t.out["continuation"] = packets.Input{Empty: "This attempt goes on from no other one."}
	} else {
		t.out["continuation.changes"] = packets.Input{Empty: "Nothing is on record that the last attempt lacked."}
		if len(s.Lacks) > 0 {
			t.text("continuation.changes", "The last attempt gave nothing that counts. This is what it lacked, all of it:", s.Lacks)
		}
		t.records("continuation.checkpoints", "evidence", store.Ref{ID: s.After})
	}
	switch s.Job {
	case Correct:
		t.records("inputs.task.current_candidate", "evidence", s.Of.Ref)
		t.records("inputs.task.prior_review", "evidence", s.Review)
		t.records("inputs.task.prior_evidence", "evidence", s.Of.Evidence)
		t.records("inputs.task.finding_set", "governing", s.Findings...)
	case Review:
		g, err := reader.Of(ctx, v, s.Of.ID)
		if err != nil {
			return nil, err
		}
		t.text("assignment.success_conditions", "The review counts only if it answers all of this, each entry under the member of contents that has its name:", asked(g))
		t.records("inputs.task.candidate", "evidence", s.Of.Ref)
		t.records("inputs.task.supplied_evidence", "evidence", g.Evidence...)
		if t.records("inputs.task.finding_set", "governing", g.Prior...); len(g.Prior) == 0 {
			t.out["inputs.task.finding_set"] = packets.Input{Empty: "No Finding of this Work Item is open."}
		}
	}
	return t.out, t.err
}

// asked is all that a review has to answer, in the form in which its result answers it. covers is what it has to run itself.
func asked(g review.Given) map[string]any {
	type o = map[string]any
	s := g.Subject
	return o{"subject": o{"candidate": s.Candidate, "commit": s.Commit, "tree": s.Tree, "base": s.Base, "pull_request": s.PullRequest},
		"quality": each(g.Quality, func(c review.Criterion) o {
			return o{"profile": c.Profile, "version": c.Version, "criterion": c.Criterion}
		}),
		"conformance": each(g.Obligations, func(name string) o { return o{"obligation": name} }),
		"workflow":    each(g.Conditions, func(name string) o { return o{"condition": name} }),
		"probes": each(g.Attacks, func(a review.Attack) o {
			return o{"profile": a.Profile, "version": a.Version, "probe": a.Probe, "probe_version": a.ProbeVersion}
		}),
		"prior":  each(g.Prior, func(f store.Ref) o { return o{"finding": f.ID, "revision": f.Revision} }),
		"checks": []o{{"covers": each(g.Again, func(name string) string { return name })}}}
}

// telling gathers inputs, and the first error.
type telling struct {
	ctx context.Context
	v   *store.View
	out map[string]packets.Input
	err error
}

// harmless spells two openings in another way that is the same JSON: a packet refuses a text that has one, as a placeholder,
// and what a Worker wrote may.
var harmless = strings.NewReplacer("${", `$\u007b`, "{{", `{\u007b`)

func (t *telling) text(field, what string, value any) {
	raw, err := json.MarshalIndent(value, "", " ")
	t.err = errors.Join(t.err, err)
	t.out[field] = packets.Input{Text: what + "\n" + harmless.Replace(string(raw))}
}

// records gives these records whole, as they are now. One that has changed since the step was chosen is an ErrNotYet.
func (t *telling) records(field, authority string, refs ...store.Ref) {
	var in packets.Input
	for _, want := range refs {
		var is store.Ref
		raw, found, err := t.v.Record(t.ctx, want.ID)
		if err == nil && !found {
			err = fmt.Errorf("%s: %q: there is no such record", field, want.ID)
		}
		if err == nil {
			err = json.Unmarshal(raw, &is)
		}
		if err == nil && want.Revision != 0 && want.Revision != is.Revision {
			err = fmt.Errorf("%s has changed: %w", want.ID, candidate.ErrNotYet)
		}
		if err != nil {
			t.err = errors.Join(t.err, err)
			return
		}
		sum := sha256.Sum256(raw)
		digest, revision := hex.EncodeToString(sum[:]), strconv.FormatInt(is.Revision, 10)
		in.References = append(in.References, packets.Reference{Kind: is.Kind, ID: is.ID, Source: "Factory's records", Authority: authority, Scope: "the whole record",
			Revision: revision, Digest: digest, Attached: &packets.Content{Bytes: raw, Digest: digest, Revision: revision}})
	}
	t.out[field] = in
}
