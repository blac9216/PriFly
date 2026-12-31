//go:build linux

package prepared

import (
	"bytes"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/github/githubtest"
)

// GitHub is githubtest's, with a real repository behind it, rules for main, a check that always passes, and squash merges.
type GitHub struct {
	*githubtest.GitHub                  // its own address is the API without TLS
	Git                *httptest.Server // the repository alone, at /repository.git
	dir                string
	changes            []string
}

// Open starts one for the bare repository in the folder dir. Its caller calls Stop. A push needs the token, as the password, and can't
// go to main. Reading the repository needs none.
func Open(dir string) (*GitHub, error) {
	if _, err := git(dir, "config", "http.receivepack", "true"); err != nil {
		return nil, err
	}
	path, err := git(dir, "--exec-path")
	hook := []byte("#!/bin/sh\n# Git asks this about each branch of a push.\n[ \"$1\" != refs/heads/main ] || { echo 'main takes only pull requests'; exit 1; }\n")
	if err = errors.Join(err, os.MkdirAll(dir+"/hooks", 0o700), os.WriteFile(dir+"/hooks/update", hook, 0o700)); err != nil {
		return nil, err
	}
	_, key, err := ed25519.GenerateKey(nil) // httptest's own is the same everywhere, and its key is public
	if err != nil {
		return nil, err
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "prepared"}, NotAfter: time.Now().Add(72 * time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true}
	cert, err := x509.CreateCertificate(nil, about, about, key.Public(), key)
	if err != nil {
		return nil, err
	}
	g := &GitHub{GitHub: githubtest.Start(), dir: dir}
	g.Holds = func(branch string) string { return g.Read("rev-parse", "--verify", "refs/heads/"+branch) }
	api := g.Config.Handler
	g.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { g.serve(w, r, api) })
	files := &cgi.Handler{Path: path + "/git-http-backend", Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(dir), "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=app"}}
	g.Git = httptest.NewUnstartedServer(http.StripPrefix("/repository.git", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, token, _ := r.BasicAuth(); token != "the token" && (r.URL.Query().Get("service") == "git-receive-pack" || strings.HasSuffix(r.URL.Path, "/git-receive-pack")) {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/git-receive-pack") && string(body) != "0000" { // that asks only whether it may
			line, _, _ := strings.Cut(string(body), "\x00")
			g.note("push " + line[strings.LastIndex(line, " ")+1:])
		}
		r.URL.Path, r.Body, r.ContentLength, r.TransferEncoding = "/"+filepath.Base(dir)+r.URL.Path, io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
		files.ServeHTTP(w, r)
	})))
	g.Git.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: key}}}
	g.Git.StartTLS()
	return g, nil
}

// Stop ends it.
func (g *GitHub) Stop() { g.Git.Close(); g.Close() }

// Certificate is what a client of Git has to trust, as PEM.
func (g *GitHub) Certificate() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: g.Git.Certificate().Raw})
}

// Read is what git says about the repository, or "" if it fails.
func (g *GitHub) Read(args ...string) string { out, _ := git(g.dir, args...); return out }

// Changes are all requests that could change something, in order: pushes with the first branch that they name, and the API's.
func (g *GitHub) Changes() (all []string) {
	g.Do(func() { all = slices.Clone(g.changes) })
	return all
}

func (g *GitHub) pulls() (n int) { g.Do(func() { n = len(g.Pulls) }); return n }

func (g *GitHub) note(change string) { g.Do(func() { g.changes = append(g.changes, change) }) }

// commit is the one that a branch or an ID names, or "" if there is none.
func (g *GitHub) commit(name string) string {
	return g.Read("rev-parse", "--verify", "--quiet", name+"^{commit}")
}

// serve answers what api doesn't know: the rules, the checks, the commits and the merge. api's Mode and Reads have no effect on these.
func (g *GitHub) serve(w http.ResponseWriter, r *http.Request, api http.Handler) {
	path, ours := strings.CutPrefix(r.URL.Path, "/repos/"+githubtest.Name)
	if r.Method != http.MethodGet {
		g.note(r.Method + " " + path)
	}
	part, main := append(strings.Split(path, "/"), "", "", ""), g.Read("rev-parse", "main")
	refuse, answer := 0, any(nil)
	switch {
	case !ours || r.Header.Get("Authorization") != "Bearer the token" || r.Header.Get("X-Github-Api-Version") == "", r.Method != http.MethodGet && part[3] != "merge":
		api.ServeHTTP(w, r) // which refuses it, or knows the change
		return
	case path == "":
		answer = object{"id": 7, "allow_squash_merge": true}
	case path == "/branches/main":
		answer = object{"commit": object{"sha": main}, "protection": object{"enabled": false}}
	case path == "/rulesets/5":
		answer = object{"current_user_can_bypass": "never"}
	case path == "/rules/branches/main":
		if answer = []any{}; r.URL.Query().Get("page") != "2" {
			answer = []object{{"type": "non_fast_forward", "ruleset_id": 5}, {"type": "pull_request", "ruleset_id": 5, "parameters": object{"allowed_merge_methods": []string{"squash"}}},
				{"type": "required_status_checks", "ruleset_id": 5, "parameters": object{"strict_required_status_checks_policy": true, "required_status_checks": []object{{"context": "go", "integration_id": 1}}}}}
		}
	case part[1] == "pulls" && part[3] == "reviews":
		answer = []any{}
		if n, _ := strconv.Atoi(part[2]); n < 1 || n > g.pulls() {
			refuse = http.StatusNotFound
		}
	case part[1] == "compare":
		base, head, _ := strings.Cut(strings.TrimPrefix(path, "/compare/"), "...")
		if g.commit(base) == "" || g.commit(head) == "" {
			refuse = http.StatusNotFound
		}
		behind, _ := strconv.Atoi(g.Read("rev-list", "--count", head+".."+base))
		answer = object{"behind_by": behind}
	case part[1] == "commits" && g.commit(part[2]) == "":
		refuse = http.StatusUnprocessableEntity
	case part[1] == "commits" && part[3] == "check-runs":
		runs := []object{{"name": "go", "head_sha": part[2], "status": "completed", "conclusion": "success", "app": object{"id": 1}}}
		answer = object{"check_runs": runs[:map[bool]int{true: 0, false: 1}[r.URL.Query().Get("page") == "2"]]}
	case part[1] == "commits" && part[3] == "":
		answer = object{"commit": object{"message": g.Read("log", "-1", "--format=%B", part[2]), "tree": object{"sha": g.Read("rev-parse", part[2]+"^{tree}")}}}
	case r.Method == http.MethodPut && part[1] == "pulls" && part[3] == "merge":
		var ask struct{ SHA, Merge_method, Commit_title, Commit_message string }
		refuse = http.StatusMethodNotAllowed // also for a way to merge that the rules don't allow
		if json.NewDecoder(r.Body).Decode(&ask) == nil && ask.Merge_method == "squash" {
			refuse = g.merge(part[2], ask.SHA, ask.Commit_title, ask.Commit_message)
		}
		answer = object{"merged": true, "sha": g.Read("rev-parse", "main")}
	default:
		api.ServeHTTP(w, r)
		return
	}
	if refuse != 0 {
		http.Error(w, "no", refuse)
		return
	}
	json.NewEncoder(w).Encode(answer)
}

// merge puts the contents of the commit sha onto main as one new commit, if it is what an open pull request holds, on the newest main.
// Else it returns the status that GitHub refuses it with.
func (g *GitHub) merge(number, sha, title, message string) (refuse int) {
	g.Do(func() {
		n, _ := strconv.Atoi(number)
		main := g.Read("rev-parse", "main")
		if n < 1 || n > len(g.Pulls) {
			refuse = http.StatusNotFound
			return
		}
		p := g.Pulls[n-1]
		if refuse = http.StatusMethodNotAllowed; p.State != "open" {
			return
		} else if sha == "" || g.Holds(p.Head) != sha {
			refuse = http.StatusConflict
			return
		} else if g.Read("merge-base", main, sha) != main {
			return
		}
		made := g.Read("commit-tree", sha+"^{tree}", "-p", main, "-m", title, "-m", message)
		if _, err := git(g.dir, "update-ref", "refs/heads/main", made, main); made != "" && err == nil {
			p.State, p.SHA, p.Merged, refuse = "closed", sha, made, 0
		}
	})
	return refuse
}
