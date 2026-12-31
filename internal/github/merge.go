package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// Merges is the profile that merges a pull request.
var Merges = providerops.ProfileID{Name: "github.merge", Version: 1}

// Merge is what a merge is asked for with.
type Merge struct {
	Certificate store.Ref `json:"certificate"` // the acceptance of exactly this head
	Into        string    `json:"into"`
	Title       string    `json:"title"`
	Seen        Ready     `json:"seen"` // what was there when it was asked for
}

// Merged is what proves a merge: the commit that GitHub made, which is another one than the head.
type Merged struct {
	Number int64  `json:"pull_request"`
	Head   string `json:"head"`
	Commit string `json:"merged"`
}

// MergeScope is the conflict scope of all merges into a branch. So at most one of them is without a known outcome.
func (r *Repo) MergeScope(into string) string { return "merges at " + r.Name + " into " + into }

// Prepare saves the merge of a pull request that made is the obligation of, if it is wanted and ready now. Nothing is saved
// if not. head is the accepted commit, and the title is the pull request's own.
func (r MergeProfile) Prepare(ctx context.Context, b *providerops.Book, cmd store.Command, identity string, certificate store.Ref, made providerops.Obligation, head string) (string, error) {
	var text struct{ Title string }
	at, err := Made(made)
	if err = errors.Join(err, json.Unmarshal([]byte(made.Payload), &text)); err != nil {
		return "", err
	}
	m := Merge{Certificate: certificate, Into: r.Admitted.Branch, Title: text.Title, Seen: Ready{Number: at.Number, Head: head}}
	if err := b.Published.Read(func(v *store.View) error { return r.Accepted(ctx, v, m) }); err != nil {
		return "", err
	} else if m.Seen, err = r.Ready(ctx, r.Admitted, at.Number, head); err != nil {
		return "", err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return b.Prepare(ctx, cmd, providerops.Operation{Profile: Merges, Identity: identity, Target: r.Name, Conflict: r.MergeScope(m.Into), Source: certificate, Payload: string(raw)})
}

// MergeProfile merges pull requests, under the one admitted policy.
type MergeProfile struct {
	*Repo
	Admitted Policy
	// Accepted says why PriFly doesn't want the merge any more: the certificate isn't usable, or the target is held.
	Accepted func(context.Context, *store.View, Merge) error
}

func (r MergeProfile) what(o providerops.Obligation) (m Merge, err error) {
	if err = json.Unmarshal([]byte(o.Payload), &m); err == nil && (o.Target != r.Name || m.Into != r.Admitted.Branch) {
		err = errors.New("it is not for this repository and branch")
	}
	return m, err
}

// Allowed is part of providerops.Profile.
func (r MergeProfile) Allowed(ctx context.Context, v *store.View, o providerops.Obligation) error {
	m, err := r.what(o)
	if err != nil {
		return err
	}
	return r.Accepted(ctx, v, m)
}

func trailer(id string) string { return "PriFly-Operation: " + id }

// Send is part of providerops.Profile. GitHub merges only the head that is named, and refuses a branch that is not up to
// date by its own rules.
func (r MergeProfile) Send(ctx context.Context, o providerops.Obligation) providerops.Outcome {
	m, err := r.what(o)
	if err == nil {
		_, err = r.Ready(ctx, r.Admitted, m.Seen.Number, m.Seen.Head)
	}
	if err != nil {
		return providerops.Outcome{Evidence: providerops.Unsent + short(err.Error(), limit)}
	}
	var got struct{ Merged bool }
	status, err := r.call(ctx, http.MethodPut, fmt.Sprintf("/pulls/%d/merge", m.Seen.Number), map[string]string{"sha": m.Seen.Head, "merge_method": "squash",
		"commit_title": fmt.Sprintf("%s (#%d)", m.Title, m.Seen.Number), "commit_message": trailer(o.ID)}, &got)
	if errors.Is(err, errUnsent) {
		return providerops.Outcome{Evidence: err.Error()}
	}
	refused := slices.Contains(refusals, status) || status == http.StatusMethodNotAllowed || status == http.StatusConflict
	if refused { // this may be the answer to a second copy of the request, while GitHub still merges for the first: see Repo.change
		if gone := providerops.Later(ctx, second); gone != nil {
			return providerops.Outcome{Why: short(fmt.Sprintf("it was refused (%v), and nobody waited to see whether it was sent twice: %v", err, gone), limit)}
		}
	}
	seen, not := r.look(ctx, o) // the answer alone proves neither that the target has the commit, nor that no copy of the request did it
	if not && refused {
		return providerops.Outcome{Evidence: "it was refused, and is not merged: " + err.Error()}
	}
	return seen
}

// Look is part of providerops.Profile. It changes nothing.
func (r MergeProfile) Look(ctx context.Context, o providerops.Obligation) providerops.Outcome {
	seen, _ := r.look(ctx, o)
	return seen
}

// look reads what became of a merge. not says that the pull request was read, and is not merged.
// That can be wrong for good: GitHub once merged and still says it didn't. No merge is admitted until the branch is read too (#733).
func (r MergeProfile) look(ctx context.Context, o providerops.Obligation) (seen providerops.Outcome, not bool) {
	unknown := func(format string, a ...any) (providerops.Outcome, bool) {
		return providerops.Outcome{Why: short(fmt.Sprintf(format, a...), limit)}, false
	}
	m, err := r.what(o)
	if err != nil {
		return unknown("%v", err)
	}
	var p struct {
		thing
		Merged *bool  `json:"merged"`
		Commit string `json:"merge_commit_sha"`
		By     struct {
			Login string `json:"login"`
		} `json:"merged_by"`
	}
	if _, err := r.call(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d", m.Seen.Number), nil, &p); err != nil || p.Merged == nil || p.Head.SHA == "" {
		return unknown("the pull request can't be read: %v", err)
	} else if !*p.Merged && p.Head.SHA != m.Seen.Head {
		// the request names a head that the branch has left behind, and a branch is only ever added to
		return providerops.Outcome{Evidence: fmt.Sprintf("it was not merged with %s, and has %s now", m.Seen.Head, p.Head.SHA)}, true
	} else if !*p.Merged {
		return providerops.Outcome{Why: "it is not merged, but the request may still arrive"}, true
	}
	var c struct {
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	var to struct {
		Behind *int `json:"behind_by"`
	}
	_, err = r.call(ctx, http.MethodGet, "/commits/"+p.Commit, nil, &c)
	if _, e := r.call(ctx, http.MethodGet, "/compare/"+p.Commit+"..."+m.Into, nil, &to); err != nil || e != nil || to.Behind == nil || c.Commit.Message == "" {
		return unknown("it is merged, but its commit can't be read: %v", errors.Join(err, e))
	} else if *to.Behind != 0 {
		return unknown("it is merged as %s, but %s doesn't contain that", p.Commit, m.Into)
	}
	own := slices.ContainsFunc(strings.Split(c.Commit.Message, "\n"), func(line string) bool { return strings.TrimSpace(line) == trailer(o.ID) }) // GitHub may add lines below it
	switch {
	case own && p.By.Login == r.Login && p.Head.SHA == m.Seen.Head:
		raw, err := json.Marshal(Merged{m.Seen.Number, m.Seen.Head, p.Commit})
		if err != nil {
			return unknown("%v", err)
		}
		return providerops.Outcome{Done: true, Evidence: string(raw)}, false
	case !strings.Contains(c.Commit.Message, o.ID) && p.By.Login != "" && p.By.Login != r.Login:
		return providerops.Outcome{Evidence: fmt.Sprintf("%s merged it with %s, as %s", p.By.Login, p.Head.SHA, p.Commit)}, false
	}
	return unknown("it is merged with %s as %s by %q, and nothing shows whose merge that is", p.Head.SHA, p.Commit, p.By.Login)
}
