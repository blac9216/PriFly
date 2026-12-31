package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/providerops"
)

// Repo is the one repository that PriFly changes, as the App sees it.
type Repo struct {
	API    string // https://api.github.com
	Name   string // owner/name
	Remote string // where Git has it. It is the target of a branch's publication
	Login  string // as whom GitHub shows the App's own work: "its-name[bot]"
	Token  func(context.Context) (string, error)
	Scan   func(context.Context, string) error // refuses a text that holds a secret
}

// thing is what PriFly reads of a pull request, or of a comment.
type thing struct {
	Number int64  `json:"number"`
	State  string `json:"state"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// errUnsent is wrapped by an error from before anything was sent.
var errUnsent = errors.New("nothing was sent")

// tokenless is an error without the token that stood in it. It can be asked whether it was another one, and doesn't give away what it was.
type tokenless func() (says string, was error)

func (t tokenless) Error() string        { says, _ := t(); return says }
func (t tokenless) Is(target error) bool { _, was := t(); return errors.Is(was, target) }

// call sends one request, once. status is 0 if no whole answer came. No error holds the token, wherever the answer had it.
func (r *Repo) call(ctx context.Context, method, path string, ask, got any) (status int, err error) {
	token, err := r.Token(ctx)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errUnsent, err)
	}
	defer func() { // Go's client puts parts of a broken answer into its errors
		if was := err; was != nil && token != "" && strings.Contains(was.Error(), token) {
			err = tokenless(func() (string, error) { return strings.ReplaceAll(was.Error(), token, "[token]"), was })
		}
	}()
	var body []byte
	if ask != nil {
		if body, err = json.Marshal(ask); err != nil {
			return 0, fmt.Errorf("%w: %w", errUnsent, err)
		}
	}
	q, err := http.NewRequestWithContext(ctx, method, r.API+"/repos/"+r.Name+path, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errUnsent, err)
	}
	q.Header = http.Header{"Authorization": {"Bearer " + token}, "Accept": {"application/vnd.github+json"}, "X-Github-Api-Version": {"2026-03-10"}}
	answer, err := providerops.Client(30 * time.Second).Do(q)
	if err != nil {
		return 0, err
	}
	defer answer.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(answer.Body, 32<<20))
	if err != nil {
		return 0, err
	} else if answer.StatusCode/100 != 2 { // the token goes first, or the cut could leave a part of it
		return answer.StatusCode, fmt.Errorf("GitHub answers %s: %.300q", answer.Status, strings.ReplaceAll(string(raw), token, "[token]"))
	}
	return answer.StatusCode, json.Unmarshal(raw, got)
}

// all reads every page of a list. One that can't be read whole is an error, because what is missing may be what is asked for.
func (r *Repo) all(ctx context.Context, path string) (out []thing, err error) {
	for page := 1; page <= 100; page++ {
		var some []thing
		if status, err := r.call(ctx, http.MethodGet, fmt.Sprintf("%s&per_page=100&page=%d", path, page), nil, &some); err != nil {
			return nil, err
		} else if status != http.StatusOK || some == nil {
			return nil, fmt.Errorf("GitHub answers %d, and not with a list", status)
		} else if len(some) == 0 {
			return out, nil
		}
		out = append(out, some...)
	}
	return nil, errors.New("the list has no end")
}
