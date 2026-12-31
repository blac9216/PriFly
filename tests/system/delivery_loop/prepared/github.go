//go:build linux

package prepared

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/blac9216/PriFly/internal/github/githubtest"
)

// GitHub is githubtest's, with a real repository behind it, rules for main, a check that always passes, and squash merges.
type GitHub struct {
	*githubtest.GitHub                  // its own address is the API without TLS
	Git                *httptest.Server // the repository, at /repository.git, and the API too
	dir                string
	changes            []string
}

// Open starts one for the bare repository in the folder dir. Its caller calls Stop.
func Open(dir string) (*GitHub, error) {
	if _, err := git(dir, "config", "http.receivepack", "true"); err != nil {
		return nil, err
	}
	path, err := git(dir, "--exec-path")
	if err != nil {
		return nil, err
	}
	g := &GitHub{GitHub: githubtest.Start(), dir: dir}
	g.Holds = func(branch string) string { return g.Read("rev-parse", "--verify", "refs/heads/"+branch) }
	api := g.Config.Handler
	g.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { g.serve(w, r, api) })
	files := &cgi.Handler{Path: path + "/git-http-backend", Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(dir), "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=app"}}
	g.Git = httptest.NewTLSServer(http.StripPrefix("/repository.git", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/git-receive-pack") && string(body) != "0000" { // that asks only whether it may
			line, _, _ := strings.Cut(string(body), "\x00")
			g.note("push " + line[strings.LastIndex(line, " ")+1:])
		}
		r.URL.Path, r.Body, r.ContentLength, r.TransferEncoding = "/"+filepath.Base(dir)+r.URL.Path, io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
		files.ServeHTTP(w, r)
	})))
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

func (g *GitHub) note(change string) { g.Do(func() { g.changes = append(g.changes, change) }) }

// serve answers what api doesn't know: the rules, the checks, the commits and the merge. api's Mode and Reads have no effect on these.
func (g *GitHub) serve(w http.ResponseWriter, r *http.Request, api http.Handler) {
	path, ours := strings.CutPrefix(r.URL.Path, "/repos/"+githubtest.Name)
	if r.Method != http.MethodGet {
		g.note(r.Method + " " + path)
	}
	part, main := append(strings.Split(path, "/"), "", ""), g.Read("rev-parse", "main")
	var answer any
	switch {
	case !ours || r.Header.Get("Authorization") != "Bearer the token" || r.Header.Get("X-Github-Api-Version") == "":
		api.ServeHTTP(w, r) // which refuses it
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
	case strings.HasSuffix(path, "/reviews"):
		answer = []any{}
	case part[1] == "compare":
		base, head, _ := strings.Cut(part[2], "...")
		behind, _ := strconv.Atoi(g.Read("rev-list", "--count", head+".."+base))
		answer = object{"behind_by": behind}
	case strings.HasSuffix(path, "/check-runs"):
		runs := []object{{"name": "go", "head_sha": part[2], "status": "completed", "conclusion": "success", "app": object{"id": 1}}}
		answer = object{"check_runs": runs[:map[bool]int{true: 0, false: 1}[r.URL.Query().Get("page") == "2"]]}
	case part[1] == "commits":
		answer = object{"commit": object{"message": g.Read("log", "-1", "--format=%B", part[2]), "tree": object{"sha": g.Read("rev-parse", part[2]+"^{tree}")}}}
	case r.Method == http.MethodPut && strings.HasSuffix(path, "/merge"):
		var ask struct{ SHA, Merge_method, Commit_title, Commit_message string }
		status := http.StatusMethodNotAllowed // also for a way to merge that the rules don't allow
		if json.NewDecoder(r.Body).Decode(&ask) == nil && ask.Merge_method == "squash" {
			status = g.merge(part[2], ask.SHA, ask.Commit_title, ask.Commit_message)
		}
		if status != http.StatusOK {
			http.Error(w, "not merged", status)
			return
		}
		answer = object{"merged": true, "sha": g.Read("rev-parse", "main")}
	default:
		api.ServeHTTP(w, r)
		return
	}
	json.NewEncoder(w).Encode(answer)
}

// merge puts the contents of the commit sha onto main as one new commit, if it is what an open pull request holds, on the newest main.
// Else it returns the status that GitHub refuses it with.
func (g *GitHub) merge(number, sha, title, message string) (status int) {
	g.Do(func() {
		n, _ := strconv.Atoi(number)
		main := g.Read("rev-parse", "main")
		if n < 1 || n > len(g.Pulls) {
			status = http.StatusNotFound
			return
		}
		p := g.Pulls[n-1]
		if status = http.StatusMethodNotAllowed; p.State != "open" {
			return
		} else if sha == "" || g.Holds(p.Head) != sha {
			status = http.StatusConflict
			return
		} else if g.Read("merge-base", main, sha) != main {
			return
		}
		made := g.Read("commit-tree", sha+"^{tree}", "-p", main, "-m", title, "-m", message)
		if _, err := git(g.dir, "update-ref", "refs/heads/main", made, main); made != "" && err == nil {
			p.State, p.SHA, p.Merged, status = "closed", sha, made, http.StatusOK
		}
	})
	return status
}
