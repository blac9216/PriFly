package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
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

	AppID        int64 // by which GitHub names it as the source of a check
	Installation int64
	Permissions  map[string]string // what the App was given, as its sign-in checks it
	Reviewers    []string          // who may approve a pull request at GitHub for PriFly. The App itself can't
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

	said string // the status and the start of the answer that shows it
}

// What is saved of an answer: excerpt bytes of GitHub's words, which hold its reason, or the ID and the address of what was
// made, as they come first; and at most limit bytes in all, room for two answers and what PriFly says itself.
const excerpt, limit = 300, 2000

// short cuts a text, and says so.
func short(s string, most int) string {
	if len(s) <= most {
		return s
	}
	return fmt.Sprintf("%s [cut: it has %d bytes]", strings.ToValidUTF8(s[:most], ""), len(s))
}

// refusals are the answers by which GitHub says that it did not do what was asked. Any other may come from something on
// the way, or after the change.
var refusals = []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone, http.StatusUnprocessableEntity, http.StatusTooManyRequests}

// second is how long a refusal waits for another copy of the same request, before the list is read. GitHub ends a request
// that it hasn't carried out after 10 seconds.
const second = 15 * time.Second

// errUnsent is wrapped by an error from before anything was sent.
var errUnsent = errors.New(strings.TrimSuffix(providerops.Unsent, ": "))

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
	}
	// The token goes first, or a cut could leave a part of it.
	hide := strings.NewReplacer(token, "[token]").Replace
	said := fmt.Sprintf("GitHub answers %s: %q", short(hide(answer.Status), excerpt), short(hide(string(raw)), excerpt))
	if answer.StatusCode/100 != 2 {
		return answer.StatusCode, errors.New(said)
	}
	if one, ok := got.(*thing); ok {
		one.said = said
	}
	if err := json.Unmarshal(raw, got); err != nil {
		return answer.StatusCode, fmt.Errorf("%s: %w", said, err)
	}
	return answer.StatusCode, nil
}

// all reads every page of a list of pull requests or comments.
func (r *Repo) all(ctx context.Context, path string) ([]thing, error) {
	return pages[thing](ctx, r, path, "")
}

// pages reads every page of a list. One that can't be read whole is an error, because what is missing may be what is asked
// for. Some of GitHub's lists come in an object, below a name.
func pages[T any](ctx context.Context, r *Repo, path, name string) (out []T, err error) {
	for page := 1; page <= 100; page++ {
		var raw json.RawMessage
		status, err := r.call(ctx, http.MethodGet, fmt.Sprintf("%s&per_page=100&page=%d", path, page), nil, &raw)
		if err == nil && name != "" {
			var in map[string]json.RawMessage
			err = json.Unmarshal(raw, &in)
			raw = in[name]
		}
		if err != nil {
			return nil, err
		}
		var some []T
		if status != http.StatusOK || json.Unmarshal(raw, &some) != nil || some == nil {
			return nil, fmt.Errorf("GitHub answers %d, and not with a list", status)
		} else if len(some) == 0 {
			return out, nil
		}
		out = append(out, some...)
	}
	return nil, errors.New("the list has no end")
}

// marker ends the text of what an obligation made, or changed last. By it, the effect is found again.
func marker(id string) string { return "<!-- prifly: " + id + " -->" }

// made says whether t is what the obligation made: the App's own, and with its marker.
func (r *Repo) made(t thing, id string) bool {
	return t.User.Login == r.Login && strings.HasSuffix(strings.TrimSpace(t.Body), marker(id))
}

// change sends one change, once, and says what is known of it then. list reads where its effect would be.
//
// A refusal proves nothing by itself: something on the way may have sent the request twice, and then this is the answer to
// the second. It counts once the first can't be on its way any more, and the list was read, whole, and holds no effect.
func (r *Repo) change(ctx context.Context, method, path string, ask any, id string, says func(thing) string, list func() ([]thing, error)) (now providerops.Outcome) {
	defer func() { now.Evidence, now.Why = short(now.Evidence, limit), short(now.Why, limit) }()
	var got thing
	status, err := r.call(ctx, method, path, ask, &got)
	switch {
	case errors.Is(err, errUnsent):
		return providerops.Outcome{Evidence: err.Error()}
	case err == nil && r.made(got, id):
		return providerops.Outcome{Done: true, Evidence: says(got) + "\n" + got.said}
	case err == nil:
		return providerops.Outcome{Why: "the answer to it doesn't show it: " + got.said}
	case !slices.Contains(refusals, status):
		return providerops.Outcome{Why: fmt.Sprintf("the answer to it doesn't show it: %v", err)}
	}
	if gone := providerops.Later(ctx, second); gone != nil {
		return providerops.Outcome{Why: fmt.Sprintf("it was refused (%v), and nobody waited to see whether it was sent twice: %v", err, gone)}
	}
	all, unread := list()
	seen, none := r.find(all, unread, id, says)
	if none {
		return providerops.Outcome{Evidence: "it was refused: " + err.Error()}
	} else if !seen.Done {
		seen.Why = fmt.Sprintf("it was refused (%v), but %s", err, seen.Why)
	}
	return seen
}

// find looks for what an obligation made. Only exactly one proves anything: of two nobody knows which one is meant, and
// none may still come. none says that the whole list was read and holds none.
func (r *Repo) find(all []thing, err error, id string, says func(thing) string) (seen providerops.Outcome, none bool) {
	defer func() { seen.Evidence, seen.Why = short(seen.Evidence, limit), short(seen.Why, limit) }()
	var ours []thing
	for _, t := range all { // one can come twice: what is made while the pages are read moves the others. Without a number nobody can tell
		if r.made(t, id) && !slices.ContainsFunc(ours, func(o thing) bool { return o.Number == t.Number && t.Number != 0 }) {
			ours = append(ours, t)
		}
	}
	if err != nil {
		return providerops.Outcome{Why: fmt.Sprintf("it can't be looked for: %v", err)}, false
	} else if len(ours) != 1 {
		return providerops.Outcome{Why: fmt.Sprintf("%d have its marker", len(ours))}, len(ours) == 0
	}
	return providerops.Outcome{Done: true, Evidence: says(ours[0])}, false
}
