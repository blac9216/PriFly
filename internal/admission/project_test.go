package admission

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/gittransport"
)

const key = "made-up-key"

// reader reads files for the repository Acme/shop. It takes one text for a secret, and can't check another.
func reader() *Registrar {
	return &Registrar{Repository: "Acme/shop", Scan: func(_ context.Context, text string) error {
		if strings.Contains(text, key) {
			return fmt.Errorf("line 1: %w", gittransport.ErrRefused)
		} else if strings.Contains(text, "unread") {
			return errors.New("no scanner")
		}
		return nil
	}}
}

// file is a project's settings file, with these members changed, or left out for nil.
func file(members object) []byte {
	all := object{"schema": "ProjectSettings/v1", "name": "Shop", "system_boundary": "the shop\nand its door", "owner": bundletest.ID("act", 1), "repositories": []any{repo("acme/shop", "main")},
		"policy": "Keep it small.", "documentation": []any{"docs", "."}, "routes": []any{bundletest.ID("rte", 1)}, "standards": []any{}, "validation_places": []any{}}
	for name, v := range members {
		if all[name] = v; v == nil {
			delete(all, name)
		}
	}
	b, _ := json.Marshal(all)
	return b
}

func repo(name, branch string) object {
	return object{"name": name, "target_branch": branch}
}

func TestASettingsFileIsRead(t *testing.T) {
	f := file(nil)
	s, faults, err := reader().read(ctx, f, bundletest.ID("act", 1))
	if want := (settings{"Shop", "the shop\nand its door", bundletest.ID("act", 1), []repository{{"acme/shop", "main"}}, "Keep it small.", []string{"docs", "."},
		[]string{bundletest.ID("rte", 1)}, []string{}, []string{}, fmt.Sprintf("%x", sha256.Sum256(f))}); err != nil || len(faults) != 0 || fmt.Sprint(s) != fmt.Sprint(want) {
		t.Errorf("%v %v %v", s, faults, err)
	}
	name := strings.Repeat("x", 100)
	largest := file(object{"name": name, "policy": strings.Repeat("x", maxSettings-len(file(object{"name": name, "policy": ""})))})
	if _, faults, err := reader().read(ctx, largest, bundletest.ID("act", 1)); len(largest) != maxSettings || len(faults) != 0 || err != nil {
		t.Error("the largest file:", len(largest), faults, err)
	}
}

func TestAFileThatDoesntFit(t *testing.T) {
	repositories := func(all ...any) []byte { return file(object{"repositories": all}) }
	long, many := strings.Repeat("x", 6000), []any{}
	for i := range 200 {
		many = append(many, fmt.Sprint("x", i))
	}
	cases := map[string]struct {
		file []byte
		want []string // the first one is how the answer starts
	}{
		"no JSON":                 {[]byte("{"), []string{"1 faults: it is no JSON"}},
		"more after it":           {append(file(nil), "{}"...), []string{"1 faults: it is no JSON"}},
		"too large":               {append(file(nil), bytes.Repeat([]byte(" "), maxSettings)...), []string{"1 faults: the file is over 262144 bytes"}},
		"two faults":              {file(object{"color": "red", "name": nil, "standards": []any{"x"}}), []string{"3 faults: ", `the member "color" isn't allowed`, "missing property 'name'", "/standards names one"}},
		"another schema":          {file(object{"schema": "ProjectSettings/v2"}), []string{"1 faults: /schema "}},
		"a blank text":            {file(object{"system_boundary": " \n", "policy": ""}), []string{"2 faults: /policy ", "/system_boundary "}},
		"a name to mistake":       {file(object{"name": "Sh\u043ep"}), []string{"1 faults: /name "}},
		"a name that ends blank":  {file(object{"name": "Shop "}), []string{"1 faults: /name "}},
		"a long name":             {file(object{"name": strings.Repeat("x", 101)}), []string{"1 faults: /name "}},
		"another owner":           {file(object{"owner": bundletest.ID("act", 9)}), []string{`1 faults: /owner is "` + bundletest.ID("act", 9) + `", and only ` + bundletest.ID("act", 1)}},
		"an owner that isn't one": {file(object{"owner": "me\n"}), []string{"2 faults: /owner 'me", `/owner is "me\n", and`}},
		"no ID":                   {file(object{"routes": []any{"rte_1", "x"}}), []string{"2 faults: /routes/0 ", "/routes/1 "}},
		"a folder twice, a blank": {file(object{"documentation": []any{"docs", " ", "docs"}}), []string{"2 faults: /documentation ", "/documentation/1 "}},
		"one wrong Route twice":   {file(object{"name": "", "routes": []any{"x", "x"}}), []string{"4 faults: /name ", "/routes items at 0 and 1", "/routes/0 ", "/routes/1 "}},
		"a Route twice":           {file(object{"routes": []any{bundletest.ID("rte", 1), bundletest.ID("rte", 1)}}), []string{"1 faults: /routes "}},
		"no repository":           {repositories([]any{}...), []string{"1 faults: /repositories "}},
		"two repositories":        {repositories(repo("acme/shop", "main"), repo("acme/till\n", "main")), []string{"3 faults: ", "has 2, and a project with more than one isn't supported", `"acme/till\n", and Factory's settings name Acme/shop`}},
		"a repository's URL":      {repositories(repo("https://github.com/acme/shop", "main")), []string{"2 faults: /repositories/0/name "}},
		"a capability":            {repositories(object{"name": "acme/shop", "target_branch": "main", "capabilities": []any{"READ"}}), []string{`1 faults: /repositories/0 the member "capabilities" isn't allowed`}},
		"outside":                 {file(object{"documentation": []any{"../x", "/etc"}}), []string{"2 faults: ", `"../x", which is no path`, `"/etc", which`}},
		"a place":                 {file(object{"validation_places": []any{"x"}}), []string{"1 faults: /validation_places names one"}},
		"a text for a repository": {repositories("acme/shop"), []string{"1 faults: /repositories/0 got string"}},
		"no branch":               {repositories(object{"name": "acme/shop"}), []string{"1 faults: /repositories/0 missing property 'target_branch'"}},
		"no repository name":      {repositories(object{"target_branch": "main"}), []string{"1 faults: /repositories/0 missing property 'name'"}},
		"more than an ID":         {file(object{"owner": bundletest.ID("act", 1) + "0", "routes": []any{bundletest.ID("rte", 1) + "0"}}), []string{"3 faults: ", "/owner '", "/owner is ", "/routes/0 "}},
		"a number for a folder":   {file(object{"documentation": []any{1}}), []string{"1 faults: /documentation/0 got number"}},
		"other forms": {file(object{"repositories": object{}, "documentation": "docs", "routes": "x", "standards": "x", "validation_places": object{}}),
			[]string{"5 faults: ", "/repositories got object", "/documentation got string", "/routes got string", "/standards got string", "/validation_places got object"}},
		"long values": {file(object{"owner": long, "name": strings.Repeat("\u00e4", 3000), "policy": "", strings.Repeat("y", 6000): 0, "z": 0, "standards": []any{"x"}, "routes": []any{"x"}}),
			[]string{"9 faults: ", "/owner 'xx", "/owner is ", "/name '\u00e4", "\u00e4' does not match", "/name maxLength", "/policy ", "xx' does not match", `the member "yy`, `the member "z"`, "/standards names one", "/routes/0 "}},
		"many faults":             {file(object{"routes": many, "standards": []any{"x"}}), []string{"201 faults: /routes/0 "}},
		"a member twice":          {bytes.Replace(repositories(repo("acme/shop", "main")), []byte(`{"name"`), []byte(`{"name":"acme/till","name"`), 1), []string{"1 faults: duplicate-key $.repositories[0].name: "}},
		"text that isn't UTF-8":   {bytes.Replace(file(nil), []byte("small"), []byte("sm\xffll"), 1), []string{"1 faults: invalid-string $.policy: "}},
		"a secret":                {file(object{"color": "red", "policy": key}), []string{"1 faults: there is a secret in it, or what looks like one: line 1"}},
		"a secret's escapes":      {bytes.Replace(file(object{"policy": key}), []byte("made"), []byte(`\u006dade`), 1), []string{"1 faults: there is a secret"}},
		"a secret after a number": {bytes.Replace(file(object{"a": 1}), []byte(`1,`), []byte(`1e999,"b":"\u006dade-up-key",`), 1), []string{"1 faults: there is a secret"}},
		"a secret in no JSON":     {[]byte(key), []string{"1 faults: there is a secret"}},
	}
	for name := range map[string]any{"schema": 0, "name": 0, "system_boundary": 0, "owner": 0, "repositories": 0, "policy": 0, "documentation": 0, "routes": 0, "standards": 0, "validation_places": 0} {
		c := cases[name]
		c.file, c.want = file(object{name: nil}), []string{"1 faults: missing property '" + name + "'"}
		cases["without "+name] = c
	}
	for name, c := range cases {
		for range 5 { // the same file has the same answer
			_, faults, err := reader().read(ctx, c.file, bundletest.ID("act", 1))
			if err == nil {
				err = unfit(faults...)
			}
			why, next, is := Refused(err)
			if !is || !strings.HasPrefix(why, c.want[0]) || strings.Contains(why, key) || next != "correct the settings file, and give it again" {
				t.Errorf("%s: %v\nwant %s", name, err, c.want[0])
			}
			for _, want := range c.want[1:] {
				if !strings.Contains(why, want) {
					t.Errorf("%s: %s\nwant %s", name, why, want)
				}
			}
		}
	}
	if _, _, err := reader().read(ctx, file(object{"policy": "unread"}), bundletest.ID("act", 1)); err == nil || !strings.HasSuffix(err.Error(), "couldn't be checked for secrets: no scanner") {
		t.Error("without a scanner:", err)
	} else if _, _, is := Refused(err); is {
		t.Error("a check that failed is called the owner's fault")
	}
	why := unfit("x" + strings.Repeat("\u00e9", 5000) + "y").Error()
	if len(why) > 400 || !utf8.ValidString(why) {
		t.Error("a fault as long as the file:", why)
	}
	_, faults, _ := reader().read(ctx, cases["many faults"].file, bundletest.ID("act", 1))
	why = unfit(faults...).Error()
	if named := strings.Count(why, "; "); len(why) > 4200 || !strings.HasSuffix(why, fmt.Sprintf("; and %d more", 201-named)) {
		t.Error("too many faults:", why)
	}
}

// TestATargetBranchIsOneOfGits asks Git itself.
func TestATargetBranchIsOneOfGits(t *testing.T) {
	for _, branch := range []string{"main", "release/1.x", "a.b", "a.lock.b", "x-", "HEAD/x", "Head", "a..b", "main/", "a//b", "x.lock", "a.lock/b", "a/.b", "x.", "HEAD"} {
		_, faults, err := reader().read(ctx, file(object{"repositories": []any{repo("acme/shop", branch)}}), bundletest.ID("act", 1))
		if can := exec.Command("git", "check-ref-format", "--branch", branch).Run() == nil; err != nil || can != (len(faults) == 0) || !can && !slices.ContainsFunc(faults, func(f string) bool { return strings.Contains(f, `"`+branch+`", which Git can't have`) }) {
			t.Errorf("%s: Git can have it: %v, and the faults are %v %v", branch, can, faults, err)
		}
	}
	for _, branch := range []string{"-x", "a b", "a~1", "", "@{-1}", "ma\u0456n"} {
		if _, faults, _ := reader().read(ctx, file(object{"repositories": []any{repo("acme/shop", branch)}}), bundletest.ID("act", 1)); len(faults) != 1 || !strings.HasPrefix(faults[0], "/repositories/0/target_branch ") {
			t.Errorf("%q: %v", branch, faults)
		}
	}
}
