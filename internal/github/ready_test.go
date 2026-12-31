package github

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestReadyToMerge(t *testing.T) {
	r, all, _ := rules(t)
	admitted, _, err := r.ReadPolicy(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Ready(ctx, admitted, 3, here)
	if err != nil || got.Head != here || got.Base != main || got.Number != 3 || len(got.Checks) != 2 || got.Policy.RepositoryID != 77 || len(got.Policy.Rules) != 5 || got.Checks[0].ID != 1 || got.Checks[1].ID != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := r.Ready(ctx, admitted, 3, main); !errors.Is(err, ErrNotReady) {
		t.Error("another head:", err)
	}
	for _, c := range []change{
		{"it was closed", pr, "open", "closed", `"closed"`},
		{"a draft", pr, `"draft":false`, `"draft":true`, "a draft: true"},
		{"nobody says whether it is a draft", pr, `"draft":false,`, "", "a draft: true"},
		{"somebody else's", pr, "app[bot]", "x", `by "x"`},
		{"from another repository", pr, "one/two", "x/two", `"x/two"`},
		{"into another branch", pr, `"main"`, `"x"`, `for "x"`},
		{"its head moved", pr, here, main, main},
		{"its target moved", "/compare/" + main + "..." + here, `"behind_by":0`, `"behind_by":1`, "doesn't contain " + main},
		{"nobody says how far it is behind", "/compare/" + main + "..." + here, "behind_by", "x", "doesn't contain"},
		{"a check failed", runs, `"id":2,"name":"go","head_sha":"` + here + `","status":"completed","conclusion":"success"`, `"id":2,"name":"go","head_sha":"` + here + `","status":"completed","conclusion":"failure"`, "go is completed failure (run 2)"},
		{"a check was skipped", runs, `"id":1,"name":"docs","head_sha":"` + here + `","status":"completed","conclusion":"success"`, `"id":1,"name":"docs","head_sha":"` + here + `","status":"completed","conclusion":"skipped"`, "skipped (run 1)"},
		{"a check runs", runs, `"id":1,"name":"docs","head_sha":"` + here + `","status":"completed"`, `"id":1,"name":"docs","head_sha":"` + here + `","status":"in_progress"`, "in_progress"},
		{"only another App says it", runs, `"id":1,"name":"docs","head_sha":"` + here + `","status":"completed","conclusion":"success","app":{"id":15368}`, `"id":1,"name":"docs","head_sha":"` + here + `","status":"completed","conclusion":"success","app":{"id":666}`, "nothing of docs"},
		{"it was of another commit", runs, `"id":1,"name":"docs","head_sha":"` + here, `"id":1,"name":"docs","head_sha":"` + main, "nothing of docs"},
		{"one of two runs failed", runs, `"id":4,"name":"slow","head_sha":"` + here + `","status":"queued"`, `"id":4,"name":"go","head_sha":"` + here + `","status":"queued"`, "queued"},
		{"policy: a rule went", set, `{"type":"deletion","ruleset_source":"one/two","ruleset_id":6},`, "", "no longer the admitted"},
		{"policy: a check went", set, `{"context":"docs","integration_id":15368},`, "", "no longer the admitted"},
		{"policy: the App may pass by now", setB, "never", "always", "no longer the admitted"},
		{"policy: another repository has the name", "", "77", "78", "no longer the admitted"},
		{"policy: a protection of the old kind", "/branches/main", `"enabled":false`, `"enabled":true`, "of the old kind"},
	} {
		was := all[c.path]
		c.in(t, all)
		is, other := ErrNotReady, ErrPolicy
		if strings.HasPrefix(c.what, "policy: ") {
			is, other = other, is
		}
		if got, err := r.Ready(ctx, admitted, 3, here); !errors.Is(err, is) || errors.Is(err, other) || !strings.Contains(err.Error(), c.says) || got.Head != "" {
			t.Errorf("%s: %+v %v", c.what, got, err)
		}
		all[c.path] = was
	}
	for path, was := range all {
		delete(all, path)
		if got, err := r.Ready(ctx, admitted, 3, here); err == nil || errors.Is(err, ErrNotReady) || errors.Is(err, ErrPolicy) || got.Head != "" {
			t.Errorf("%q can't be read: %+v %v", path, got, err)
		}
		all[path] = was
	}
	r.Permissions = map[string]string{"contents": "write"}
	if _, err := r.Ready(ctx, admitted, 3, here); !errors.Is(err, ErrPolicy) {
		t.Error("other permissions:", err)
	}
}

func TestAnApprovalAtGitHub(t *testing.T) {
	r, all, _ := rules(t)
	r.Reviewers = []string{"Ann", "bob"}
	change{"one must approve", set, `count":0`, `count":1`, ""}.in(t, all)
	admitted, _, err := r.ReadPolicy(ctx, "main")
	if err != nil || admitted.Admit() != nil {
		t.Fatal(err, admitted.Admit())
	}
	by := func(who, state, commit string) string {
		return fmt.Sprintf(`{"id":1,"state":%q,"commit_id":%q,"user":{"login":%q}}`, state, commit, who)
	}
	yes := by("ann", "APPROVED", here)
	for what, c := range map[string]struct {
		reviews []string
		ok      bool
	}{
		"nobody": {nil, false}, "a reviewer": {[]string{yes}, true}, "with a comment after it": {[]string{yes, by("ann", "COMMENTED", here)}, true},
		"only a comment": {[]string{by("ann", "COMMENTED", here)}, false}, "a stranger": {[]string{by("eve", "APPROVED", here)}, false},
		"the App itself": {[]string{by("app[bot]", "APPROVED", here)}, false}, "the App in capitals": {[]string{by("APP[bot]", "APPROVED", here)}, false},
		"a reviewer in capitals": {[]string{by("ANN", "APPROVED", here)}, true}, "who then asks for changes": {[]string{yes, by("Ann", "CHANGES_REQUESTED", here)}, false},
		"one in two spellings": {[]string{yes, by("Ann", "APPROVED", here)}, true}, "of an earlier commit": {[]string{by("ann", "APPROVED", main)}, false},
		"taken back": {[]string{yes, by("ann", "DISMISSED", here)}, false}, "then changes": {[]string{yes, by("ann", "CHANGES_REQUESTED", here)}, false},
		"changes, then yes": {[]string{by("ann", "CHANGES_REQUESTED", main), yes}, true}, "another asks for changes": {[]string{yes, by("bob", "CHANGES_REQUESTED", main)}, false},
		"a stranger asks for changes": {[]string{yes, by("eve", "CHANGES_REQUESTED", here)}, true},
	} {
		all["/pulls/3/reviews"] = "[" + strings.Join(c.reviews, ",") + "]"
		got, err := r.Ready(ctx, admitted, 3, here)
		if c.ok && (err != nil || len(got.Approvals) != 1 || !strings.EqualFold(got.Approvals[0].User.Login, "ann")) || !c.ok && !errors.Is(err, ErrNotReady) {
			t.Errorf("%s: %+v %v", what, got, err)
		}
	}
	change{"none must approve", set, `count":1`, `count":0`, ""}.in(t, all)
	if admitted, _, err = r.ReadPolicy(ctx, "main"); err != nil || admitted.Admit() != nil {
		t.Fatal(err, admitted.Admit())
	}
	for reviews, ok := range map[string]bool{"": true, by("bob", "CHANGES_REQUESTED", main): false} {
		all["/pulls/3/reviews"] = "[" + reviews + "]"
		if _, err := r.Ready(ctx, admitted, 3, here); ok && err != nil || !ok && (!errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "bob asks for changes")) {
			t.Errorf("no approval is needed, and the reviews are %q: %v", reviews, err)
		}
	}
}
