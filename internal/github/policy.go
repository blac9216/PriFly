package github

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// ErrPolicy is wrapped by the reasons why PriFly can't merge under the rules that GitHub has for a branch now. That stays so
// until somebody changes the rules or admits others.
var ErrPolicy = errors.New("PriFly can't merge under these rules")

// Policy is all that decides who merges what into one branch: the App, and every rule that GitHub enforces on it. One is
// admitted, once it was tried. A merge needs the same one, to the byte.
type Policy struct {
	Repository   string            `json:"repository"`
	RepositoryID int64             `json:"repository_id"` // another repository may get the name
	Branch       string            `json:"branch"`
	Login        string            `json:"login"`
	AppID        int64             `json:"app_id"`
	Installation int64             `json:"installation"`
	Permissions  map[string]string `json:"permissions"`
	Reviewers    []string          `json:"reviewers"`
	Squash       bool              `json:"squash"`
	Rules        []Rule            `json:"rules"`
}

// Rule is one rule as GitHub gives it, with whether the App may pass it by.
type Rule struct {
	Ruleset    int64          `json:"ruleset_id"`
	Source     string         `json:"ruleset_source"`
	Bypass     string         `json:"bypass"`
	Type       string         `json:"type"`
	Parameters map[string]any `json:"parameters,omitempty"`
}

// Check is a check that must have passed, and the only App whose word counts for it.
type Check struct {
	Context     string `json:"context"`
	Integration int64  `json:"integration_id"`
}

// needs is what the rules ask of a pull request.
type needs struct {
	checks    []Check
	approvals int
}

// ReadPolicy asks GitHub for the rules that are in force for a branch now, and for the commit that it holds.
func (r *Repo) ReadPolicy(ctx context.Context, branch string) (p Policy, holds string, err error) {
	var repo struct {
		ID     int64 `json:"id"`
		Squash *bool `json:"allow_squash_merge"`
	}
	var at struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
		Protection struct {
			Enabled *bool `json:"enabled"`
		} `json:"protection"`
	}
	_, err = r.call(ctx, http.MethodGet, "", nil, &repo)
	if _, e := r.call(ctx, http.MethodGet, "/branches/"+url.PathEscape(branch), nil, &at); err != nil || e != nil {
		return p, "", errors.Join(err, e)
	} else if repo.ID == 0 || repo.Squash == nil || at.Commit.SHA == "" {
		return p, "", fmt.Errorf("GitHub's answers about %s lack the repository's number, whether it allows a squash merge, or the commit", branch)
	}
	if at.Protection.Enabled == nil || *at.Protection.Enabled {
		return p, "", fmt.Errorf("%w: %s has a branch protection of the old kind, and its rules can't be read", ErrPolicy, branch)
	}
	rules, err := pages[Rule](ctx, r, "/rules/branches/"+url.PathEscape(branch)+"?", "")
	if err != nil {
		return p, "", err
	}
	bypass := map[int64]string{}
	for i, rule := range rules {
		if _, ok := bypass[rule.Ruleset]; !ok {
			var set struct {
				Bypass string `json:"current_user_can_bypass"`
			}
			if _, err := r.call(ctx, http.MethodGet, fmt.Sprintf("/rulesets/%d", rule.Ruleset), nil, &set); err != nil {
				return p, "", err
			}
			bypass[rule.Ruleset] = set.Bypass
		}
		rules[i].Bypass = bypass[rule.Ruleset]
		for _, v := range rule.Parameters { // in one order, whatever GitHub's is
			if list, ok := v.([]any); ok {
				slices.SortFunc(list, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
			}
		}
	}
	slices.SortStableFunc(rules, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(a.Ruleset, b.Ruleset), cmp.Compare(a.Type, b.Type))
	})
	return Policy{r.Name, repo.ID, branch, r.Login, r.AppID, r.Installation, r.Permissions, r.Reviewers, *repo.Squash, rules}, at.Commit.SHA, nil
}

// needs says what the rules ask, or why PriFly can't merge under them. A rule or a setting that it doesn't know is such a
// reason, because GitHub would refuse the merge for something that nobody here looked at.
func (p Policy) needs() (n needs, err error) {
	bad := func(format string, a ...any) (needs, error) {
		return needs{}, fmt.Errorf("%w: %s", ErrPolicy, fmt.Sprintf(format, a...))
	}
	for what, how := range p.Permissions {
		if how != "read" && what != "contents" && what != "pull_requests" {
			return bad("%s has %q for %q, by which it could change what holds it", p.Login, how, what)
		}
	}
	if p.Installation <= 0 || p.Permissions["contents"] != "write" || p.Permissions["pull_requests"] != "write" {
		return bad("nothing says that installation %d of %s may write contents and pull requests", p.Installation, p.Login)
	} else if !p.Squash {
		return bad("the repository doesn't allow a squash merge")
	}
	var reviewed, strict, grows bool
	for _, rule := range p.Rules {
		if rule.Bypass != "never" {
			return bad("%s may pass by ruleset %d (%q)", p.Login, rule.Ruleset, rule.Bypass)
		}
		switch rule.Type {
		case "non_fast_forward", "deletion", "creation", "required_linear_history": // a squash merge does none of what they forbid
			if len(rule.Parameters) > 0 {
				return bad("it doesn't know the settings of the rule %q: %v", rule.Type, rule.Parameters)
			}
			grows = grows || rule.Type == "non_fast_forward"
		case "pull_request":
			var a struct {
				Methods      []string `json:"allowed_merge_methods"`
				Approvals    int      `json:"required_approving_review_count"`
				Threads      bool     `json:"required_review_thread_resolution"`
				Owners       bool     `json:"require_code_owner_review"`
				Reviewers    []any    `json:"required_reviewers"`
				Dismiss      bool     `json:"dismiss_stale_reviews_on_push"`                   // an approval counts only for the commit here
				LastPush     bool     `json:"require_last_push_approval"`                      // the App pushes, and approves nothing
				Unattributed bool     `json:"require_extra_approval_for_unattributed_changes"` // of Copilot's
			}
			if err := exact(rule.Parameters, &a); err != nil {
				return bad("%v", err)
			} else if a.Threads || a.Owners || len(a.Reviewers) > 0 {
				return bad("it asks for named reviewers, code owners or closed threads")
			} else if !slices.Contains(a.Methods, "squash") {
				return bad("ruleset %d doesn't allow a squash merge", rule.Ruleset)
			}
			reviewed, n.approvals = true, max(n.approvals, a.Approvals)
		case "required_status_checks":
			var a struct {
				Strict bool    `json:"strict_required_status_checks_policy"`
				Create bool    `json:"do_not_enforce_on_create"`
				Checks []Check `json:"required_status_checks"`
			}
			if err := exact(rule.Parameters, &a); err != nil {
				return bad("%v", err)
			}
			for _, c := range a.Checks {
				if c.Integration <= 0 || p.AppID <= 0 || c.Integration == p.AppID {
					return bad("anybody, or PriFly itself, may say that %q passed", c.Context)
				} else if !slices.Contains(n.checks, c) {
					n.checks = append(n.checks, c)
				}
			}
			strict = strict || a.Strict && len(a.Checks) > 0
		default:
			return bad("it doesn't know the rule %q", rule.Type)
		}
	}
	var seen []string
	for _, who := range p.Reviewers { // GitHub's names ignore upper and lower case
		seen = append(seen, strings.ToLower(who))
	}
	slices.Sort(seen)
	if !reviewed || !strict || !grows {
		return bad("the branch needs rules for pull requests (%t), for checks of an up-to-date branch (%t), and against rewriting (%t)", reviewed, strict, grows)
	} else if slices.Contains(seen, strings.ToLower(p.Login)) || len(slices.Compact(seen)) != len(p.Reviewers) {
		return bad("the reviewers are not distinct from each other and from the App: %q", p.Reviewers)
	} else if n.approvals > len(p.Reviewers) {
		return bad("%d must approve at GitHub, and %d may", n.approvals, len(p.Reviewers))
	}
	return n, nil
}

// Admit says why this policy can't be the one that merges need, if there is a reason.
func (p Policy) Admit() error {
	_, err := p.needs()
	return err
}

// exact reads parameters, and refuses any that into doesn't name.
func exact(parameters map[string]any, into any) error {
	raw, err := json.Marshal(parameters)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(into)
}
