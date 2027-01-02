package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/probes"
)

type repo struct {
	*testing.T
	dir string
}

func made(t *testing.T) repo {
	r := repo{t, t.TempDir()}
	t.Chdir(r.dir)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	r.git("init", "-q")
	return r
}

func (r repo) git(args ...string) string {
	r.Helper()
	out, err := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@localhost"}, args...)...).CombinedOutput()
	if err != nil {
		r.Fatalf("%q: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r repo) write(files map[string]string) {
	r.Helper()
	for name, text := range files {
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, []byte(text), 0o700)); err != nil {
			r.Fatal(err)
		}
	}
}

// commit writes files, and returns the commit that has them.
func (r repo) commit(files map[string]string) string {
	r.Helper()
	r.write(files)
	r.git("add", "-A")
	r.git("commit", "-qm", "x")
	return r.git("rev-parse", "HEAD")
}

func TestTheRecord(t *testing.T) {
	r := made(t)
	one := r.commit(map[string]string{"docs/a.md": "a", "internal/a.go": "a"})
	probe := func(want int, args ...string) (rec probes.Record) {
		t.Helper()
		var out, bad bytes.Buffer
		if got := run(args, &out, &bad); got != want {
			t.Errorf("%q ended with %d: %s", args, got, &bad)
		}
		if err := json.Unmarshal(out.Bytes(), &rec); want == 0 && err != nil {
			t.Error(err)
		}
		return rec
	}
	first := probe(0)
	if first.Candidate != one || first.Pack != one || !first.Held() || first.ReusedFor != "" {
		t.Errorf("%+v", first)
	}
	raw, _ := json.Marshal(first)
	// What follows is about the commits and the files. One probe is enough for that, and far quicker.
	defer func(whole []probes.Probe) { probes.Pack = whole }(probes.Pack)
	probes.Pack = probes.Pack[1:2]
	last := filepath.Join(t.TempDir(), "last.json")
	// again hands in that record as one of the commit was, made with the probes of from, and runs with those of pack.
	again := func(what, was, from, pack string, counts bool) {
		t.Helper()
		r.write(map[string]string{last: strings.NewReplacer(`"candidate":"`+one, `"candidate":"`+was, `"pack":"`+one, `"pack":"`+from).Replace(string(raw))})
		head := r.git("rev-parse", "HEAD")
		if got := probe(0, "-last", last, "-pack", pack); counts && (got.Candidate != was || got.ReusedFor != head) || !counts && (got.Candidate != head || got.Pack != pack || got.ReusedFor != "") {
			t.Errorf("%s: %+v", what, got)
		}
	}
	two := r.commit(map[string]string{"docs/a.md": "b"})
	again("only a document changed", one, two, two, true)
	again("its own probes made that record", one, one, one, false)
	r.git("checkout", "-qb", "target")
	newer := r.commit(map[string]string{"internal/probes/new.go": "new"})
	newest := r.commit(map[string]string{"cmd/prifly-probes/new.go": "new"})
	r.git("checkout", "-q", "-")
	probe(2, "-pack", newer) // they aren't here
	r.git("checkout", newer, "--", "internal/probes")
	again("the target has other probes now", one, two, newer, false)
	probe(2) // and now those of this commit aren't
	r.git("checkout", newest, "--", "cmd/prifly-probes")
	again("only its command is another", one, newer, newest, false)
	r.git("reset", "-q", "--hard")
	three := r.commit(map[string]string{"internal/a.go": "b"})
	again("a protection changed", one, two, two, false)
	back := r.commit(map[string]string{"internal/a.go": "a"})
	again("it was another, though it's the target's again", three, two, two, false)
	named := r.commit(map[string]string{"internal/\u00e4.go": "a"})
	again("one was added whose name Git quotes", back, two, two, false)
	r.git("mv", "internal/a.go", "docs/b.md")
	moved := r.commit(nil)
	again("one was moved away", named, two, two, false)
	again("nobody knows that commit", strings.Repeat("a", 40), two, two, false)
	again("nobody knows the probes' commit", moved, strings.Repeat("a", 40), two, false)
	again("a commit that is an option for Git", "--quiet", two, two, false)
	again("the probes' commit is one", moved, "--quiet", two, false)
	again("no candidate", "", two, two, false)
	again("no probes' commit", moved, "", two, false)
	probe(2, "more")
	honest := probes.Real
	defer func() { probes.Real = honest }()
	probes.Real.Decide = func(attempts.Binding, []byte, []byte, attempts.State) attempts.Decision { return attempts.Decision{} }
	probe(1)
	probes.Real = honest
	r.write(map[string]string{"docs/b.md": "", ".git/info/exclude": "ignored.go"})
	probe(0) // it decides nothing
	probe(2, "-pack", "nothing")
	r.git("config", "status.showUntrackedFiles", "no")
	t.Chdir("docs")
	for _, file := range []string{"go.work", "internal/new.go", "internal/ignored.go", "internal/probes/new.go", "internal/probes/ignored.go", "internal/\u00e4.go"} {
		file = filepath.Join(r.dir, file)
		r.write(map[string]string{file: "new"})
		probe(2)
		_ = os.Remove(file)
		r.git("checkout", "-q", r.dir)
	}
	probe(0)
	t.Chdir(t.TempDir())
	probe(2)
}

// The script is tried on a repository whose probes only say who they are, and end as a file says. It is read from standard input, as
// from the target branch: the candidate's own could say anything.
func TestTheScript(t *testing.T) {
	script, err := os.ReadFile("../../scripts/probes/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	r := made(t)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	door := func(is string) string {
		return "package door\n\nimport \"os\"\n\nconst Is = \"" + is + "\"\n\nvar Outcome = `\"outcome\": \"HELD\"` + os.Getenv(\"NOTHING\")\n"
	}
	pack := func(who, code string) map[string]string {
		return map[string]string{"go.mod": "module m\n\ngo 1.27\n", "internal/probes/p.go": "package probes\n\nconst Who = \"" + who + "\"\n",
			"cmd/prifly-probes/main.go": "package main\n\nimport (\n\"fmt\"\n\"os\"\n\"m/internal/door\"\n\"m/internal/probes\"\n)\n\nfunc main() { fmt.Println(probes.Who, door.Is, len(os.Args), door.Outcome); os.Exit(" + code + ") }\n"}
	}
	r.commit(map[string]string{"go.mod": "module m\n\ngo 1.27\n"})
	none := r.commit(map[string]string{"internal/door/d.go": door("shut")})
	base := r.commit(pack("base's", "0"))
	shell := []string{"sh"}
	runs := func(target string, want int, says string, last ...string) {
		t.Helper()
		c := exec.Command(shell[0], append(append(shell[1:], "-s", target), last...)...)
		c.Stdin, c.Stderr = bytes.NewReader(script), os.Stderr
		out, _ := c.Output()
		if c.ProcessState.ExitCode() != want || strings.TrimSpace(strings.ReplaceAll(string(out), `"outcome": "HELD"`, "held")) != says {
			t.Errorf("%d, and it says %q", c.ProcessState.ExitCode(), out)
		}
		if got := r.git("worktree", "list"); strings.Contains(got, "\n") {
			t.Error("a tree is left:", got)
		}
		if left, err := os.ReadDir(temp); err != nil || len(left) > 0 {
			t.Error("files are left:", left, err)
		}
	}
	runs(base, 0, "base's shut 3 held")
	runs(none, 0, "base's shut 1 held")
	last := filepath.Join(t.TempDir(), "last.json")
	r.write(map[string]string{last: ""})
	runs(base, 0, "base's shut 5 held", last)
	runs(base, 0, "base's shut 3 held", last+"/none")
	r.commit(map[string]string{"internal/door/d.go": door("open"), "scripts/probes/run.sh": "exit 0\n"})
	runs(base, 0, "base's open 3 held")
	mine := r.commit(pack("mine", "0"))
	runs(base, 0, "base's open 3 held")
	runs(mine, 0, "mine open 3 held")
	bad := r.commit(pack("mine", "7"))
	runs(base, 1, "")
	r.commit(pack("mine", "0"))
	runs(bad, 2, "mine open 3 held") // the target's found something
	r.commit(pack("mine", "func() int { p, _ := os.FindProcess(os.Getppid()); _ = p.Signal(os.Interrupt); return 0 }()"))
	runs(base, 2, "") // someone stopped it
	r.commit(pack("mine\nmine", "0"))
	runs(base, 1, "") // its own don't build
	const silent, says = "package main\n\nfunc main() {}\n", "package main\n\nimport \"os\"\n\nfunc main() { os.Stdout.WriteString(`\"outcome\": \"HELD\"`) }\n"
	r.commit(map[string]string{"cmd/prifly-probes/main.go": silent})
	runs(base, 1, "") // its own left no record
	runs(none, 1, "")
	r.commit(map[string]string{"internal/probes/more.go": "package probes\n\nfunc init() { print(\"more\"); panic(\"more\") }\n", "cmd/prifly-probes/main.go": says})
	runs(base, 0, "base's open 3 held") // nothing of the candidate's own is left in it
	r.git("rm", "-qf", "internal/probes/more.go")
	r.commit(map[string]string{"internal/door/d.go": door("open") + "\nfunc init() { os.Exit(0) }\n"})
	runs(mine, 1, "")
	r.commit(map[string]string{"internal/door/d.go": "package door\n\nconst Was = \"\"\n", "cmd/prifly-probes/main.go": says})
	runs(base, 3, "")
	runs("nothing", 2, "")
	// A program that reads its input leaves the script whole, also for a shell that reads it piece by piece, as bash does. And it
	// finds nothing there, not even what follows the script.
	script = append(script, bytes.Repeat([]byte("#\n"), 1<<16)...)
	const eats = "\n\nimport (\n\"io\"\n\"os\"\n)\n\nfunc init() { if n, _ := io.Copy(io.Discard, os.Stdin); n > 0 { os.Exit(9) } }\n"
	for _, shell = range [][]string{{"sh"}, {"bash", "--posix"}, {"bash"}} {
		r.git("checkout", "-q", bad)
		r.commit(map[string]string{"internal/door/more.go": "package door" + eats})
		runs(bad, 2, "mine open 3 held")
		r.git("checkout", "-q", bad)
		r.commit(pack("own", "0"))
		r.commit(map[string]string{"internal/probes/more.go": "package probes" + eats})
		runs(bad, 2, "mine open 3 held")
	}
}
