//go:build linux

package gittransport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// size says whether the commit's files, and everything that is new, stay within the limit. Nothing is read before that.
func size(ctx context.Context, dir string, k Candidate) error {
	var names, sizes text
	err := git(ctx, dir, nil, &names, "rev-list", "--objects", "--no-object-names", k.Commit, "^"+k.Base)
	if err == nil {
		err = git(ctx, dir, strings.NewReader(names.String()), &sizes, "cat-file", "--batch-check=%(objectsize)")
	}
	if err != nil {
		return err
	}
	files, err := ask(ctx, dir, "ls-tree", "-r", "-z", "--format=%(objecttype) %(objectsize)", k.Commit)
	if err != nil {
		return err
	}
	if strings.Contains(files, "commit ") {
		return refused("it has a submodule, whose files would be missing")
	}
	for what, all := range map[string]string{"what is new in it": sizes.String(), "its files": strings.ReplaceAll(strings.ReplaceAll(files, "blob ", ""), "\x00", "\n")} {
		sum := int64(0)
		for one := range strings.Lines(all) {
			n, err := strconv.ParseInt(strings.TrimSpace(one), 10, 64)
			if err != nil {
				return err
			}
			if sum += n; sum > limit {
				return refused("%s: more than %d MiB", what, limit>>20)
			}
		}
	}
	return nil
}

// scope says whether only allowed files differ: from the base at the end, and in every commit on the way.
func scope(ctx context.Context, dir string, k Candidate) error {
	if len(k.Paths) == 0 {
		return errors.New("no file or folder is in the scope")
	}
	for _, p := range k.Paths {
		if clean := strings.TrimSuffix(p, "/"); clean == "" || path.Clean("/"+clean) != "/"+clean {
			return fmt.Errorf("%q names no file or folder", p)
		}
	}
	end, err := ask(ctx, dir, "diff-tree", "-r", "-z", "--name-only", "--no-renames", k.Base, k.Commit)
	if err != nil {
		return err
	}
	way, err := ask(ctx, dir, "log", "-z", "-c", "--name-only", "--no-renames", "--format=", k.Commit, "^"+k.Base)
	if err != nil {
		return err
	}
	for name := range strings.FieldsFuncSeq(end+"\x00"+way, func(r rune) bool { return r == 0 }) {
		if !slices.ContainsFunc(k.Paths, func(p string) bool { return p == name || strings.HasSuffix(p, "/") && strings.HasPrefix(name, p) }) {
			return refused("it changes %.300q, which is not in its scope", name)
		}
	}
	return nil
}

// secrets says whether there is a secret in anything that is new: each line that a commit adds, also one that a later
// commit takes away again, the names of files, and each commit's text and people.
func (c *Copy) secrets(ctx context.Context, dir string, k Candidate) error {
	return c.scan(ctx, func(ctx context.Context, to io.Writer) error {
		return git(ctx, dir, nil, to, "log", "--reverse", "-c", "-p", "--unified=0", "--text", "--no-renames", "--format=commit %H%w(0,1,1)%n%an <%ae>%n%cn <%ce>%n%B", k.Commit, "^"+k.Base)
	})
}

// Text says whether there is a secret in a text that is to be published. Its answers are of the same two kinds as Take's.
func (c *Copy) Text(ctx context.Context, text string) error {
	return c.scan(ctx, func(_ context.Context, to io.Writer) error { _, err := io.WriteString(to, added(text)); return err })
}

// added is a diff that adds a text.
func added(text string) string {
	return "+++ the text\n@@ @@\n+" + strings.ReplaceAll(text, "\n", "\n+")
}

// ErrHidden says that a text may still hold a secret, so none of it is shown.
var ErrHidden = errors.New("not shown, because a secret may be in it")

// secrets is a refusal with the first and the last line of each secret, as the scanner counts them.
type secrets struct {
	error
	lines [][2]int
}

func (s secrets) Unwrap() error { return s.error }

// Hide returns a text without the lines in which gitleaks finds a secret. One that a terminal broke into two lines isn't found.
func (c *Copy) Hide(ctx context.Context, text string) (string, error) {
	var in secrets
	if err := c.Text(ctx, text); err == nil {
		return text, nil
	} else if !errors.As(err, &in) {
		return "", err
	}
	var scanned strings.Builder
	if _, err := pass(&scanned, strings.NewReader(added(text)), 0); err != nil {
		return "", err
	}
	lines, at := strings.Split(text, "\n"), 0
	for i, line := range strings.Split(scanned.String(), "\n")[ahead+2:] { // after the empty lines, the name and the @@
		if at == len(lines) || line != lines[at] {
			continue // pass put an empty line there
		}
		if slices.ContainsFunc(in.lines, func(s [2]int) bool { return s[0] <= i+ahead+3 && i+ahead+3 <= s[1] }) {
			lines[at] = "[a line with a secret]"
		}
		at++
	}
	text = strings.Join(lines, "\n")
	if err := c.Text(ctx, text); err != nil { // pass left a line out, and none after it was found again
		return "", fmt.Errorf("%w: %w", ErrHidden, err)
	}
	return text, nil
}

// scan says whether gitleaks finds a secret in what write writes. It finds mistakes. It can't find what somebody hides.
func (c *Copy) scan(ctx context.Context, write func(context.Context, io.Writer) error) error {
	ctx, cancel := context.WithTimeout(ctx, slow)
	defer cancel()
	read := func(to io.Writer, line int) (string, error) {
		from, into := io.Pipe()
		go func() { into.CloseWithError(write(ctx, into)) }()
		file, err := pass(to, from, line)
		from.CloseWithError(err)
		return file, err
	}
	scan := exec.CommandContext(ctx, "sh", "-c", `ulimit -d 1048576 && exec "$@"`, "sh", c.Scanner, "stdin", "--no-banner", "--no-color", "--redact",
		"--ignore-gitleaks-allow", "--log-level=error", "--report-format=json", "--report-path=-")
	// It reads its settings from both of these. The kernel's limit can stop it a little late, and with the other it needs less.
	scan.Dir, scan.Env = c.Dir, []string{"GOMEMLIMIT=900MiB"}
	var report, said text // it says first why it ends
	scan.Stdout, scan.Stderr = &report, &said
	in, err := scan.StdinPipe()
	if err != nil {
		return err
	}
	if err := scan.Start(); err != nil {
		return err
	}
	_, err = read(in, 0)
	err = errors.Join(err, in.Close())
	ended := scan.Wait()
	if report.over {
		return refused("far too much in it looks like a secret")
	}
	type finding struct {
		RuleID             string
		StartLine, EndLine int
	}
	var found []finding
	if bad := json.Unmarshal([]byte(report.String()), &found); bad != nil || ended != nil && len(found) == 0 {
		return failed("the scan for secrets", errors.Join(ended, bad, err, ctx.Err()), []byte(said.String()))
	} else if len(found) == 0 {
		return err
	}
	first := slices.MinFunc(found, func(a, b finding) int { return a.StartLine - b.StartLine })
	file, _ := read(io.Discard, first.StartLine)
	out := secrets{error: refused("%d places look like a secret, the first in %.300q (%s)", len(found), file, first.RuleID)}
	for _, f := range found {
		out.lines = append(out.lines, [2]int{f.StartLine, f.EndLine})
	}
	return out
}

var (
	// sum is a line of go.sum. Its hash looks like a secret, and can't be written differently.
	sum = regexp.MustCompile(`^\S+ v\S+ h1:[A-Za-z0-9+/]{43}=\n?$`)
	// open is a line whose value may stand on the next one.
	open = regexp.MustCompile(`[=:([{,>\\]\s*$`)
)

const ahead = 100_000 // empty lines before what is scanned

// pass gives the scanner what is new in a diff, as it stands in the files: without the marks in front, the lines that are
// taken away, and the old line that Git writes behind @@. It says which file or commit began last before a line of what it
// gave. If a name holds a secret, the line above already does, so the name isn't given.
//
// The scanner stops at once if what it reads first looks like an archive, so empty lines come first: more than it reads at
// a time. It reads in parts, and misses what lies across two of them, unless there is an empty line to part them at.
func pass(to io.Writer, from io.Reader, before int) (file string, err error) {
	w, r, n := bufio.NewWriter(to), bufio.NewReaderSize(from, 1<<16), ahead
	_, _ = w.WriteString(strings.Repeat("\n", n)) // Flush gives its error, and that of each Write
	marks := 0                                    // how many are in front of a line: one for each parent, and none outside of a file's text
	for begins, out, since := true, false, 0; ; {
		line, err := r.ReadSlice('\n') // or the next part of a long one
		if begins && bytes.HasPrefix(line, []byte("@@")) {
			marks, out, line = bytes.IndexByte(line, ' ')-1, false, []byte("@@\n")
		} else if begins && len(line) > marks && marks > 0 && bytes.IndexByte([]byte("+- \\"), line[0]) >= 0 {
			out = bytes.IndexByte(line[:marks], '+') < 0 || bytes.IndexByte(line[:marks], '-') >= 0 || sum.Match(line[marks:])
			line = line[marks:]
		} else if begins {
			name, ok := bytes.CutPrefix(line, []byte("+++ "))
			if (ok || bytes.HasPrefix(line, []byte("commit "))) && n+1 < before {
				file = string(bytes.TrimSpace(name))
			}
			marks, out = 0, false
			line = bytes.TrimPrefix(line, []byte(" ")) // a commit's text has one in front
		}
		if !out {
			_, _ = w.Write(line)
			since += len(line)
		}
		if begins = err != bufio.ErrBufferFull; begins && !out {
			n++
			if since > 4000 && !open.Match(line) {
				_ = w.WriteByte('\n')
				n, since = n+1, 0
			}
		}
		if err == io.EOF {
			return file, w.Flush()
		} else if err != nil && err != bufio.ErrBufferFull {
			return "", err
		}
	}
}
