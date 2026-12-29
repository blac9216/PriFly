//go:build linux

// Package codeintel gives a Worker Serena's answers about its own tree. It runs inside the attempt, between the harness and a
// Serena of that attempt alone, and lets only the admitted tools answer. It holds no knowledge itself, and PriFly's side never
// sees it.
//
// NOTHING MAY USE THIS BEFORE #84 CLOSES: an answer can be out of date, and doesn't say so.
package codeintel

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

//go:embed profile.json
var profileJSON []byte

type profile struct {
	Versions map[string]struct {
		Ask  []string
		Says string
	}
	Read, Write, Environment []string
	Settings                 map[string]any
}

// ErrProfile says that a tool isn't the admitted one.
var ErrProfile = errors.New("this isn't the admitted tool")

// Tree is what a Worker may look up.
type Tree struct {
	Dir string
	// Home is a private folder outside Dir, for settings and caches. Who starts the go-between makes a new one for each attempt:
	// what lies there already isn't looked at, not even a link that leads into Dir.
	Home   string
	Writes bool // with the tools that write, for an Implementer; a Reviewer gets none of them
}

type relay struct {
	Tree
	profile
	allowed []string
	env     []string
	out     io.Writer
	serena  io.WriteCloser
	said    *bufio.Scanner
	asked   int
}

// open writes the settings of the tools, and asks each for its version. Every one that isn't admitted is named in an ErrProfile.
func open(ctx context.Context, t Tree) (*relay, error) {
	r := &relay{Tree: t}
	if err := json.Unmarshal(profileJSON, &r.profile); err != nil {
		return nil, err
	}
	r.allowed = r.Read
	if t.Writes {
		r.allowed = slices.Concat(r.Read, r.Write)
	}
	if err := r.prepare(); err != nil {
		return nil, err
	}
	var wrong error
	for _, name := range slices.Sorted(maps.Keys(r.Versions)) {
		v := r.Versions[name]
		said, err := r.run(ctx, v.Ask...)
		if err != nil || said != v.Says && !(strings.HasSuffix(v.Says, ".") && strings.HasPrefix(said, v.Says)) {
			wrong = errors.Join(wrong, fmt.Errorf("%w: %s says %.200q, and %q is admitted", ErrProfile, name, said, v.Says), err)
		}
	}
	return r, wrong
}

// prepare writes the settings into Home, so that nothing of the tools lands in the tree.
func (r *relay) prepare() error {
	if rel, err := filepath.Rel(r.Dir, r.Home); err != nil || filepath.IsLocal(rel) || !filepath.IsAbs(r.Home) {
		return errors.Join(fmt.Errorf("the tools can't keep their files in %q: it isn't outside %q", r.Home, r.Dir), err)
	}
	settings := maps.Clone(r.Settings)
	settings["fixed_tools"] = r.allowed
	settings["project_serena_folder_location"] = filepath.Join(r.Home, "project")
	raw, err := json.Marshal(settings) // JSON is YAML too
	if err != nil {
		return err
	}
	for path, text := range map[string][]byte{".serena/serena_config.yml": raw, ".config/go/telemetry/mode": []byte("off")} {
		path = filepath.Join(r.Home, path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, text, 0o600)); err != nil {
			return err
		}
	}
	r.env = append([]string{"HOME=" + r.Home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}, r.Environment...)
	for _, name := range []string{"PATH", "GOMODCACHE"} { // and nothing else of the attempt's own
		if v := os.Getenv(name); v != "" {
			r.env = append(r.env, name+"="+v)
		}
	}
	return nil
}

func (r *relay) run(ctx context.Context, args ...string) (string, error) {
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	c.Dir, c.Env = r.Dir, r.env
	out, err := c.Output()
	if end := new(exec.ExitError); errors.As(err, &end) {
		err = fmt.Errorf("%s: %w: %s", args[0], err, end.Stderr)
	}
	return strings.TrimSpace(string(out)), err
}

// patience is how long Serena may still take when nobody can ask any more. longest is how long it may take for one answer: its
// own limit of 120 seconds and some time on top, because a search can keep it so busy that it misses its own.
var patience, longest = 10 * time.Second, 135 * time.Second

// Serve answers the harness on in and out until in ends. Both speak MCP, one message a line. That Serena has ended shows at the
// next question, or when in ends.
func Serve(ctx context.Context, t Tree, in io.Reader, out, log io.Writer) error {
	patience, longest := patience, longest
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	limit := func(d time.Duration, what string) *time.Timer {
		return time.AfterFunc(d, func() { stop(fmt.Errorf("serena was stopped: %s after %s", what, d)) })
	}
	r, err := open(ctx, t)
	if err != nil {
		return err
	}
	r.out = out
	c := exec.CommandContext(ctx, "serena", "start-mcp-server", "--project", t.Dir, "--context", "ide", "--transport", "stdio")
	c.Dir, c.Env, c.Stderr, c.WaitDelay = t.Dir, r.env, log, patience
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL} // a busy one wouldn't notice that the go-between was killed
	r.serena, err = c.StdinPipe()
	said, err2 := c.StdoutPipe()
	if err := errors.Join(err, err2, c.Start()); err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { said.Close() }) // a child of Serena's may still hold the other end
	r.said = lines(said)
	asked := make(chan string, 100) // read ahead, so that the end of in shows during a question too
	go func() {
		s := lines(in)
		for ctx.Err() == nil && s.Scan() {
			select {
			case asked <- s.Text():
			case <-ctx.Done():
			}
		}
		limit(patience, "the harness had ended, and it still ran")
		if err := s.Err(); err != nil {
			stop(fmt.Errorf("the harness can't be read: %w", err))
		}
		close(asked)
	}()
	for line := range asked {
		t := limit(longest, "it had not finished an answer")
		if err = r.answer([]byte(line)); !t.Stop() || err != nil {
			break
		}
	}
	r.serena.Close()
	defer limit(patience, "nobody could ask any more, and it still ran").Stop()
	return errors.Join(err, c.Wait(), context.Cause(ctx))
}
