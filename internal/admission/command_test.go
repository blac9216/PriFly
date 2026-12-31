package admission_test

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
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
	if out, _ := release(nil, "list", socket, bundletest.ID("ini", 1)); !strings.Contains(out, ` open "EXECUTION" package="`+pkg+"\" attempts=20 worker_minutes=1800\n") || !strings.Contains(out, `"`+first+"\" replaced \"EXECUTION\"") {
		t.Error(out)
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
