//go:build linux

package candidate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/github"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// The verdicts on a result.
const (
	Admitted   = "ADMITTED"
	Incomplete = "INCOMPLETE" // the Implementer has to add or change something
	Unchecked  = "UNCHECKED"  // nobody could check it, and the Implementer isn't blamed
)

// Candidate is what was judged of one attempt's result.
type Candidate struct {
	store.Ref
	Verdict            string
	Item               store.Ref `json:"work_item"`
	Attempt            store.Ref
	Commit, Tree, Base string
	Evidence           store.Ref
	Missing            []string
	Updates            store.Ref // the candidate before it, if PriFly joined the target branch to that itself
}

// Of returns what was published of an attempt's result, and whether it is judged.
func Of(ctx context.Context, published *query.Snapshot, attempt string) (c Candidate, known bool, err error) {
	err = published.Read(func(v *store.View) error {
		raw, found, err := v.Candidate(ctx, attempt)
		if known = found; err != nil || !found {
			return err
		}
		return json.Unmarshal(raw, &c)
	})
	return c, known, err
}

// Draft is the text of an admitted candidate's pull request, as it was judged.
func (c Candidate) Draft(ctx context.Context, v *store.View) (d github.Draft, err error) {
	var e struct{ Artifact struct{ Digest string } }
	raw, _, err := v.Record(ctx, c.Evidence.ID)
	if err = errors.Join(err, json.Unmarshal(raw, &e)); err != nil {
		return d, err
	}
	if raw, err = v.Body(ctx, e.Artifact.Digest); err != nil {
		return d, err
	}
	var m attempts.Message
	var body results.Body
	var sub Submission
	for _, into := range []struct {
		from *json.RawMessage
		to   any
	}{{(*json.RawMessage)(&raw), &m}, {&m.Body, &body}, {&body.Contents, &sub}} {
		if err := json.Unmarshal(*into.from, into.to); err != nil {
			return d, err
		}
	}
	return sub.draft(body.Limitations), nil
}

// Waiting is every attempt whose result is to be judged.
func Waiting(ctx context.Context, published *query.Snapshot) (out []string, err error) {
	err = published.Read(func(v *store.View) error {
		all, err := v.Unjudged(ctx)
		for _, attempt := range all {
			a, e := Record(ctx, v, string(attempt))
			if err = errors.Join(err, e); a["role"] == "IMPLEMENTER" {
				out = append(out, string(attempt))
			}
		}
		return err
	})
	return out, err
}

// Record is a record as it was last saved, without its provenance, and with its numbers as they are written.
func Record(ctx context.Context, v *store.View, id string) (rec map[string]any, err error) {
	raw, found, err := v.Record(ctx, id)
	if err == nil && !found {
		err = errors.New("there is no such record")
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	err = d.Decode(&rec)
	delete(rec, "provenance")
	return rec, err
}

// Save adds the next revision of a record to w, with its event.
func Save(w *store.Write, rec map[string]any) {
	n, _ := rec["revision"].(json.Number).Int64()
	rec["revision"] = n + 1
	kind := rec["kind"].(string)
	w.Records = append(w.Records, rec)
	w.Events = append(w.Events, store.Event{ID: NewID("evt"), Type: kind + ".saved", TypeVersion: 1, Subject: store.Ref{Kind: kind, ID: ID(rec), Revision: n + 1}})
}

// ID is the ID in a record, or in a reference to one.
func ID(ref any) string {
	m, _ := ref.(map[string]any)
	s, _ := m["id"].(string)
	return s
}

// NewID is a new random ID with this prefix.
func NewID(prefix string) string {
	var v [16]byte
	rand.Read(v[:])
	return fmt.Sprintf("%s_%x", prefix, v)
}
