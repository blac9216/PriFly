// Command prifly-probes attacks the protections between PriFly and its Workers, and prints a record of what held as JSON.
//
//	prifly-probes [-pack COMMIT] [-last RECORD]
//
// It runs in the candidate's checkout. All that decides the outcome has to be committed there, but for the probes themselves:
// those are pack's. Use scripts/probes/run.sh of the target branch, which takes them from there. With -last, an earlier run counts
// again if nothing that decides it has changed. The exit code is 0 only if everything held, and 2 if it can't be said what ran.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/blac9216/PriFly/internal/probes"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	f := flag.NewFlagSet("prifly-probes", flag.ContinueOnError)
	f.SetOutput(stderr)
	pack := f.String("pack", "HEAD", "the commit that the probes came from")
	last := f.String("last", "", "the record of an earlier run")
	if f.Parse(args) != nil || f.NArg() > 0 {
		return 2
	}
	top, err := git(".", "rev-parse", "--show-toplevel")
	head, bad := git(top, "rev-parse", "--verify", "HEAD^{commit}")
	from, none := git(top, "rev-parse", "--verify", "--end-of-options", *pack+"^{commit}")
	if err = errors.Join(err, bad, none); err == nil {
		err = committed(top, from)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "prifly-probes: it can't be said what would run:", err)
		return 2
	}
	rec, ok := probes.Record{}, false
	if *last != "" {
		rec, ok = earlier(*last, top, from, head)
	}
	if !ok {
		rec = probes.Run(context.Background(), probes.Real)
		rec.Candidate, rec.Pack = head, from
	}
	e := json.NewEncoder(stdout)
	e.SetIndent("", " ")
	if err := e.Encode(rec); err != nil || !rec.Held() {
		return 1
	}
	return 0
}

// git runs in the folder top: the paths that it is given, and those that it names, are then the repository's.
func git(top string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", top}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

// own are the folders of the probes, which come from the pack's commit. All else is the candidate's.
var own = []string{"internal/probes", "cmd/prifly-probes"}

// committed says whether the files are what the record will name: the probes the pack's, and what else is guarded HEAD's.
// Ignored files count too, because Go builds them.
func committed(top, pack string) error {
	for _, look := range [][]string{
		append([]string{"status", "--porcelain", "--ignored", "--untracked-files=all", "--", ":!" + own[0], ":!" + own[1]}, probes.Guarded...),
		append([]string{"diff", "--name-only", pack, "--"}, own...),
		append([]string{"ls-files", "--others", "--"}, own...),
	} {
		if files, err := git(top, look...); err != nil || files != "" {
			return errors.Join(err, errors.New("the record would name the wrong commit, because these aren't in it:\n"+files))
		}
	}
	return nil
}

var commit = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// earlier reads a record that counts for head too, and was made with the same probes as pack's. Whatever is in doubt makes it no
// record, and then the probes run.
func earlier(file, top, pack, head string) (probes.Record, bool) {
	raw, err := os.ReadFile(file)
	var was probes.Record
	if err != nil || json.Unmarshal(raw, &was) != nil || !commit.MatchString(was.Candidate) || !commit.MatchString(was.Pack) {
		return probes.Record{}, false
	}
	other, err := git(top, append([]string{"diff", "--name-only", was.Pack, pack, "--"}, own...)...)
	changed, bad := git(top, "diff", "--name-only", "--no-renames", "-z", was.Candidate, head) // -z, because Git quotes some names without it
	if errors.Join(err, bad) != nil || other != "" {
		return probes.Record{}, false
	}
	return probes.Reuse(raw, head, strings.Split(changed, "\x00"))
}
