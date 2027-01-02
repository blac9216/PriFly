//go:build linux

package candidate

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/github"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// JudgeType is the command that judges the result of one attempt, once.
const JudgeType = "candidate.judge"

// Types is what the lane must know of it: the attempt's end is published long before, so only another judgement of the same
// Work Item could be in its way.
func Types() map[string]publication.Type {
	return map[string]publication.Type{JudgeType: {Needs: []string{JudgeType}}}
}

var (
	ErrInputs = errors.New("the attempt wasn't given what its evidence has to name")
	errJudged = errors.New("this is judged already")
)

// Git takes a commit out of a Worker's tree, and looks at both. A gittransport.Copy does it.
type Git interface {
	Take(ctx context.Context, tree string, k gittransport.Candidate) (int64, error)
	Look(ctx context.Context, tree string, k gittransport.Candidate) (gittransport.Look, error)
	Text(ctx context.Context, text string) error
}

// Judge judges the results of attempts that are over.
type Judge struct {
	Lane interface {
		Submit(context.Context, store.Command, publication.Decide) (publication.Answer, error)
	}
	Published *query.Snapshot
	Actor     string
	Results   *results.Registry
	Git       Git
	// Given says what the attempt was given.
	Given func(ctx context.Context, v *store.View, attempt string) (Given, error)
	// Size says why the Work Item's size statement (#555) forbids a candidate, or "", or gives ErrNotYet. Until #845 brings
	// it, it is nil: then a candidate is admitted without a word about its size.
	Size func(ctx context.Context, v *store.View, attempt string) (string, error)
	// Answers says what the contents of a result lack as an answer to what the attempt was given to correct (internal/correction).
	// It has to be set.
	Answers func(ctx context.Context, v *store.View, attempt string, contents json.RawMessage) ([]string, error)
}

// Given is what an attempt was given to begin with.
type Given struct {
	Tree     string                 // the folder that it worked in
	Commit   gittransport.Candidate // where its commit begins, goes on from and may change files
	Contents string                 // the SHA-256 of its result's contents schema, in hex, as its manifest names it
}

// said is all that was saved of an attempt and its Work Item.
type said struct {
	attempt, item map[string]any
	raw           []byte // the message, as it was handed in
	message       attempts.Message
	promise       results.Promise
	given         Given
	size          string
	unanswered    []string
}

// Waiting is every attempt whose result is to be judged.
func (j *Judge) Waiting(ctx context.Context) ([]string, error) { return Waiting(ctx, j.Published) }

// Judge judges an attempt's result, and saves the answer. A complete one gets its Verification Evidence and goes to review in
// the same save. Whoever asks again gets the same answer. The attempt has to be over, and its folders given back: nobody can
// change them any more. An error says nothing about the result, and nothing is saved.
func (j *Judge) Judge(ctx context.Context, attempt string) (Candidate, error) {
	if c, known, err := Of(ctx, j.Published, attempt); err != nil || known {
		return c, err
	}
	var s said
	if err := j.Published.Read(func(v *store.View) (err error) { s, err = j.read(ctx, v, attempt); return err }); err != nil {
		return Candidate{}, err
	}
	sub, body, missing := j.complete(s)
	if len(missing) == 0 {
		var err error
		if missing, err = j.look(ctx, s, sub, body); err != nil {
			told, unread := gittransport.Told(ctx, j.Git.Text, err.Error())
			if unread == nil && told != err.Error() {
				unread = errors.New(told)
			}
			return Candidate{}, cmp.Or(unread, err)
		}
	}
	if len(missing) > 0 {
		// All are looked through in one go, because a look takes its time, and only then each of them.
		all := strings.Join(missing, "\n")
		whole, _ := gittransport.Told(ctx, j.Git.Text, all)
		for i, why := range missing {
			if whole == all {
				break
			}
			told, err := gittransport.Told(ctx, j.Git.Text, why)
			if err != nil {
				return Candidate{}, err
			}
			missing[i] = told
		}
		return j.save(ctx, s, verdict(Incomplete, s, map[string]any{"missing": list(missing)}))
	}
	evidence, err := sub.evidence(s, body)
	if err != nil {
		return Candidate{}, err
	}
	k, item := sub.Candidate, maps.Clone(s.item)
	item["state"] = "IN_REVIEW"
	return j.save(ctx, s, evidence, verdict(Admitted, s, map[string]any{"commit": k.Commit, "tree": k.Tree, "base": k.Base,
		"evidence": map[string]any{"kind": "verification_evidence", "id": ID(evidence), "revision": 1}}), item)
}

// GiveUp saves that nobody could check an attempt's result, and why. It is for whoever has asked often enough.
func (j *Judge) GiveUp(ctx context.Context, attempt string, why error) (Candidate, error) {
	var s said
	if err := j.Published.Read(func(v *store.View) (err error) { s, err = whose(ctx, v, attempt); return err }); err != nil {
		return Candidate{}, err
	}
	return j.save(ctx, s, verdict(Unchecked, s, map[string]any{"missing": []any{why.Error()}}))
}

// verdict is a new Candidate record, with the members of more.
func verdict(is string, s said, more map[string]any) map[string]any {
	maps.Copy(more, map[string]any{"kind": "candidate", "schema_version": 1, "id": NewID("cnd"), "revision": json.Number("0"), "verdict": is,
		"work_item": map[string]any{"kind": "work_item", "id": ID(s.item), "revision": s.item["revision"]}, "attempt": map[string]any{"kind": "worker_attempt", "id": ID(s.attempt)}})
	return more
}

// list is what a record takes instead of a list of texts.
func list(all []string) []any {
	out := []any{}
	for _, one := range all {
		out = append(out, one)
	}
	return out
}

// whose reads an attempt whose result can be judged, and its Work Item.
func whose(ctx context.Context, v *store.View, attempt string) (s said, err error) {
	if s.attempt, err = Record(ctx, v, attempt); err != nil {
		return s, err
	}
	if s.attempt["role"] != "IMPLEMENTER" || s.attempt["terminal_result"] != "COMPLETED" {
		return s, fmt.Errorf("%s is %v with %v: %w", attempt, s.attempt["role"], s.attempt["terminal_result"], ErrNotYet)
	}
	if s.item, err = Record(ctx, v, ID(s.attempt["work_item"])); err != nil {
		return s, err
	} else if s.item["state"] != "IMPLEMENTING" {
		return s, fmt.Errorf("%s is %v: %w", ID(s.item), s.item["state"], ErrNotYet)
	}
	return s, nil
}

func (j *Judge) read(ctx context.Context, v *store.View, attempt string) (s said, err error) {
	if s, err = whose(ctx, v, attempt); err != nil {
		return s, err
	}
	if s.given, err = j.Given(ctx, v, attempt); err != nil {
		return s, err
	}
	s.raw, s.message, s.promise, err = Handed(ctx, v, attempt, j.Results, s.given.Contents)
	if err == nil && j.Size != nil {
		s.size, err = j.Size(ctx, v, attempt)
	}
	var body struct{ Contents json.RawMessage }
	if err == nil && json.Unmarshal(s.message.Body, &body) == nil { // complete says so if it can't be read
		s.unanswered, err = j.Answers(ctx, v, attempt, body.Contents)
	}
	return s, err
}

// Handed is what a Worker's attempt handed in, also as it came, and what results reads it with. contents is the digest of the
// contents schema that the attempt was given: if this Factory has another one, that isn't the Worker's fault.
func Handed(ctx context.Context, v *store.View, attempt string, r *results.Registry, contents string) (raw []byte, m attempts.Message, p results.Promise, err error) {
	var b struct {
		Job       string
		Subject   attempts.Subject
		Manifests attempts.Manifests
		Result    struct{ Digest string }
	}
	raw, _, err = v.Binding(ctx, attempt)
	if err = errors.Join(err, json.Unmarshal(raw, &b)); err == nil {
		raw, err = v.Body(ctx, b.Result.Digest)
	}
	if err = errors.Join(err, json.Unmarshal(raw, &m)); err != nil {
		return nil, m, p, fmt.Errorf("the result of %s: %w", attempt, err)
	}
	schema, _ := r.Contents(b.Job)
	if have := hash(schema); have != contents {
		err = fmt.Errorf("%s was given the contents schema %s, and this Factory has %s", attempt, contents, have)
	}
	return raw, m, results.Promise{Job: b.Job, Subject: b.Subject, Output: b.Manifests.Output, Contents: contents}, err
}

// complete says what the submission lacks, by itself and beside what was given.
func (j *Judge) complete(s said) (sub Submission, body results.Body, missing []string) {
	var required []string
	for _, o := range s.item["required_outcomes"].([]any) { // its schema requires both
		required = append(required, o.(map[string]any)["key"].(string))
	}
	sub, body, missing = Complete(j.Results, s.promise, s.message, required)
	if sub.Candidate.Commit != "" { // else the result can't be read, and that is all there is to say
		missing = distinct(append(missing, s.unanswered...))
	}
	if s.size != "" {
		missing = append(missing, s.size)
	}
	if base := sub.Candidate.Base; base != "" && base != s.given.Commit.Base { // it is "" if the result can't be read
		missing = append(missing, "the work began on "+s.given.Commit.Base)
	}
	return sub, body, missing
}

// look says what is wrong with the pull request's text or with the commit, and where Git shows otherwise than the submission says.
func (j *Judge) look(ctx context.Context, s said, sub Submission, body results.Body) (wrong []string, err error) {
	k := s.given.Commit
	k.Commit = sub.Candidate.Commit
	revision, _ := s.item["revision"].(json.Number).Int64()
	title, text, err := sub.draft(body.Limitations).Render(store.Ref{Kind: "work_item", ID: ID(s.item), Revision: revision}, k.Commit)
	if err == nil {
		err = j.Git.Text(ctx, title+"\n"+text)
	}
	if err == nil {
		_, err = j.Git.Take(ctx, s.given.Tree, k)
	}
	var is gittransport.Look
	if err == nil {
		is, err = j.Git.Look(ctx, s.given.Tree, k)
	}
	if errors.Is(err, gittransport.ErrRefused) || errors.Is(err, github.ErrText) {
		return []string{err.Error()}, nil
	} else if err != nil {
		return nil, err
	}
	if is.Tree != sub.Candidate.Tree {
		wrong = append(wrong, "the commit's tree is "+is.Tree)
	}
	if !slices.Equal(slices.Sorted(slices.Values(is.Paths)), slices.Sorted(slices.Values(sub.Candidate.Paths))) {
		wrong = append(wrong, "the files that the commit changes are "+short(is.Paths))
	}
	if slices.ContainsFunc(is.Paths, func(p string) bool { return strings.Count(p, "/") > 99 }) { // package workspaces gives on no more
		wrong = append(wrong, "the commit has a file below more than 99 folders")
	}
	if len(is.Left) > 0 {
		wrong = append(wrong, "the workspace holds what isn't in the commit: "+short(is.Left))
	}
	return wrong, nil
}

// short is a list whose length a Worker decides.
func short(all []string) string { return fmt.Sprintf("%.1000s", fmt.Sprintf("%q", all)) }

// save saves records, unless there is a verdict by now, or the Work Item has changed since it was read.
func (j *Judge) save(ctx context.Context, s said, records ...map[string]any) (Candidate, error) {
	attempt := ID(s.attempt)
	a, err := j.Lane.Submit(ctx, store.Command{ID: NewID("cmd"), Type: JudgeType, TypeVersion: 1, Actor: j.Actor, Correlation: attempt, RequestDigest: hash([]byte(attempt))},
		func(v *store.View) (w store.Write, err error) {
			_, known, err := v.Candidate(ctx, attempt)
			item, err2 := Record(ctx, v, ID(s.item))
			if err := errors.Join(err, err2); err != nil {
				return w, err
			} else if known {
				return w, errJudged
			} else if item["revision"] != s.item["revision"] {
				return w, fmt.Errorf("%s has changed: %w", ID(item), ErrNotYet)
			}
			for _, rec := range records {
				Save(&w, maps.Clone(rec)) // it may be asked twice
			}
			return w, nil
		})
	if err != nil && !errors.Is(err, errJudged) { // by somebody else, at the same time
		return Candidate{}, err
	} else if err == nil && a.Disposition != publication.Released {
		return Candidate{}, fmt.Errorf("the verdict on %s is not published: %w", attempt, ErrNotYet)
	}
	c, _, err := Of(ctx, j.Published, attempt)
	return c, err
}

func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
