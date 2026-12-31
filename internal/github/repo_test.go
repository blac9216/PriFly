package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/github/githubtest"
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
