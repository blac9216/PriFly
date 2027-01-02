package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	here = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	main = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// answers are GitHub's, as it gave them for PriFly's own repository on 2026-12-28, cut to what is read. Only names,
// numbers and the bypass differ.
func answers() map[string]string {
	run := `{"id":%d,"name":%q,"head_sha":"` + here + `","status":"completed","conclusion":"success","app":{"id":%d}}`
	return map[string]string{
		"":               `{"id":77,"allow_squash_merge":true}`,
		"/branches/main": `{"commit":{"sha":"` + main + `"},"protected":true,"protection":{"enabled":false}}`,
		"/rules/branches/main": `[{"type":"pull_request","parameters":{"required_approving_review_count":0,"dismiss_stale_reviews_on_push":true,"required_reviewers":[],"require_code_owner_review":false,"require_last_push_approval":false,"required_review_thread_resolution":false,"require_extra_approval_for_unattributed_changes":true,"allowed_merge_methods":["merge","squash","rebase"]},"ruleset_source":"one/two","ruleset_id":5},
			{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,"do_not_enforce_on_create":false,"required_status_checks":[{"context":"docs","integration_id":15368},{"context":"go","integration_id":15368}]},"ruleset_source":"one/two","ruleset_id":5},
			{"type":"non_fast_forward","ruleset_source":"one/two","ruleset_id":6},{"type":"deletion","ruleset_source":"one/two","ruleset_id":6},{"type":"required_linear_history","ruleset_source":"one/two","ruleset_id":6}]`,
		"/rulesets/5":                     `{"id":5,"current_user_can_bypass":"never"}`,
		"/rulesets/6":                     `{"id":6,"current_user_can_bypass":"never"}`,
		"/pulls/3":                        `{"number":3,"state":"open","merged":false,"draft":false,"user":{"login":"app[bot]"},"head":{"ref":"x","sha":"` + here + `","repo":{"full_name":"one/two"}},"base":{"ref":"main"}}`,
		"/compare/" + main + "..." + here: `{"ahead_by":2,"behind_by":0}`,
		"/commits/" + here + "/check-runs": `{"total_count":4,"check_runs":[` + fmt.Sprintf(run, 1, "docs", 15368) + "," + fmt.Sprintf(run, 2, "go", 15368) + "," +
			strings.Replace(fmt.Sprintf(run, 3, "go", 666), "success", "failure", 1) + "," + strings.Replace(fmt.Sprintf(run, 4, "slow", 15368), "completed", "queued", 1) + `]}`,
		"/pulls/3/reviews": `[]`,
	}
}

// rules answers with them, and refuses all but reads. A list has one thing on each page, whatever was asked for.
func rules(t *testing.T) (*Repo, map[string]string, *sync.Mutex) {
	var mu sync.Mutex
	all := answers()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(q.URL.Path, "/repos/one/two")
		if q.Method == http.MethodPut && path == pr+"/merge" {
			put(all, w, q)
			return
		}
		answer, ok := all[path]
		if !ok || q.Method != http.MethodGet {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		if page := q.URL.Query().Get("page"); page != "" {
			var list []json.RawMessage
			in, name := map[string]json.RawMessage{}, "check_runs"
			if json.Unmarshal([]byte(answer), &list) != nil {
				json.Unmarshal([]byte(answer), &in)
				json.Unmarshal(in[name], &list)
			}
			var n int
			fmt.Sscan(page, &n)
			one := "[]"
			if n <= len(list) {
				one = "[" + string(list[n-1]) + "]"
			}
			if answer = one; len(in) > 0 {
				answer = `{"check_runs":` + one + `}`
			}
		}
		w.Write([]byte(answer))
	}))
	t.Cleanup(s.Close)
	return &Repo{API: s.URL, Name: "one/two", Login: "app[bot]", Token: func(context.Context) (string, error) { return "the token", nil },
		AppID: 42, Installation: 9, Permissions: map[string]string{"contents": "write", "pull_requests": "write", "checks": "read"}, Reviewers: []string{"ann"}}, all, &mu
}

// put merges as all["PUT"] says: "" does it, "no reply" and "sent twice" too, "lost" and a status don't. all["then"] is
// what can't be read from then on.
func put(all map[string]string, w http.ResponseWriter, q *http.Request) {
	b, _ := io.ReadAll(q.Body)
	all["asked"] += string(b)
	var ask struct {
		Message string `json:"commit_message"`
	}
	json.Unmarshal(b, &ask)
	status, err := strconv.Atoi(all["PUT"])
	if err != nil && all["PUT"] != "lost" {
		merged(all, ask.Message, app)
	}
	delete(all, all["then"])
	switch {
	case err == nil:
		http.Error(w, "no", status)
	case all["PUT"] == "sent twice":
		http.Error(w, "it is merged", http.StatusMethodNotAllowed)
	case all["PUT"] != "":
		panic(http.ErrAbortHandler)
	}
	w.Write([]byte(`{"merged":true}`))
}

// change is one difference from the answers above.
type change struct{ what, path, from, to, says string }

func (c change) in(t *testing.T, all map[string]string) {
	t.Helper()
	if strings.Count(all[c.path], c.from) != 1 {
		t.Fatalf("%s: %q is there %d times", c.what, c.from, strings.Count(all[c.path], c.from))
	}
	all[c.path] = strings.Replace(all[c.path], c.from, c.to, 1)
}

const (
	setA, setB, set = "/rulesets/5", "/rulesets/6", "/rules/branches/main"
	runs, pr        = "/commits/" + here + "/check-runs", "/pulls/3"
)

func TestAPolicyThatCanBeAdmitted(t *testing.T) {
	r, all, _ := rules(t)
	p, holds, err := r.ReadPolicy(ctx, "main")
	if err != nil || holds != main || len(p.Rules) != 5 || p.RepositoryID != 77 || p.Permissions["checks"] != "read" || p.Login != r.Login || p.AppID != 42 || p.Installation != 9 || !slices.Equal(p.Reviewers, r.Reviewers) || p.Branch != "main" || p.Admit() != nil {
		t.Fatalf("%+v %s %v %v", p, holds, err, p.Admit())
	}
	for one, two := range map[string]string{`{"context":"docs","integration_id":15368}`: `{"context":"go","integration_id":15368}`,
		`{"type":"non_fast_forward","ruleset_source":"one/two","ruleset_id":6}`: `{"type":"deletion","ruleset_source":"one/two","ruleset_id":6}`} {
		was := all[set]
		change{"another order", set, one + "," + two, two + "," + one, ""}.in(t, all)
		if again, _, err := r.ReadPolicy(ctx, "main"); err != nil || !reflect.DeepEqual(again, p) {
			t.Errorf("the same rules in another order: %+v %v", again, err)
		}
		all[set] = was
	}
	for _, path := range []string{"", "/branches/main", set, setA, setB} {
		was := all[path]
		delete(all, path)
		if _, _, err := r.ReadPolicy(ctx, "main"); err == nil || errors.Is(err, ErrPolicy) {
			t.Errorf("%q can't be read: %v", path, err)
		}
		all[path] = was
	}
	for _, c := range []change{{"no number", "", `"id"`, `"x"`, ""}, {"no word of a squash", "", "allow_squash_merge", "x", ""}, {"no commit", "/branches/main", `"sha"`, `"x"`, ""}} {
		was := all[c.path]
		c.in(t, all)
		if _, _, err := r.ReadPolicy(ctx, "main"); err == nil || errors.Is(err, ErrPolicy) {
			t.Errorf("%s: %v", c.what, err)
		}
		all[c.path] = was
	}
	for _, c := range []change{
		{"the App may pass by", setB, "never", "always", "may pass by ruleset 6"},
		{"it may, for a pull request", setA, "never", "pull_requests_only", "may pass by ruleset 5"},
		{"nobody says whether it may", setA, "current_user_can_bypass", "x", `may pass by ruleset 5 ("")`},
		{"an old protection", "/branches/main", "false", "true", "of the old kind"},
		{"nobody says whether there is one", "/branches/main", "enabled", "x", "of the old kind"},
		{"no squash", "", "true", "false", "doesn't allow a squash"},
		{"no squash in a rule", set, `"squash",`, "", "ruleset 5 doesn't allow a squash"},
		{"a rule it doesn't know", set, `"deletion"`, `"merge_queue"`, `the rule "merge_queue"`},
		{"a setting of a rule that has none", set, `"non_fast_forward"`, `"non_fast_forward","parameters":{"except":["x"]}`, `settings of the rule "non_fast_forward"`},
		{"another of them", set, `"deletion"`, `"deletion","parameters":{"except":["x"]}`, `settings of the rule "deletion"`},
		{"a setting it doesn't know", set, "require_last_push_approval", "require_a_song", "require_a_song"},
		{"a setting of checks it doesn't know", set, "do_not_enforce_on_create", "enforce_at_night", "enforce_at_night"},
		{"open threads", set, `"required_review_thread_resolution":false`, `"required_review_thread_resolution":true`, "closed threads"},
		{"code owners", set, `"require_code_owner_review":false`, `"require_code_owner_review":true`, "code owners"},
		{"named reviewers", set, `"required_reviewers":[]`, `"required_reviewers":[{}]`, "named reviewers"},
		{"a check from anybody", set, `"docs","integration_id":15368`, `"docs"`, `that "docs" passed`},
		{"a check from PriFly itself", set, `"docs","integration_id":15368`, `"docs","integration_id":42`, `that "docs" passed`},
		{"an old branch may do", set, `"strict_required_status_checks_policy":true`, `"strict_required_status_checks_policy":false`, "up-to-date branch (false)"},
		{"no checks", set, `[{"context":"docs","integration_id":15368},{"context":"go","integration_id":15368}]`, "[]", "up-to-date branch (false)"},
		{"the branch may be rewritten", set, `"non_fast_forward"`, `"creation"`, "rewriting (false)"},
		{"an approval that nobody can give", set, `count":0`, `count":2`, "2 must approve at GitHub, and 1 may"},
	} {
		was := all[c.path]
		c.in(t, all)
		p, _, err := r.ReadPolicy(ctx, "main")
		if err == nil {
			err = p.Admit()
		}
		if !errors.Is(err, ErrPolicy) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", c.what, err)
		}
		all[c.path] = was
	}
	for what, how := range map[string]string{"administration": "write", "workflows": "write", "checks": "write", "statuses": "write", "contents": "admin", "metadata": "admin"} {
		bad := p
		if bad.Permissions = map[string]string{"contents": "write", "pull_requests": "write", what: how}; !errors.Is(bad.Admit(), ErrPolicy) {
			t.Error("it may", how, what)
		}
	}
	for _, may := range []map[string]string{nil, {"contents": "write"}, {"contents": "read", "pull_requests": "write"}} {
		bad := p
		if bad.Permissions = may; !errors.Is(bad.Admit(), ErrPolicy) {
			t.Error("nobody says that it may write both:", may)
		}
	}
	twice := p
	twice.Rules = append(slices.Clone(p.Rules), p.Rules...)
	if n, err := twice.needs(); err != nil || len(n.checks) != 2 {
		t.Errorf("two rule sets ask for the same: %+v %v", n, err)
	}
	unknown, nowhere, open := p, p, p
	unknown.AppID, nowhere.Installation = 0, 0
	open.Rules = slices.DeleteFunc(slices.Clone(p.Rules), func(rule Rule) bool { return rule.Type == "pull_request" })
	if a, b, c := unknown.Admit(), nowhere.Admit(), open.Admit(); !errors.Is(a, ErrPolicy) || !errors.Is(b, ErrPolicy) || !errors.Is(c, ErrPolicy) || !strings.Contains(c.Error(), "for pull requests (false)") {
		t.Error("an unknown App or installation, or no pull requests:", a, b, c)
	}
	p.Login = "App[bot]"
	for _, who := range [][]string{{"App[bot]"}, {"app[bot]"}, {"a", "b", "a"}, {"a", "b", "A"}} {
		if p.Reviewers = who; !errors.Is(p.Admit(), ErrPolicy) {
			t.Error("reviewers:", who)
		}
	}
}
