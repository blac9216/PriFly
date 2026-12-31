// Package githubtest is a stand-in for the part of GitHub's API that PriFly uses for pull requests.
package githubtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Name is its repository, and Login the App's name there.
const (
	Name  = "one/two"
	Login = "app[bot]"
)

// Thing is a pull request.
type Thing struct {
	Number                               int64
	State, Title, Body, Login, Head, SHA string
	Base, Repo                           string
	Merged                               string // the commit that it was merged as
}

// GitHub answers one request at a time. Test code changes it under Do.
type GitHub struct {
	*httptest.Server
	mu    sync.Mutex
	Pulls []*Thing
	SHA   string // what every branch holds, unless Holds says it
	Holds func(branch string) string
	Asked []string // the changes that arrived, and not the reads
	Mode  string   // of changes: "", "lost" on the way, "no reply", "half a reply", "an odd reply", "done, but 422" if something on the way sent it twice, or an HTTP status
	Reads string   // of reads: "", an HTTP status, or "endless" for a list with something on every page
	Then  string   // what Reads is once a change has arrived
}

// Open starts one.
func Open(t *testing.T) *GitHub {
	g := Start()
	t.Cleanup(g.Close)
	return g
}

// Start starts one without a running test. Its caller closes it.
func Start() *GitHub {
	g := &GitHub{SHA: strings.Repeat("a", 40)}
	g.Server = httptest.NewServer(http.HandlerFunc(g.serve))
	return g
}

// Do runs how while nothing is answered.
func (g *GitHub) Do(how func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	how()
}

func (g *GitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	path, ok := strings.CutPrefix(r.URL.Path, "/repos/"+Name)
	if !ok || r.Header.Get("Authorization") != "Bearer the token" || r.Header.Get("X-Github-Api-Version") == "" {
		http.Error(w, "no", http.StatusNotFound)
		return
	}
	mode := g.Reads
	if r.Method != http.MethodGet {
		mode = g.Mode
		g.Asked = append(g.Asked, r.Method+" "+path)
		if g.Then != "" {
			g.Reads = g.Then
		}
	}
	if status, err := strconv.Atoi(mode); err == nil {
		http.Error(w, "no", status)
		return
	} else if mode == "lost" {
		panic(http.ErrAbortHandler)
	}
	status, answer := g.do(r, path)
	if refusal, ok := strings.CutPrefix(mode, "done, but "); ok {
		status, _ = strconv.Atoi(refusal)
	}
	b, _ := json.Marshal(answer)
	switch mode {
	case "an odd reply":
		b = []byte(`{"number":9}`)
	case "no reply":
		panic(http.ErrAbortHandler)
	case "half a reply":
		b = b[:len(b)/2]
	}
	w.WriteHeader(status)
	w.Write(b)
}

func (g *GitHub) do(r *http.Request, path string) (int, any) {
	var ask struct{ Title, Body, Head, Base string }
	json.NewDecoder(r.Body).Decode(&ask)
	q := r.URL.Query()
	part := strings.Split(strings.Trim(path, "/"), "/")
	number := int64(0)
	if len(part) > 1 {
		number, _ = strconv.ParseInt(part[1], 10, 64)
	}
	switch {
	case r.Method == http.MethodGet && path == "/pulls":
		var out []*Thing
		for _, p := range g.Pulls {
			g.moves(p)
			if (q.Get("state") == "all" || p.State == "open") && q.Get("head") == "one:"+p.Head {
				out = append(out, p)
			}
		}
		if g.Reads == "endless" {
			return page([]*Thing{{}}, "1", "1")
		}
		return page(out, q.Get("page"), q.Get("per_page"))
	case r.Method == http.MethodPost && path == "/pulls":
		for _, p := range g.Pulls {
			if p.State == "open" && p.Head == ask.Head && p.Base == ask.Base {
				return http.StatusUnprocessableEntity, "there is one"
			}
		}
		p := &Thing{Number: int64(1 + len(g.Pulls)), State: "open", Title: ask.Title, Body: ask.Body, Login: Login, Head: ask.Head, Base: ask.Base, Repo: Name}
		g.moves(p)
		g.Pulls = append(g.Pulls, p)
		return http.StatusCreated, shown(p)
	case part[0] == "pulls" && number > 0 && number <= int64(len(g.Pulls)):
		p := g.Pulls[number-1]
		g.moves(p)
		return http.StatusOK, shown(p)
	}
	return http.StatusNotFound, "nothing here"
}

func page(all []*Thing, page, per string) (int, any) {
	n, _ := strconv.Atoi(page)
	size, _ := strconv.Atoi(per)
	out := []any{}
	for i := (n - 1) * size; i < n*size && i < len(all); i++ {
		out = append(out, shown(all[i]))
	}
	return http.StatusOK, out
}

func shown(t *Thing) any {
	return map[string]any{"number": t.Number, "state": t.State, "title": t.Title, "body": t.Body, "user": map[string]string{"login": t.Login},
		"head": map[string]any{"ref": t.Head, "sha": t.SHA, "repo": map[string]string{"full_name": t.Repo}}, "base": map[string]string{"ref": t.Base},
		"merged": t.Merged != "", "merge_commit_sha": t.Merged, "merged_by": map[string]string{"login": Login}}
}

// moves gives an open pull request what its branch holds now.
func (g *GitHub) moves(p *Thing) {
	if p.State == "open" && p.Repo == Name {
		if p.SHA = g.SHA; g.Holds != nil {
			p.SHA = g.Holds(p.Head)
		}
	}
}

// String says what it has now, for a test's message.
func (g *GitHub) String() string {
	return fmt.Sprintf("%d pull requests, asked %q", len(g.Pulls), g.Asked)
}
