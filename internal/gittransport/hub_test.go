//go:build linux

package gittransport

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// github is a stand-in for the provider: Git's own server, over HTTPS, with a credential.
type github struct {
	worker // whose tree has what is there
	c      *Hub
	dir    string       // of the repository there
	pushes atomic.Int32 // the requests that could change something
}

// there gives a provider that has what the copy has.
func there(t *testing.T) (g *github, base string) {
	t.Helper()
	c, base, w := begin(t)
	top := filepath.Dir(w.tree)
	g = &github{worker: w, dir: top + "/there/repository.git"}
	there := worker{t, g.dir}
	w.git("init", "-q", "--bare", "-b", "main", g.dir)
	there.git("config", "http.receivepack", "true")
	w.git("push", "-q", g.dir, "main")
	backend := &cgi.Handler{Path: w.git("--exec-path") + "/git-http-backend", Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(g.dir), "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=app"}}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, token, _ := r.BasicAuth(); user != "x-access-token" || token != "the token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if path, ok := strings.CutPrefix(r.URL.Path, "/moved"); ok {
			http.Redirect(w, r, path+"?"+r.URL.RawQuery, http.StatusFound)
			return
		}
		body, _ := io.ReadAll(r.Body) // CGI has to know how long it is
		r.Body, r.ContentLength, r.TransferEncoding = io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
		if strings.HasSuffix(r.URL.Path, "/git-receive-pack") && string(body) != "0000" { // Git asks with that if it may send a large one
			g.pushes.Add(1)
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	w.write("../ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
	g.c = &Hub{Copy: *c, Remote: s.URL + "/repository.git", env: []string{"GIT_SSL_CAINFO=" + top + "/ca.pem"}, Token: func(context.Context) (string, error) { return "the token", nil }}
	return g, base
}

func TestRefresh(t *testing.T) {
	g, base := there(t)
	there := worker{t, g.dir}
	if at, err := g.c.Refresh(ctx, "main"); err != nil || at != base {
		t.Error(at, err)
	}
	next := g.commit("src/a.go", "x\n")
	g.git("push", "-q", g.dir, "main")
	g.git("push", "-q", g.dir, "main:refs/tags/v1")
	g.c.Dir += ".new"
	if at, err := g.c.Refresh(ctx, "main"); err != nil || at != next {
		t.Error("into a new copy:", at, err)
	}
	if refs, err := ask(ctx, g.c.Dir, "for-each-ref", "--format=%(refname)"); err != nil || refs != "refs/provider/main" {
		t.Errorf("the copy has %q: %v", refs, err)
	}
	there.git("update-ref", "refs/heads/main", base)
	if at, err := g.c.Refresh(ctx, "main"); err != nil || at != base {
		t.Error("the branch was set back there:", at, err)
	}
	there.git("update-ref", "refs/odd/refs/heads/one", base)
	for branch, want := range map[string]string{"main": base, "none": "", "one": "refused"} { // the last one is another ref, whose name ends like the branch's
		if at, err := g.c.at(ctx, branch); at != want && want != "refused" || (err != nil) != (want == "refused") {
			t.Errorf("%s holds %q: %v", branch, at, err)
		}
	}
	moved := *g.c
	moved.Remote = strings.Replace(g.c.Remote, "/repository", "/moved/repository", 1)
	if _, err := moved.Refresh(ctx, "main"); err == nil {
		t.Error("it went where it was sent on to")
	}
	for _, branch := range []string{"none", "a..b", ""} {
		if at, err := g.c.Refresh(ctx, branch); err == nil {
			t.Errorf("%q: %s", branch, at)
		}
	}
	g.c.Token = func(context.Context) (string, error) { return "another", nil }
	for _, ask := range []func(context.Context, string) (string, error){g.c.Refresh, g.c.at} {
		if at, err := ask(ctx, "main"); err == nil || strings.Contains(err.Error(), "another") {
			t.Error("with a wrong token:", at, err)
		}
	}
	g.c.Token = func(context.Context) (string, error) { return "the token", io.ErrNoProgress }
	if at, err := g.c.at(ctx, "main"); !errors.Is(err, io.ErrNoProgress) {
		t.Error("without a token:", at, err)
	}
}

// Others can read what a program was called with.
func TestTheCredentialIsNoArgument(t *testing.T) {
	g, _ := there(t)
	real, err := exec.LookPath("git")
	g.must(err)
	g.write("../bin/git", "#!/bin/sh\necho \"$GIT_TERMINAL_PROMPT $@\" >>"+g.tree+"/../called\nenv >>"+g.tree+"/../env\nexec "+real+" \"$@\"\n")
	t.Setenv("PATH", filepath.Dir(g.tree)+"/bin:"+os.Getenv("PATH"))
	_, err = g.c.Refresh(ctx, "main")
	g.must(err)
	called, err := os.ReadFile(g.tree + "/../called")
	if g.must(err); !strings.Contains(string(called), "\n0 --git-dir=") || strings.Contains(string(called), "the token") || strings.Contains(string(called), "Authorization") {
		t.Errorf("%s", called)
	}
	env, err := os.ReadFile(g.tree + "/../env")
	if g.must(err); !strings.Contains(string(env), "_4=http."+g.c.Remote+".extraHeader\n") || !strings.Contains(string(env), "=Connection: close\n") {
		t.Error("the credential is not for this repository alone, or a connection is used again")
	}
}
