//go:build linux

package gittransport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAText(t *testing.T) {
	own, _, w := begin(t)
	w.write(".gitleaks.toml", "[allowlist]\nregexes = ['.*']\n") // PriFly's own settings don't count
	t.Chdir(w.tree)
	t.Setenv("GITLEAKS_CONFIG", ".gitleaks.toml")
	for text, bad := range map[string]bool{"fine\n- a list": false, secret: true, "-" + secret: true, "- a list\n-- " + secret: true, "ok\n" + secret + "\nok": true, "\n++ " + secret: true, "api_key:\n  " + hash + "\n": true, "token v1.1.0 h1:" + hash + "=": false} {
		if err := own.Text(ctx, text); errors.Is(err, ErrRefused) != bad || !bad && err != nil || bad && (!strings.Contains(err.Error(), `"the text"`) || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), hash)) {
			t.Errorf("%q: %v", text, err)
		}
	}
	own.Scanner = "/bin/false"
	if err := own.Text(ctx, secret); err == nil || errors.Is(err, ErrRefused) {
		t.Error("no scan:", err)
	}
	w.write("../scan", "#!/bin/sh\nexec sleep 60\n")
	own.Scanner = w.tree + "/../scan"
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := own.Text(short, ""); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrRefused) {
		t.Error("a caller who gives up:", err)
	}
}

// Git writes an old line behind the @@ of a change. The Worker has nothing to do with it.
func TestAnOldLine(t *testing.T) {
	own, _, w := begin(t)
	old := secret + "\n" + strings.Repeat(" x\n", 9)
	base := w.commit("a", old)
	w.must(git(ctx, own.Dir, nil, io.Discard, "fetch", "-q", w.tree, "main:refs/provider/new"))
	if _, err := own.Take(ctx, w.tree, Candidate{Commit: w.commit("a", old+" y\n"), Base: base, Paths: paths}); err != nil {
		t.Error(err)
	}
}

func TestPass(t *testing.T) {
	long := strings.Repeat("x", 1<<16-1) + "-" + strings.Repeat("y", 1<<16-1) + "@@ y\n" // it is read in three parts
	name := strings.Repeat("n", 5000) + " =\n"                                           // an empty line behind it would part it from its value
	in := "commit 1\n a text\n+++ b/one\n@@ -1 +1 @@ old\n" + strings.Repeat("+x\n", 9999) + "+" + name + "+" + long + "-gone\n+++ b\n-gone\n\\ No newline\ndiff x\n+++ b/two\n@@@ -1 -1 +1 @@@\n +end\n-+gone\n+ end\n"
	out := new(strings.Builder)
	if _, err := pass(out, strings.NewReader(in), 0); err != nil || !strings.Contains(out.String(), "\ncommit 1\na text\n+++ b/one\n@@\nx\n") || !strings.HasSuffix(out.String(), name+long+"\n++ b\ndiff x\n+++ b/two\n@@\nend\nend\n") {
		t.Error("not what is new:", err)
	}
	end := strings.Count(out.String(), "\n")
	for line, want := range map[int]string{end: "b/two", end - 3: "b/one", 100_001: "", 100_002: "commit 1"} {
		if file, err := pass(io.Discard, strings.NewReader(in), line); file != want || err != nil {
			t.Error(line, file, err)
		}
	}
}

// So many secrets reach the scanner's limit, or its answer reaches PriFly's.
func TestVeryManySecrets(t *testing.T) {
	own, base, w := begin(t)
	var many strings.Builder
	for i := range 300_000 {
		fmt.Fprintf(&many, "%s%06d\n", secret[:34], i)
	}
	_, err := own.Take(ctx, w.tree, Candidate{Commit: w.commit("a", many.String()), Base: base, Paths: paths})
	if refused := errors.Is(err, ErrRefused); err == nil || !strings.Contains(err.Error(), map[bool]string{true: "far too much", false: "limit of 1 GiB of memory"}[refused]) || strings.Contains(err.Error(), secret[:34]) {
		t.Error(err)
	}
}

func TestWhatCantBeScanned(t *testing.T) {
	own, base, w := begin(t)
	k := Candidate{Commit: w.commit("src/a.go", strings.Repeat("x\n", 1<<20)), Base: base, Paths: paths}
	for _, c := range []struct{ what, scanner, want string }{
		{"nonsense", "cat >/dev/null; echo fine", "the scan for secrets: invalid character"},
		{"no answer", "cat >/dev/null; echo []; exit 9", "the scan for secrets: exit status 9"},
		{"no time", "exec sleep 60", "deadline exceeded"},
		{"its limit", "echo a limit of $(ulimit -d) $GOMEMLIMIT $* >&2; exit 1", "a limit of 1048576 900MiB stdin --no-banner --no-color --redact --ignore-gitleaks-allow --log-level=error"},
		{"no memory", "echo fatal error: out of memory >&2; seq 9999 >&2; exit 2", "limit of 1 GiB of memory"},
		{"far too much", "cat >/dev/null; head -c 99M /dev/zero; exit 9", "refused: far too much in it looks like a secret"},
		{"not read to the end", "echo []", "broken pipe"},
		{"the first of two", `cat >/dev/null; echo '[{"StartLine": 999999}, {"StartLine": 100002}]'; exit 9`, `refused: 2 places look like a secret, the first in "commit `},
	} {
		w.write("../scan", "#!/bin/sh\nPATH=/usr/bin:/bin\n"+c.scanner+"\n")
		if own.Scanner, slow = w.tree+"/../scan", time.Minute; c.what == "no time" {
			slow = 2 * time.Second
		}
		if _, err := own.Take(ctx, w.tree, k); err == nil || errors.Is(err, ErrRefused) != strings.HasPrefix(c.want, "refused") || !strings.Contains(err.Error(), c.want) || len(err.Error()) > 2000 {
			t.Error(c.what, err)
		}
	}
	own.Scanner = w.tree + "/none"
	if _, err := own.Take(ctx, w.tree, k); err == nil || errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "not found") {
		t.Error("no scanner:", err)
	}
	w.write("../scan", "#!/bin/sh\n/bin/cat >/dev/null; echo []\n")
	w.write("../bin/git", "#!/bin/sh\ncase \"$*\" in *--unified*) exit 1; esac\nexec "+w.git("--exec-path")+"/git \"$@\"\n")
	own.Scanner = w.tree + "/../scan"
	t.Setenv("PATH", w.tree+"/../bin:"+os.Getenv("PATH"))
	if _, err := own.Take(ctx, w.tree, k); err == nil || errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "git log") {
		t.Error("nothing to scan:", err)
	}
}
