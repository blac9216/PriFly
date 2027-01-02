package admission_test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/store"
)

// build builds prifly.
func build(t *testing.T) (prifly string) {
	t.Helper()
	prifly = filepath.Join(t.TempDir(), "prifly")
	if out, err := exec.Command("go", "build", "-o", prifly, "../../cmd/prifly").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return prifly
}

// run runs prifly with an input, or with what answer makes of its output once it asks for words.
func run(prifly, input string, answer func(shown string) string, args ...string) (string, int) {
	c := exec.Command(prifly, args...)
	var out strings.Builder
	c.Stdin, c.Stdout, c.Stderr = strings.NewReader(input), &out, &out
	if answer != nil {
		c.Stdin = nil
		in, _ := c.StdinPipe()
		c.Stdout = &typist{&out, in, answer}
	}
	_ = c.Run()
	return out.String(), c.ProcessState.ExitCode()
}

var asked = regexp.MustCompile(`type: (.*)\n`)

func yes(shown string) string { return asked.FindStringSubmatch(shown)[1] }

// TestThePriflyCommandReleases runs the built command against the owner's door and a database.
func TestThePriflyCommandReleases(t *testing.T) {
	releaser, pkg := admission.Ready(t)
	socket, other := door(t, releaser, uint32(os.Getuid())), door(t, releaser, uint32(os.Getuid())+1)
	prifly := build(t)
	release := func(answer func(string) string, args ...string) (string, int) {
		return run(prifly, "", answer, append([]string{"release"}, args...)...)
	}
	for _, c := range []struct {
		name   string
		answer func(string) string
		args   []string
		code   int
		want   string
	}{
		{"another user", nil, []string{other, pkg, "EXECUTION", "10", "900"}, 1, "may ask nothing here"},
		{"too few arguments", nil, []string{socket, pkg, "EXECUTION", "10"}, 2, `(got ["` + socket + `" "`},
		{"too many arguments", nil, []string{socket, pkg, "EXECUTION", "10", "900", "1"}, 2, "prifly: want release"},
		{"another option", nil, []string{"--replaces", bundletest.ID("phr", 9), socket, pkg, "EXECUTION", "10", "900"}, 2, "prifly: want release"},
		{"an option too few", nil, []string{"--replace", socket, pkg, "10", "900"}, 2, "prifly: want release"},
		{"no list", nil, []string{"lists", socket, bundletest.ID("ini", 1)}, 2, "prifly: want release"},
		{"no decimal number", nil, []string{socket, pkg, "EXECUTION", "0x10", "900"}, 2, "prifly: want release"},
		{"no number", nil, []string{socket, pkg, "EXECUTION", "10", "x"}, 2, "prifly: want release"},
		{"refused", nil, []string{socket, pkg, "ARCHITECTURE", "10", "900"}, 1, "What helps: \"correct the plan or what is asked for\"\n"},
		{"not confirmed", func(string) string { return "yes" }, []string{socket, pkg, "EXECUTION", "10", "900"}, 1, "Scope:           \"s\"\n"},
		{"none yet", nil, []string{"list", socket, bundletest.ID("ini", 1)}, 0, "result: 0 releases\n"},
		{"confirmed", yes, []string{socket, pkg, "EXECUTION", "10", "900"}, 0, `result: released "phr_`},
		{"again", yes, []string{socket, pkg, "EXECUTION", "10", "900"}, 1, "released already"},
		{"listed", nil, []string{"list", socket, bundletest.ID("ini", 1)}, 0, ` open "EXECUTION" package="` + pkg + "\" attempts=10 worker_minutes=900\nresult: 1 releases\n"},
		{"replaces nothing", nil, []string{"--replace", bundletest.ID("phr", 9), socket, pkg, "EXECUTION", "10", "900"}, 1, "is no open EXECUTION release"},
		{"another user's list", nil, []string{"list", other, bundletest.ID("ini", 1)}, 1, "may ask nothing here"},
		{"no door", nil, []string{"list", socket + "x", "i"}, 3, "no outcome is known: "},
	} {
		if out, code := release(c.answer, c.args...); code != c.code || !strings.Contains(out, c.want) {
			t.Errorf("%s: exit %d: %s", c.name, code, out)
		}
	}
	listed, _ := release(nil, "list", socket, bundletest.ID("ini", 1))
	first := regexp.MustCompile(`phr_[0-9a-f]{32}`).FindString(listed)
	if out, code := release(yes, "--replace", first, socket, pkg, "EXECUTION", "20", "1800"); code != 0 || !strings.Contains(out, "Replaces:        "+first) {
		t.Fatalf("exit %d: %s", code, out)
	}
	if out, _ := release(nil, "list", socket, bundletest.ID("ini", 1)); !strings.Contains(out, ` open "EXECUTION" package="`+pkg+"\" attempts=20 worker_minutes=1800\n\""+first+"\" replaced \"EXECUTION\"") { // the last one first
		t.Error(out)
	}
}

// TestThePriflyCommandSaysWhatTheOwnerMeans runs the attention commands in the same way.
func TestThePriflyCommandSaysWhatTheOwnerMeans(t *testing.T) {
	releaser, pkg := admission.Ready(t)
	socket, other := door(t, releaser, uint32(os.Getuid())), door(t, releaser, uint32(os.Getuid())+1)
	prifly := build(t)
	if err := releaser.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	ask := func(want string, code int, input string, args ...string) {
		t.Helper()
		if out, got := run(prifly, input, nil, append([]string{"attention"}, args...)...); got != code || !strings.Contains(out, want) {
			t.Fatalf("%s: exit %d: %s\nwant %s", args, got, out, want)
		}
	}
	open := func(condition string) (i attention.Item) {
		t.Helper()
		if err := releaser.Published.Read(func(v *store.View) (err error) {
			i, err = attention.Open(v.Attention(t.Context(), condition))
			return err
		}); err != nil && !errors.Is(err, attention.ErrNoItem) {
			t.Fatal(err)
		}
		return i
	}
	const note = `{"condition":"it is slow","scope":[{"kind":"project","id":"%s"}],"urgency":"INFORMATIONAL","next_action":"Look at it.","answer":"NEEDED","parts":{"what_happened":{"facts":"slow","evidence":[]}}}`
	confirms := "to confirm: " + pkg
	i := open(confirms)
	id, action, owner := i.ID, i.OwnerAction.Action.ID, attention.Ref{Kind: "actor", ID: bundletest.ID("act", 5)}
	ask("may ask nothing here", 1, "", "not-clear", other, id, "1", "what?")
	ask("may ask nothing here", 1, `{"condition":"c"}`, "observe", other)
	ask("a text is blank", 1, "", "not-clear", socket, id, "1", " ")
	ask("there is no such open item\"\nWhat helps: \"look at the question as it is now", 1, "", "not-clear", socket, bundletest.ID("atn", 9), "1", "what?")
	ask("result: recorded", 0, "", "not-clear", socket, id, "1", "which package?")
	if u := open(confirms).Unclear; u == nil || u.Reply != "which package?" || u.By != owner {
		t.Errorf("%+v", u)
	}
	ask("the item has changed since", 1, `{"needed":{"text":"N"}}`, "reword", socket, id, "1")
	ask("a part must name its author", 1, `{"needed":{"text":"N","author":{"producer":"planner"}}}`, "reword", socket, id, "2")
	ask("a part must name its author", 1, `{"needed":{"text":"N","author":{"sender":{"kind":"actor","id":"`+bundletest.ID("act", 9)+`"}}}}`, "reword", socket, id, "2")
	ask("a reference names nothing", 1, "", "not-clear", socket, id, "9", "what?")
	ask("at '/urgency'", 1, fmt.Sprintf(strings.Replace(note, "INFORMATIONAL", "SOON", 1), bundletest.ID("prj", 1)), "observe", socket)
	ask("a rewording changes them: the options don't agree", 1, `{"options":{"offered":[{"option":"a","consequence":"c"},{"option":"a","consequence":"c"}],"recommendation":{"option":"a","reason":"r"}}}`, "reword", socket, id, "2")
	ask("result: recorded", 0, `{"needed":{"text":"N"}}`, "reword", socket, id, "2")
	if i := open(confirms); i.Unclear != nil || i.Parts["needed"].Text != "N" || i.Parts["needed"].Author.Sender != owner || i.Parts["background"].Text != "b" {
		t.Errorf("%+v", i)
	}
	ask("the open item of this condition is another's", 1, "", "end", socket, id, "3", "over")
	ask("result: recorded", 0, fmt.Sprintf(note, bundletest.ID("prj", 1)), "observe", socket)
	ask("a reference names nothing", 1, fmt.Sprintf(note, bundletest.ID("prj", 9)), "observe", socket)
	seen := open("observed: it is slow")
	if seen.Urgency != "INFORMATIONAL" || seen.NextAction != "Look at it." || seen.Answer != "NEEDED" || seen.Parts["what_happened"].Author.Sender != owner {
		t.Errorf("%+v", seen)
	}
	ask("result: recorded", 0, "", "end", socket, seen.ID, "1", "it is fast again")
	if err := releaser.Published.Read(func(v *store.View) error {
		b, _, err := v.Record(t.Context(), seen.ID)
		if !strings.Contains(string(b), `"reason":"it is fast again"`) || !strings.Contains(string(b), `"state":"CLOSED"`) {
			t.Errorf("%s", b)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ask("result: recorded", 0, "", "allow", socket, bundletest.ID("atn", 7), "3")
	ask("there is no such open item", 1, "", "allow", socket, bundletest.ID("atn", 7), "2")
	ask("may ask nothing here", 1, "", "allow", other, bundletest.ID("atn", 7), "3")
	ask("result: recorded", 0, "", "cancel", socket, bundletest.ID("cmd", 7))
	ask("no command with this ID waits", 1, "", "cancel", socket, bundletest.ID("cmd", 8))
	ask("may ask nothing here", 1, "", "cancel", other, bundletest.ID("cmd", 7))
	// What an open question asks can be confirmed as it is, and only that.
	if out, code := run(prifly, "", yes, "release", "confirm", socket, bundletest.ID("oac", 9)); code != 1 || !strings.Contains(out, "open question doesn't ask for") {
		t.Errorf("exit %d: %s", code, out)
	}
	if out, code := run(prifly, "", func(string) string { return "yes" }, "release", "confirm", socket, action); code != 1 || !strings.Contains(out, "not confirmed") {
		t.Errorf("exit %d: %s", code, out)
	}
	if out, code := run(prifly, "", yes, "release", "confirm", socket, action); code != 0 || !strings.Contains(out, "result: released") {
		t.Errorf("exit %d: %s", code, out)
	}
	if out, code := run(prifly, "", yes, "release", "confirm", socket, action); code != 1 || !strings.Contains(out, "open question doesn't ask for") {
		t.Errorf("exit %d: %s", code, out)
	}
	if i := open(confirms); i.ID != "" {
		t.Errorf("%+v", i)
	}
}

// typist keeps what is printed, and types an answer once it is asked for.
type typist struct {
	out    *strings.Builder
	in     io.WriteCloser
	answer func(string) string
}

func (w *typist) Write(b []byte) (int, error) {
	if w.out.Write(b); w.answer != nil && strings.Contains(w.out.String(), "type: ") {
		io.WriteString(w.in, w.answer(w.out.String())+"\n")
		w.answer = nil
	}
	return len(b), nil
}
