package admission

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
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

// registry is a published database with two projects, for another one of the repository acme/shop.
func registry(t *testing.T) (*rig, *Registrar) {
	t.Helper()
	db, v := begin(t)
	r, reg := importer(t, db, v), reader()
	reg.Lane, reg.Published = r.Lane, r.Published
	return r, reg
}

func show(t *testing.T, r *Registrar, file []byte) Shown {
	t.Helper()
	out, err := r.Show(ctx, command(1).Actor, file)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// denied fails the test unless a command was refused for this reason and saved nothing else.
func denied(t *testing.T, a publication.Answer, err error, want string) {
	t.Helper()
	if err != nil || a.Disposition != publication.Rejected || len(kinds(Answer{Answer: a})) != 0 || !strings.Contains(a.Rejection.Reason+": "+a.Rejection.Detail, want) {
		t.Errorf("%+v %v\nwant %s", a, err, want)
	}
}

func TestAProjectIsSavedAsShown(t *testing.T) {
	r, reg := registry(t)
	long := strings.Repeat("Keep it small. ", 40)
	f := file(object{"policy": long + "\nAsk \u202efirst.", "repositories": []any{repo("acme/shop", "release/1")}, "routes": []any{bundletest.ID("rte", 1), bundletest.ID("rte", 2)}})
	s := show(t, reg, f)
	if want := `Name:          "Shop"
Boundary:      "the shop"
               "and its door"
Owner:         ` + command(1).Actor + `
Repository:    acme/shop at GitHub, with no right there
Target branch: release/1
Documentation: "docs"
               "."
Routes:        ` + bundletest.ID("rte", 1) + `
               ` + bundletest.ID("rte", 2) + `
Policy:        "` + long + `"
               "Ask \u202efirst."
The file:      SHA-256 ` + sum(f) + `
This registers a new project. It releases nothing and starts nothing.
`; s.Text != want || s.Phrase != "Shop" || s.Digest != sum([]byte(want)) {
		t.Fatalf("%s\nwant\n%s", s.Text, want)
	}
	for n, c := range []struct {
		file          []byte
		digest, typed string
	}{{file(object{"policy": "Another."}), s.Digest, "Shop"}, {f, s.Digest, "shop"}, {f, sum(f), "Shop"}, {f, "", ""}} {
		a, err := reg.Register(ctx, command(10+n), c.file, c.digest, c.typed)
		denied(t, a, err, "STALE_REVISION: this isn't confirmed as it is shown now")
	}
	stopped := func(before bool) { // the program stops while the command waits, with no answer
		t.Helper()
		hasty, stop := context.WithTimeout(ctx, time.Minute)
		defer stop()
		at, err := stops{stop: stop, before: before}, error(nil)
		if reg.Lane, err = publication.New(ctx, r.db, at, r.seen, Types(), 7, t.TempDir(), at); err != nil {
			t.Fatal(err)
		}
		if a, err := reg.Register(hasty, command(1), f, s.Digest, "Shop"); err != nil || a.Disposition != publication.Unresolved || !errors.Is(hasty.Err(), context.Canceled) || len(r.repositories(t)) != 2 {
			t.Fatal(a, err, hasty.Err())
		}
		r = restarted(t, r, reg)
	}
	if stopped(true); len(r.repositories(t)) != 2 {
		t.Fatal("it stopped before the save, and there is a project")
	}
	if stopped(false); len(r.repositories(t)) != 3 {
		t.Fatal("it stopped after the save, and there is no project")
	}
	a, err := reg.Register(ctx, command(1), f, "", "")
	if err != nil || !slices.Equal(kinds(Answer{Answer: a}), []string{"project 1", "repository 1", "policy 1"}) {
		t.Fatal(a, err)
	}
	if is := r.published(t, command(1).ID)["command_type"]; is != RegisterType {
		t.Error("the command is saved as", is)
	}
	prj, repo, pol := a.Changed[0].ID, a.Changed[1].ID, a.Changed[2].ID
	for id, want := range map[string]object{
		prj: {"kind": "project", "name": "Shop", "system_boundary": "the shop\nand its door", "owner": named("actor", command(1).Actor), "allowed_routes": []any{named("route", bundletest.ID("rte", 1)), named("route", bundletest.ID("rte", 2))},
			"baseline_policy": exact(store.Ref{Kind: "policy", ID: pol, Revision: 1}), "documentation_locations": []any{object{"repository": named("repository", repo), "path": "docs"}, object{"repository": named("repository", repo), "path": "."}},
			"validation_environments": []any{}, "standards_profiles": []any{}},
		repo: {"kind": "repository", "project": named("project", prj), "provider": "github", "owner_name": "acme", "repository_name": "shop", "default_target_branch": "release/1", "capabilities": []any{}},
		pol:  {"kind": "policy", "project": named("project", prj), "statement": long + "\nAsk \u202efirst."},
	} {
		want["id"], want["revision"], want["schema_version"] = id, 1, 1
		got := r.published(t, id)
		if delete(got, "provenance"); !same(got, want) {
			t.Errorf("%v\nwant\n%v", got, want)
		}
	}
	if again, err := reg.Register(ctx, command(1), f, s.Digest, "Shop"); err != nil || !slices.Equal(again.Changed, a.Changed) {
		t.Error("the same command again:", again, err)
	}
	if _, err := reg.Register(ctx, command(1), file(object{"name": "x"}), s.Digest, "Shop"); !errors.Is(err, publication.ErrConflict) {
		t.Error("the same command with another file:", err)
	}
	other, err := reg.Register(ctx, command(2), f, s.Digest, "Shop")
	denied(t, other, err, "INVALID_CONTENT: 1 faults: the repository acme/shop belongs to "+prj+" already")
	// A plan can be imported for it, and one that names another project can't.
	for n, project := range []string{bundletest.ID("prj", 9), prj} {
		ours := func(b []byte) []byte {
			b = bytes.ReplaceAll(b, []byte(bundletest.ID("prj", 1)), []byte(project))
			return bytes.ReplaceAll(b, []byte("owner/name"), []byte("acme/shop"))
		}
		var d bundletest.Draft
		b, _ := json.Marshal(bundletest.Plan(t))
		_ = json.Unmarshal(ours(b), &d)
		dir, _ := d.Put(t)
		raw, _ := os.ReadFile(filepath.Join(dir, "bundle.json"))
		_ = os.WriteFile(filepath.Join(dir, "bundle.json"), ours(raw), 0o600)
		a, err := r.Import(ctx, command(3+n), dir)
		if err != nil || project != prj && !strings.Contains(fmt.Sprint(a.Findings), "unknown-project") || project == prj && (a.Disposition != publication.Released || !same(r.published(t, bundletest.ID("wi", 1))["repository"], named("repository", repo))) {
			t.Errorf("%s: %+v %v", project, a, err)
		}
	}
	for _, kind := range []string{RegisterType, ImportType} {
		if is := Types()[kind]; is.Shares(RegisterType) || is.Shares(ImportType) || !is.Shares("another") {
			t.Error(kind, "waits for earlier projects and imports, and for nothing else")
		}
	}
}

func TestAProjectThatCantBeSaved(t *testing.T) {
	r, reg := registry(t)
	wrong := file(object{"name": nil, "standards": []any{"x"}})
	_, shown := reg.Show(ctx, command(1).Actor, wrong)
	a, err := reg.Register(ctx, command(1), wrong, "", "")
	if denied(t, a, err, "INVALID_CONTENT: 2 faults: "); shown == nil || shown.Error() != a.Rejection.Detail || a.Rejection.NextAction != "correct the settings file, and give it again" {
		t.Error(shown, a)
	}
	for _, policy := range []string{key, "unread"} {
		f := file(object{"policy": policy})
		_, shown := reg.Show(ctx, command(1).Actor, f)
		if a, err := reg.Register(ctx, command(2), f, "", ""); err == nil || shown == nil || err.Error() != shown.Error() || a.Disposition != "" || strings.Contains(err.Error(), key) {
			t.Error(policy, shown, a, err)
		}
	}
	reg.Repository = "OWNER/Name" // which two projects have, in other letters
	if _, err := reg.Show(ctx, command(1).Actor, file(object{"repositories": []any{repo("Owner/NAME", "main")}})); err == nil || !strings.HasPrefix(err.Error(), "2 faults: the repository owner/name belongs to "+bundletest.ID("prj", 1)) {
		t.Error(err)
	}
	reg.Repository = "acme/shop"
	f := file(object{"routes": []any{}, "documentation": []any{}})
	s := show(t, reg, f)
	if !strings.Contains(s.Text, "\nDocumentation: none\nRoutes:        none, so no worker can start\n") {
		t.Error(s.Text)
	}
	late, stop := context.WithCancel(ctx)
	stop()
	if s, err := reg.Show(late, command(1).Actor, f); err == nil {
		t.Error("nobody knows which repositories are taken, and this is shown:", s)
	}
	if all := r.repositories(t); len(all) != 2 {
		t.Error("a file that was only shown or refused saved something:", all)
	}
	first, err := reg.Register(ctx, command(3), f, s.Digest, "Shop")
	if err != nil || first.Disposition != publication.Released || len(r.repositories(t)) != 3 {
		t.Fatal(first, err)
	}
	reg.Repository = "acme/till" // another project of the same name has IDs of its own
	f = file(object{"repositories": []any{repo("acme/till", "main")}})
	if a, err := reg.Register(ctx, command(4), f, show(t, reg, f).Digest, "Shop"); err != nil || a.Disposition != publication.Released || a.Changed[0].ID == first.Changed[0].ID {
		t.Error(a, err)
	}
}

// repositories are the published ones.
func (r *rig) repositories(t *testing.T) (all [][]byte) {
	t.Helper()
	r.read(t, func(p *plan) { all, p.err = p.v.Repositories(ctx) })
	return all
}

// restarted is what goes on after r's program stopped, with storage that works.
func restarted(t *testing.T, r *rig, reg *Registrar) *rig {
	t.Helper()
	var v *store.View
	r.read(t, func(p *plan) { v = p.v })
	r = importer(t, r.db, v)
	reg.Lane, reg.Published = r.Lane, r.Published
	if err := r.Lane.Retry(ctx); err != nil {
		t.Fatal(err)
	}
	return r
}

// stops ends a command's wait at a known point: before the save, which finds no room for its publication, or after it.
type stops struct {
	disk
	stop   func()
	before bool
}

func (s stops) Take(ctx context.Context, v *store.View, size store.Size, had *r2transport.Ticket) (*r2transport.Ticket, <-chan struct{}, error) {
	if !s.before {
		return s.disk.Take(ctx, v, size, had)
	}
	s.stop()
	return nil, make(chan struct{}), nil
}

func (s stops) Publish(context.Context, publication.Group, *r2transport.Ticket) error {
	s.stop()
	return errors.New("no reply")
}

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
