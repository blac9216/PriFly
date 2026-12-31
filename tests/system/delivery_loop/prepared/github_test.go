//go:build linux

package prepared

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/github/githubtest"
)

func between(text, from, to string) string {
	_, text, _ = strings.Cut(text, from)
	text, _, _ = strings.Cut(text, to)
	return text
}

// The stand-in merges exactly the commit that was asked for, and only an open pull request on the newest main.
func TestGitHubMergesWhatWasAskedFor(t *testing.T) {
	dir, first := begin(t)
	if _, err := Open(t.TempDir()); err == nil {
		t.Error("it opens a folder without a repository")
	}
	g, err := Open(dir)
	ok(t, err)
	defer g.Stop()
	other, err := Open(dir)
	ok(t, err)
	if other.Stop(); bytes.Equal(g.Certificate(), other.Certificate()) {
		t.Error("two starts have the same certificate")
	}
	ca, tree := t.TempDir()+"/ca.pem", t.TempDir()
	ok(t, os.WriteFile(ca, g.Certificate(), 0o600))
	head := "http.extraHeader=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:the token"))
	run := func(args ...string) string {
		out, err := git(tree, append([]string{"-c", "http.sslCAInfo=" + ca, "-c", head}, args...)...)
		ok(t, err)
		return out
	}
	large := make([]byte, 2<<20) // Git asks whether it may push before it sends that much
	rand.Read(large)
	run("clone", "-q", g.Git.URL+"/repository.git", ".")
	push := func(branch, text string) string {
		commit, err := commits(tree, map[string][]byte{branch: append([]byte(text), large...)}, text)
		ok(t, err)
		run("push", "-q", "origin", "HEAD:refs/heads/"+branch)
		return commit
	}
	ask := func(method, path string, body object) (int, string) {
		raw, _ := json.Marshal(body)
		r, _ := http.NewRequest(method, g.URL+"/repos/"+githubtest.Name+path, bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer the token")
		r.Header.Set("X-Github-Api-Version", "2022-11-28")
		a, err := http.DefaultClient.Do(r)
		ok(t, err)
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(b)
	}
	merge := func(number, sha, how string, want int) {
		t.Helper()
		before := g.Read("rev-parse", "main")
		status, said := ask("PUT", "/pulls/"+number+"/merge", object{"sha": sha, "merge_method": how, "commit_title": "T (#" + number + ")", "commit_message": "M"})
		if status != want || want == http.StatusOK && !strings.Contains(said, g.Read("rev-parse", "main")) {
			t.Errorf("merging %s of %s: %d %s, want %d", sha, number, status, said, want)
		}
		if same := before == g.Read("rev-parse", "main"); same != (want != http.StatusOK) {
			t.Error("main stays:", same)
		}
	}
	old := push("one", "1")
	one := push("one", "1b")
	ask("POST", "/pulls", object{"head": "one", "base": "main", "title": "One"})
	run("reset", "-q", "--hard", first)
	two := push("feature/two", "2")
	ask("POST", "/pulls", object{"head": "feature/two", "base": "main", "title": "Two"})

	merge("1", old, "squash", http.StatusConflict) // the branch has moved
	merge("1", one, "rebase", http.StatusMethodNotAllowed)
	merge("3", one, "squash", http.StatusNotFound)
	g.Do(func() { g.Pulls[0].State = "closed" })
	merge("1", one, "squash", http.StatusMethodNotAllowed)
	g.Do(func() { g.Pulls[0].State = "open" })
	merge("1", one, "squash", http.StatusOK)
	merge("2", two, "squash", http.StatusMethodNotAllowed) // main has moved
	is(t, "main", g.Read("log", "--format=%s/%b/%T", "main~1..main"), "T (#1)/M\n/"+g.Read("rev-parse", one+"^{tree}"))
	is(t, "main's parent", g.Read("rev-parse", "main~1"), first)
	_, shown := ask("GET", "/pulls/1", nil)
	is(t, "the pull request", between(shown, `"merge_commit_sha":"`, `"`)+between(shown, `"state":"`, `"`), g.Read("rev-parse", "main")+"closed")
	_, shown = ask("GET", "/pulls/2", nil)
	is(t, "what the other one holds", between(shown, `"sha":"`, `"`), two)
	is(t, "the changes", strings.Join(g.Changes(), ", "), "push refs/heads/one, push refs/heads/one, POST /pulls, push refs/heads/feature/two, POST /pulls, PUT /pulls/1/merge, PUT /pulls/1/merge, PUT /pulls/3/merge, PUT /pulls/1/merge, PUT /pulls/1/merge, PUT /pulls/2/merge")

	main := g.Read("rev-parse", "main")
	if status, _ := ask("DELETE", "/branches/main", nil); status != http.StatusNotFound {
		t.Errorf("a change that it doesn't know: %d", status)
	}
	for path, want := range map[string]string{ // what a client reads before it merges
		"":                                       `{"allow_squash_merge":true,"id":7}`,
		"/branches/main":                         `{"commit":{"sha":"` + main + `"},"protection":{"enabled":false}}`,
		"/rulesets/5":                            `{"current_user_can_bypass":"never"}`,
		"/rules/branches/main":                   `[{"ruleset_id":5,"type":"non_fast_forward"},{"parameters":{"allowed_merge_methods":["squash"]},"ruleset_id":5,"type":"pull_request"},{"parameters":{"required_status_checks":[{"context":"go","integration_id":1}],"strict_required_status_checks_policy":true},"ruleset_id":5,"type":"required_status_checks"}]`,
		"/rules/branches/main?page=2":            `[]`,
		"/pulls/2/reviews":                       `[]`,
		"/compare/main..." + two:                 `{"behind_by":1}`,
		"/compare/main...feature/two":            `{"behind_by":1}`,
		"/compare/" + first + "..." + two:        `{"behind_by":0}`,
		"/commits/" + two + "/check-runs":        `{"check_runs":[{"app":{"id":1},"conclusion":"success","head_sha":"` + two + `","name":"go","status":"completed"}]}`,
		"/commits/" + two + "/check-runs?page=2": `{"check_runs":[]}`,
		"/commits/" + main:                       `{"commit":{"message":"T (#1)\n\nM","tree":{"sha":"` + g.Read("rev-parse", one+"^{tree}") + `"}}}`,
	} {
		_, got := ask("GET", path, nil)
		is(t, path, strings.TrimSpace(got), want)
	}
	gone := strings.Repeat("d", 40)
	for path, want := range map[string]int{"/commits/" + gone: 422, "/commits/" + gone + "/check-runs": 422, "/compare/" + gone + "...main": 404, "/compare/main..." + gone: 404,
		"/pulls/3/reviews": 404, "/pulls/0/reviews": 404, "/pulls/3": 404, "/commits/" + main + "/other": 404} {
		if status, said := ask("GET", path, nil); status != want {
			t.Errorf("%s isn't there: %d %s, want %d", path, status, said, want)
		}
	}
	for _, args := range [][]string{{"-c", head, "push", "origin", "HEAD:refs/heads/new", "+HEAD:refs/heads/main"}, {"push", "origin", "HEAD:refs/heads/three"}} {
		if _, err := git(tree, append([]string{"-c", "http.sslCAInfo=" + ca}, args...)...); err == nil {
			t.Errorf("GitHub takes %v", args)
		}
	}
	is(t, "main after them", g.Read("rev-parse", "main"), main)
	is(t, "a branch that was pushed without the token", g.commit("three"), "")
	r, _ := http.NewRequest("GET", g.URL+"/repos/"+githubtest.Name, nil)
	r.Header.Set("X-Github-Api-Version", "2022-11-28")
	if a, err := http.DefaultClient.Do(r); err != nil || a.StatusCode != http.StatusNotFound {
		t.Error("it answers one who shows no token", err)
	}
}
