package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// Pulls is the operation profile for pull requests.
var Pulls = providerops.ProfileID{Name: "github.pull_request", Version: 1}

// pull is the payload for a new pull request.
type pull struct {
	Branch string `json:"branch_obligation"` // that published the head
	Head   string `json:"head"`
	Commit string `json:"commit"`
	Base   string `json:"base"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

// Pull is what is known of a pull request that PriFly made: the evidence of the obligation that made it.
type Pull struct {
	Number int64  `json:"pull_request"`
	Head   string `json:"head"` // the commit that PriFly published for it. What it holds now, Holds says
}

func (p pull) shown(t thing) string {
	b, _ := json.Marshal(Pull{t.Number, p.Commit}) // a number and a string can always be written
	return string(b)
}

// ErrHolds is wrapped by why a pull request is not the open one of a branch, with a commit.
var ErrHolds = errors.New("the pull request doesn't hold the published commit")

// Holds asks GitHub whether a pull request is open, is the App's, and holds a commit of a branch now. GitHub shows a new
// commit some time after the push, and others can push too.
func (r *Repo) Holds(ctx context.Context, number int64, head, commit, base string) error {
	var now thing
	if _, err := r.call(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d", number), nil, &now); err != nil {
		return err
	} else if now.State != "open" || !r.ours(now, pull{Head: head, Base: base}) || now.Head.SHA != commit {
		return fmt.Errorf("%w: number %d is %q, and has %s of %q for %q", ErrHolds, number, now.State, now.Head.SHA, now.Head.Ref, now.Base.Ref)
	}
	return nil
}

// Made is the pull request that a succeeded obligation made. One that the owner decided names none, and a new one could be
// a second one, so that is an error. GitHub's own words stand behind its name.
func Made(o providerops.Obligation) (p Pull, err error) {
	if err = json.NewDecoder(strings.NewReader(o.Evidence)).Decode(&p); err != nil || p.Number <= 0 {
		err = fmt.Errorf("%s names no pull request (%.200s): %v", o.ID, o.Evidence, err)
	}
	return p, err
}

// PullScope is the conflict scope of a branch's pull request. What succeeded there last says which one it is.
func (r *Repo) PullScope(head string) string { return r.Name + " pull request of " + head }

// PreparePull prepares a pull request for a published branch. source is the record that authorizes it. The caller has
// asked first what succeeded in the branch's PullScope.
func (r *Repo) PreparePull(ctx context.Context, b *providerops.Book, cmd store.Command, identity string, source store.Ref, branch providerops.Obligation, base, title, body string) (string, error) {
	var at struct{ Branch, Commit string }
	if err := json.Unmarshal([]byte(branch.Payload), &at); err != nil {
		return "", err
	}
	if title == "" || strings.ContainsAny(title, "\r\n") || len(title) > 200 {
		return "", errors.New("a pull request needs a title of one line, and at most 200 bytes")
	}
	p := pull{branch.ID, at.Branch, at.Commit, base, title, body}
	return r.prepare(ctx, b, cmd, strings.Join([]string{title, body, at.Branch, base}, "\n"), providerops.Operation{Profile: Pulls, Identity: identity, Conflict: r.PullScope(at.Branch), Source: source}, p)
}

// Fits says why a text can't be published.
func (r *Repo) Fits(ctx context.Context, text string) error {
	if err := plain(text); err != nil {
		return err
	}
	return r.Scan(ctx, text)
}

func (r *Repo) prepare(ctx context.Context, b *providerops.Book, cmd store.Command, text string, o providerops.Operation, payload any) (string, error) {
	if err := r.Fits(ctx, text); err != nil {
		return "", err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	} else if !utf8.ValidString(text) { // JSON would change it
		return "", fmt.Errorf("%w: it is not valid UTF-8", ErrText)
	}
	o.Target, o.Payload = r.Name, string(raw)
	return b.Prepare(ctx, cmd, o)
}

// PullProfile makes pull requests.
type PullProfile struct{ *Repo }

func (r PullProfile) what(o providerops.Obligation) (p pull, err error) {
	if err = json.Unmarshal([]byte(o.Payload), &p); err == nil && o.Target != r.Name {
		err = errors.New("it is not for this repository")
	}
	return p, err
}

// Allowed is part of providerops.Profile. The branch must be known to hold the commit.
func (r PullProfile) Allowed(ctx context.Context, v *store.View, o providerops.Obligation) error {
	p, err := r.what(o)
	if err != nil {
		return err
	}
	b, err := providerops.Record(ctx, v, p.Branch)
	var at struct{ Branch, Commit string }
	if err = errors.Join(err, json.Unmarshal([]byte(b.Payload), &at)); err != nil {
		return err
	}
	if b.Step != providerops.Succeeded || b.Profile.Name != "github.candidate_branch" || b.Target != r.Remote || at.Branch != p.Head || at.Commit != p.Commit {
		return fmt.Errorf("%s does not hold %s, as far as is known", p.Head, p.Commit)
	}
	return nil
}

// Send is part of providerops.Profile.
func (r PullProfile) Send(ctx context.Context, o providerops.Obligation) providerops.Outcome {
	p, err := r.what(o)
	if err != nil {
		return providerops.Outcome{Evidence: "nothing was sent: " + err.Error()}
	}
	text := map[string]any{"title": p.Title, "body": p.Body + "\n\n" + marker(o.ID), "head": p.Head, "base": p.Base}
	return r.change(ctx, http.MethodPost, "/pulls", text, o.ID, p.shown, func() ([]thing, error) { return r.list(ctx, p) })
}

// list reads every pull request that the branch has or had.
func (r *Repo) list(ctx context.Context, p pull) ([]thing, error) {
	owner, _, _ := strings.Cut(r.Name, "/")
	return r.all(ctx, "/pulls?state=all&head="+url.QueryEscape(owner+":"+p.Head))
}

// ours says whether t is a pull request of the branch in this repository, into the base.
func (r *Repo) ours(t thing, p pull) bool {
	return t.User.Login == r.Login && t.Head.Repo.FullName == r.Name && t.Head.Ref == p.Head && t.Base.Ref == p.Base
}

// Look is part of providerops.Profile. It changes nothing: GitHub would make a second pull request if the first was closed.
func (r PullProfile) Look(ctx context.Context, o providerops.Obligation) providerops.Outcome {
	p, err := r.what(o)
	if err != nil {
		return providerops.Outcome{Why: err.Error()}
	}
	all, err := r.list(ctx, p)
	seen, _ := r.find(all, err, o.ID, p.shown)
	return seen
}
