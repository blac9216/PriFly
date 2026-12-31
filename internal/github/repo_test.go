package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/blac9216/PriFly/internal/github/githubtest"
	"github.com/blac9216/PriFly/internal/providerops"
)

var ctx = context.Background()

func repo(g *githubtest.GitHub) *Repo {
	return &Repo{API: g.URL, Name: githubtest.Name, Remote: "the remote", Login: githubtest.Login, Token: func(context.Context) (string, error) { return "the token", nil }}
}

const every = "/pulls?state=all&head=one:h"

func TestOneRequest(t *testing.T) {
	g := githubtest.Open(t) // it answers nobody without the token and the version
	r, ask := repo(g), map[string]string{"title": "x", "body": "y", "head": "h", "base": "main"}
	var got thing
	if status, err := r.call(ctx, http.MethodPost, "/pulls", ask, &got); err != nil || status != http.StatusCreated || got.Number != 1 || got.State != "open" || got.Title != "x" || got.Body != "y" ||
		got.User.Login != githubtest.Login || got.Head.Ref != "h" || got.Head.SHA != g.SHA || got.Head.Repo.FullName != githubtest.Name || got.Base.Ref != "main" {
		t.Error(status, err, got)
	}
	for mode, want := range map[string]int{"403": 403, "500": 500, "half a reply": http.StatusCreated, "no reply": 0, "lost": 0} {
		g.Do(func() { g.Mode, g.Asked = mode, nil })
		status, err := r.call(ctx, http.MethodPost, "/pulls", map[string]string{"head": mode}, &got)
		if g.Do(func() {}); err == nil || errors.Is(err, errUnsent) || status != want || len(g.Asked) != 1 {
			t.Errorf("%s: %d %v, %s", mode, status, err, g)
		}
	}
	g.Do(func() { g.Mode, g.Asked = "", nil })
	none, gone, odd := *r, errors.New("gone"), *r
	none.Token, odd.API = func(context.Context) (string, error) { return "", gone }, "no address: "
	_, noToken := none.call(ctx, http.MethodPost, "/pulls", ask, &got)
	_, noAddress := odd.call(ctx, http.MethodPost, "/pulls", ask, &got)
	_, noText := r.call(ctx, http.MethodPost, "/pulls", func() {}, &got)
	for i, err := range []error{noToken, noAddress, noText} {
		if !errors.Is(err, errUnsent) || i == 0 && !errors.Is(err, gone) || len(g.Asked) != 0 {
			t.Error("before anything is sent:", err, g)
		}
	}
}

func TestAWholeList(t *testing.T) {
	g := githubtest.Open(t)
	r := repo(g)
	for i := range 250 {
		g.Pulls = append(g.Pulls, &githubtest.Thing{Number: int64(i + 1), State: "closed", Head: "h", Repo: githubtest.Name})
	}
	all, err := r.all(ctx, every)
	if err != nil || len(all) != 250 {
		t.Fatal(len(all), "of 250 are read:", err)
	}
	for i, one := range all {
		if one.Number != int64(i+1) {
			t.Fatal(one.Number, "instead of", i+1)
		}
	}
	if none, err := r.all(ctx, "/pulls?state=all&head=one:x"); err != nil || len(none) != 0 {
		t.Error("there are none:", none, err)
	}
	for _, reads := range []string{"404", "403", "500", "endless", "half a reply"} {
		g.Do(func() { g.Reads = reads })
		if all, err := r.all(ctx, every); err == nil || all != nil {
			t.Error("a list that can't be read whole says nothing:", reads, len(all))
		}
	}
}

// Answers that GitHub doesn't give, but something on the way could.
func TestAnOddAnswer(t *testing.T) {
	var asked int
	var status int
	var body, length string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked++; status == http.StatusTemporaryRedirect {
			w.Header().Set("Location", "/there")
		} else if length != "" {
			w.Header().Set("Content-Length", length)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	defer s.Close()
	r := &Repo{API: s.URL, Name: githubtest.Name, Token: func(context.Context) (string, error) { return "the token", nil }}
	for _, c := range []struct {
		status int
		body   string
	}{{200, "null"}, {200, `{"message":"no"}`}, {200, ""}, {200, "[" + strings.Repeat(" ", 32<<20) + "]"}, {202, "[]"}, {203, "[]"}, {204, ""}, {206, "[]"}, {307, "[]"}, {403, "you sent: the token"}} {
		asked, status, body = 0, c.status, c.body
		if all, err := r.all(ctx, every); err == nil || all != nil || asked != 1 || strings.Contains(err.Error(), "the token") {
			t.Errorf("%d %.20q, asked %d times: %v, %v", c.status, c.body, asked, all, err)
		}
	}
	status, body = 500, `{"number":1}`
	if now, err := r.call(ctx, http.MethodGet, "/pulls/1", nil, new(thing)); err == nil || now != 500 {
		t.Error("it is no success:", now, err)
	}
	status, body, length = 200, "[]", "9"
	if now, err := r.call(ctx, http.MethodGet, "/pulls", nil, new([]thing)); err == nil || now != 0 {
		t.Error("the rest of it didn't come:", now, err)
	}
}

// Something broken on the way may put the token anywhere. Go's client says most of these in its own errors.
func TestNoErrorHoldsTheToken(t *testing.T) {
	var answer string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		fmt.Fprint(c, "HTTP/1.1 "+answer+"\r\nConnection: close\r\n\r\n"+strings.Repeat("x", 295)+"secret")
		c.Close()
	}))
	defer s.Close()
	r := &Repo{API: s.URL, Name: githubtest.Name, Token: func(context.Context) (string, error) { return "secret", nil }}
	for _, answer = range []string{"403 secret", "403 No", "302 Found\r\nLocation: http://[secret", "200 OK\r\nsecret", "200 OK\r\nContent-Length: secret", "200 OK\r\nTransfer-Encoding: secret"} {
		_, err := r.call(ctx, http.MethodGet, "/pulls", nil, new([]thing))
		if said := fmt.Sprintf("%v %+v %#v", err, err, err); err == nil || errors.Unwrap(err) != nil || strings.Contains(said, "secr") || !strings.Contains(said, "[tok") {
			t.Errorf("%q: %s", answer, said)
		}
	}
	r.API += "/secret" // so it is in this error too
	soon, cancel := context.WithTimeout(ctx, 0)
	defer cancel()
	if _, err := r.call(soon, http.MethodGet, "/pulls", nil, new([]thing)); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errUnsent) || strings.Contains(err.Error(), "secret") {
		t.Error("it doesn't say what it was:", err)
	}
}

func numbered(t thing) string { return fmt.Sprint("number ", t.Number) }

// asks makes a pull request as one obligation would.
func asks(r *Repo, id string) providerops.Outcome {
	return r.change(ctx, http.MethodPost, "/pulls", map[string]string{"title": "x", "body": "What it does.\n\n" + marker(id), "head": "h", "base": "main"}, id, numbered, func() ([]thing, error) { return r.all(ctx, every) })
}

// Whatever comes back, one change is asked for once, and is taken for made or refused only if that is proved.
func TestWhatAnAnswerProves(t *testing.T) {
	const made, refused, unknown = "made", "refused", "unknown"
	type c struct{ mode, then, want string } // the answer, and how reads go from then on
	all := []c{{"", "", made}, {"lost", "", unknown}, {"no reply", "", unknown}, {"half a reply", "", unknown}, {"an odd reply", "", unknown}, {"500", "", unknown}, {"502", "", unknown}, {"409", "", unknown},
		{"done, but 422", "", made}, {"done, but 403", "502", unknown}, {"403", "502", unknown}, {"403", "endless", unknown}, {"no token", "", refused}} // the refusal of the second of two proves nothing of the first
	for _, mode := range []string{"400", "401", "403", "404", "410", "422", "429"} {
		all = append(all, c{mode, "", refused})
	}
	for _, c := range all {
		g, asked := githubtest.Open(t), 1
		g.Mode, g.Then = c.mode, c.then
		r := repo(g)
		if c.mode == "no token" {
			asked, r.Token = 0, func(context.Context) (string, error) { return "", errors.New("no token") }
		}
		got, is := asks(r, "a"), unknown
		g.Do(func() {}) // its last answer is over, so its state can be read
		if got.Done && strings.HasPrefix(got.Evidence, "number 1") && strings.Contains(got.Evidence, "GitHub answers 201 ") == (c.mode == "") && got.Why == "" {
			is = made
		} else if !got.Done && got.Evidence != "" && got.Why == "" {
			is = refused
		} else if got.Done || got.Evidence != "" || got.Why == "" {
			t.Errorf("%+v: it says two things: %+v", c, got)
		}
		if is != c.want || len(g.Asked) != asked || strings.Contains(fmt.Sprint(got), "the token") || (asked == 0) != strings.HasPrefix(got.Evidence, providerops.Unsent) {
			t.Errorf("%+v: %s %+v, %s", c, is, got, g)
		}
		if strings.HasSuffix(c.mode, " reply") && c.mode != "no reply" && !strings.Contains(got.Why, `GitHub answers 201 Created: "{\"`) {
			t.Errorf("%+v: it doesn't say what came: %s", c, got.Why)
		}
		status := strings.TrimPrefix(c.mode, "done, but ")
		if _, err := strconv.Atoi(status); (err == nil || c.mode == "no token") && is != made {
			if said := got.Evidence + got.Why; !strings.Contains(said, status) || !strings.Contains(said, strings.Replace(c.then, "endless", "no end", 1)) {
				t.Errorf("%+v: it doesn't say why: %s", c, said)
			}
		}
	}
}

// The whole answer is read to judge it, and only its start is saved.
func TestALongAnswer(t *testing.T) {
	long := strings.Repeat("é", 5<<19)
	var status int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, "[]")
			return
		}
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"node_id":"xy the token","title":%q,"user":{"login":%q},"body":%q,"number":1}`, long, githubtest.Login, marker("a"))
	}))
	defer s.Close()
	r := &Repo{API: s.URL, Name: githubtest.Name, Login: githubtest.Login, Token: func(context.Context) (string, error) { return "the token", nil }}
	for _, status = range []int{201, 422, 500} {
		got := asks(r, "a")
		said := got.Evidence + got.Why
		if got.Done != (status == 201) || (got.Why != "") != (status == 500) || len(said) > 600 || !utf8.ValidString(said) || !strings.Contains(said, fmt.Sprintf("answers %d ", status)) ||
			!strings.Contains(said, `xy [token]\",\"title`) || !strings.Contains(said, "é [cut: it has 5242") {
			t.Errorf("%d: %.900s", status, fmt.Sprint(got))
		}
	}
	status = 201
	if got := asks(r, "b"); got.Done || len(got.Why) > 600 || !strings.Contains(got.Why, `answers 201 Created: "{\"node_id\":\"xy [token]\"`) || !strings.Contains(got.Why, "é [cut: it has 5242") {
		t.Errorf("something else was made: %.900s", fmt.Sprint(got))
	}
	says := func(thing) string { return long }
	got := []providerops.Outcome{r.change(ctx, http.MethodPost, "/pulls", nil, "a", says, func() ([]thing, error) { return nil, errors.New(long) })}
	for _, all := range [][]thing{{{Body: marker("a")}}, nil} {
		seen, _ := (&Repo{}).find(all, map[bool]error{true: errors.New(long)}[all == nil], "a", says)
		got = append(got, seen)
	}
	status = 422
	got = append(got, r.change(ctx, http.MethodPost, "/pulls", nil, "a", says, func() ([]thing, error) { return nil, errors.New(long) }))
	for i, one := range got {
		if said := one.Evidence + one.Why; len(said) < 1900 || len(said) > 2100 || !strings.Contains(said, "[cut: it has ") {
			t.Errorf("%d: %d bytes, %.100s", i, len(said), said)
		}
	}
}

// Many are there, on several pages, and some look like the one that is meant.
func TestWhichOneItIs(t *testing.T) {
	g := githubtest.Open(t)
	r := repo(g)
	for i := range 250 {
		g.Pulls = append(g.Pulls, &githubtest.Thing{Number: int64(i + 1), State: "closed", Head: "h", Login: githubtest.Login, Repo: githubtest.Name, Body: marker(fmt.Sprint(i))})
	}
	g.Pulls[3].Body, g.Pulls[3].Login = marker("a"), "x"
	g.Pulls[4].Body = marker("a") + " is what it says"
	look := func() (providerops.Outcome, bool) {
		all, err := r.all(ctx, every)
		return r.find(all, err, "a", numbered)
	}
	if got, none := look(); !none || got.Done || got.Evidence != "" || got.Why == "" {
		t.Error("none is meant:", got)
	}
	g.Pulls[7].Body, g.Pulls[240].Body = marker("a"), "Text.\n\n"+marker("a")+"\r\n"
	if got, none := look(); none || got.Done || got.Why != "2 have its marker" {
		t.Error("two are:", got)
	}
	g.Pulls[7].Body = ""
	if got, none := look(); none || !got.Done || got.Evidence != "number 241" {
		t.Error("one is:", got)
	}
	g.Pulls = append(g.Pulls, g.Pulls[240])
	if got, none := look(); none || !got.Done || got.Evidence != "number 241" {
		t.Error("one is, and it comes twice:", got)
	}
	comment := thing{Body: marker("a")} // it has no number
	comment.User.Login = r.Login
	if got, none := r.find([]thing{comment, comment}, nil, "a", numbered); none || got.Done || got.Why != "2 have its marker" {
		t.Error("nobody can tell whether these are one:", got)
	}
	for _, reads := range []string{"404", "endless"} {
		g.Reads = reads
		if got, none := look(); none || got.Done || got.Why == "" {
			t.Error(reads, got)
		}
	}
}

func init() { providerops.Later = func(context.Context, time.Duration) error { return nil } }

// The refusal of the second of two comes while GitHub still makes what the first asked for.
func TestARefusalWaitsForTheFirst(t *testing.T) {
	defer func(was func(context.Context, time.Duration) error) { providerops.Later = was }(providerops.Later)
	g := githubtest.Open(t)
	r, gone := repo(g), errors.New("gone")
	for id, how := range []error{nil, gone} {
		id, asked := fmt.Sprint(id), 0
		g.Do(func() { g.Mode = "422" })
		providerops.Later = func(_ context.Context, wait time.Duration) error {
			if asked++; wait != 15*time.Second {
				t.Error(wait)
			}
			if g.Do(func() { g.Mode, g.Pulls = "", nil }); how == nil {
				asks(r, id)
			}
			return how
		}
		if got := asks(r, id); asked != 1 || got.Done != (how == nil) || how != nil && (got.Evidence != "" || !strings.Contains(got.Why, "gone") || !strings.Contains(got.Why, "422")) {
			t.Errorf("%v, %d: %+v", how, asked, got)
		}
	}
}
