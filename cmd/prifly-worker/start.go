//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// given is where PriFly puts what one attempt gets to read.
const given = "/run/prifly/given"

// first is all that a harness is told on its command line, where every process of the attempt can read it.
const first = "Read the file " + given + "/instructions.md completely, and do what it says."

var name = regexp.MustCompile(`^[a-z0-9][a-zA-Z0-9.\[\]-]*$`) // of a model or an effort: never an option, and it needs no quotes

// harness is how one of the two is started: its folder, its arguments, what it finds in its environment, and its files under HOME.
type harness struct {
	in        string
	argv, env []string
	files     map[string]string
}

// plan says how to start a harness so that it asks nobody anything: not to sign in, to trust the folder, or to allow a tool.
// code is the command for its lookup tools, and only writes gives it the tools that change files.
func plan(which, model, effort, dir, signIn string, code []string, writes bool) (harness, error) {
	if !name.MatchString(model) || !name.MatchString(effort) {
		return harness{}, fmt.Errorf("%q or %q isn't the name of a model or an effort", model, effort)
	}
	prompt := first + " The repository is in " + dir + "."
	text := func(v any) string { b, _ := json.Marshal(v); return string(b) } // strings and maps of them always become JSON
	switch which {
	case "claude-code":
		tools := "Bash,Read"
		if writes {
			tools += ",Edit,Write"
		}
		return harness{in: dir,
			// The prompt goes first: --allowedTools takes every following word up to the next option.
			argv: []string{"claude", prompt, "--model", model, "--effort", effort, "--permission-mode", "dontAsk", "--setting-sources", "",
				"--strict-mcp-config", "--mcp-config", ".claude-code.json", "--tools", tools + ",ToolSearch", "--allowedTools", tools + ",mcp__code"},
			env: []string{"CLAUDE_CODE_OAUTH_TOKEN=" + signIn, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1",
				"CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1"},
			files: map[string]string{
				".claude.json":      text(map[string]any{"hasCompletedOnboarding": true, "projects": map[string]any{dir: map[string]bool{"hasTrustDialogAccepted": true}}}),
				".claude-code.json": text(map[string]any{"mcpServers": map[string]any{"code": map[string]any{"command": code[0], "args": code[1:]}}}),
			}}, nil
	case "codex-cli":
		// Codex takes settings, hooks, tools and instructions from the folder it starts in, once that is trusted, and asks about one that
		// isn't. So it starts outside the repository, in a folder where a Worker can put nothing. deploy/worker/codex.toml says more.
		return harness{in: "/",
			argv: []string{"codex", "--no-daemon", "--model", model, "--sandbox", "danger-full-access", "--ask-for-approval", "never", prompt},
			files: map[string]string{
				".codex/auth.json": signIn,
				// A JSON string is a TOML string too. The harness doesn't start without the lookup tools.
				".codex/config.toml": strings.Join([]string{"model_reasoning_effort = " + text(effort), "check_for_update_on_startup = false",
					`cli_auth_credentials_store = "file"`, `web_search = "disabled"`, "project_doc_max_bytes = 0", "[skills]", "include_instructions = false", "bundled.enabled = false",
					"[agents]", "enabled = false", `[projects."/"]`, `trust_level = "trusted"`, "[mcp_servers.code]", "command = " + text(code[0]),
					"args = " + text(code[1:]), `env_vars = ["PATH", "GOMODCACHE", "GOCACHE", "GOTOOLCHAIN"]`, "required = true", "startup_timeout_sec = 60", ""}, "\n"),
			}}, nil
	}
	return harness{}, fmt.Errorf("%q isn't an admitted harness", which)
}

// start becomes the harness, for a Reviewer of candidate, or for an Implementer if that is empty. It comes back only with an error.
func start(which, model, effort, dir, from, candidate string) error {
	var signIn string
	for _, file := range []string{"instructions.md", "sign-in"} {
		raw, err := os.ReadFile(filepath.Join(from, file))
		if signIn = strings.TrimSpace(string(raw)); err != nil || signIn == "" {
			return errors.Join(fmt.Errorf("there is no %s", file), err)
		}
	}
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) || !filepath.IsAbs(dir) { // without a HOME its files would be in the tree, and the sign-in with them
		return fmt.Errorf("HOME %q or the repository %q is not an absolute path", home, dir)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	who := "-candidate=" + candidate
	if candidate == "" {
		who = "-writes"
	}
	h, err := plan(which, model, effort, dir, signIn, []string{self, who, "code", dir, filepath.Join(home, ".code")}, candidate == "")
	if err != nil {
		return err
	}
	exe, err := exec.LookPath(h.argv[0])
	if err != nil {
		return err
	}
	for path, text := range h.files {
		path = filepath.Join(home, path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			return err
		}
	}
	for i, a := range h.argv {
		if _, is := h.files[a]; is {
			h.argv[i] = filepath.Join(home, a)
		}
	}
	for _, name := range []string{"HOME", "PATH", "TERM", "GOMODCACHE", "GOCACHE", "GOTOOLCHAIN"} { // and nothing else of the container's
		if v := os.Getenv(name); v != "" {
			h.env = append(h.env, name+"="+v)
		}
	}
	if err := os.Chdir(h.in); err != nil {
		return err
	}
	return syscall.Exec(exe, h.argv, h.env)
}
