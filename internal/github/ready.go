package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrNotReady is wrapped by what is missing for a merge, and may still come. ErrPolicy means that asking again is of no
// use. Any other error means that GitHub couldn't be asked.
var ErrNotReady = errors.New("the pull request may not be merged now")

// Ready is what was seen when a pull request could be merged. It holds for that moment.
type Ready struct {
	Number    int64      `json:"number"`
	Head      string     `json:"head"`
	Base      string     `json:"base"` // the commit that the target branch held. The head contains it
	Checks    []Run      `json:"checks"`
	Approvals []Approval `json:"approvals"`
	Policy    Policy     `json:"policy"` // the rules that were in force
}

// Run is one run of a check.
type Run struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Head       string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	App        struct {
		ID int64 `json:"id"`
	} `json:"app"`
}

// Approval is a review at GitHub.
type Approval struct {
	ID     int64  `json:"id"`
	State  string `json:"state"`
	Commit string `json:"commit_id"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
}

// Ready says whether GitHub's rules let PriFly merge a pull request as it is now, with exactly this head, and whether they
// are still the admitted ones. It changes nothing. Whether PriFly wants the merge is not asked here.
func (r *Repo) Ready(ctx context.Context, admitted Policy, number int64, head string) (out Ready, err error) {
	not := func(format string, a ...any) (Ready, error) {
		return Ready{}, fmt.Errorf("%w: %s", ErrNotReady, fmt.Sprintf(format, a...))
	}
	now, base, err := r.ReadPolicy(ctx, admitted.Branch)
	if err != nil {
		return out, err
	}
	a, err := json.Marshal(admitted)
	b, e := json.Marshal(now)
	if err = errors.Join(err, e); err != nil {
		return out, err
	} else if !bytes.Equal(a, b) {
		return out, fmt.Errorf("%w: they are no longer the admitted ones: %s", ErrPolicy, short(string(b), limit))
	}
	n, err := now.needs()
	if err != nil {
		return out, err
	}
	var p struct {
		thing
		Draft *bool `json:"draft"`
	}
	if _, err := r.call(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d", number), nil, &p); err != nil {
		return out, err
	} else if draft := p.Draft == nil || *p.Draft; p.State != "open" || draft || p.User.Login != r.Login || p.Head.Repo.FullName != r.Name || p.Base.Ref != admitted.Branch || p.Head.SHA != head {
		return not("number %d is %q (a draft: %t), by %q, and has %s of %q for %q", number, p.State, draft, p.User.Login, p.Head.SHA, p.Head.Repo.FullName, p.Base.Ref)
	}
	var to struct {
		Behind *int `json:"behind_by"`
	}
	if _, err := r.call(ctx, http.MethodGet, "/compare/"+base+"..."+head, nil, &to); err != nil {
		return out, err
	} else if to.Behind == nil || *to.Behind != 0 {
		return not("it doesn't contain %s, which %s holds", base, admitted.Branch)
	}
	out = Ready{Number: number, Head: head, Base: base, Policy: now}
	runs, err := pages[Run](ctx, r, "/commits/"+head+"/check-runs?filter=latest", "check_runs")
	if err != nil {
		return Ready{}, err
	}
	for _, c := range n.checks {
		seen := len(out.Checks)
		for _, run := range runs {
			if run.Name != c.Context || run.App.ID != c.Integration || run.Head != head {
				continue
			} else if run.Status != "completed" || run.Conclusion != "success" {
				return not("%s is %s %s (run %d)", run.Name, run.Status, run.Conclusion, run.ID)
			}
			out.Checks = append(out.Checks, run)
		}
		if len(out.Checks) == seen {
			return not("App %d says nothing of %s for this commit", c.Integration, c.Context)
		}
	}
	reviews, err := pages[Approval](ctx, r, fmt.Sprintf("/pulls/%d/reviews?", number), "")
	if err != nil {
		return Ready{}, err
	}
	last := map[string]Approval{} // GitHub gives them in the order of time. A comment changes nothing, nor does a stranger
	for _, a := range reviews {
		if a.State != "COMMENTED" {
			last[strings.ToLower(a.User.Login)] = a
		}
	}
	for _, who := range r.Reviewers {
		if a := last[strings.ToLower(who)]; a.State == "CHANGES_REQUESTED" {
			return not("%s asks for changes", who)
		} else if a.State == "APPROVED" && a.Commit == head {
			out.Approvals = append(out.Approvals, a)
		}
	}
	if len(out.Approvals) < n.approvals {
		return not("%d of %d have approved this commit at GitHub", len(out.Approvals), n.approvals)
	}
	return out, nil
}
