//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestStarted is the program that TestAHarnessIsStarted runs. It becomes the script that plays the harness.
func TestStarted(t *testing.T) {
	if from := os.Getenv("FROM"); from != "" {
		t.Fatal(start(os.Getenv("WHICH"), "m", "low", os.Getenv("DIR"), from, os.Getenv("CANDIDATE")))
	}
}

func TestAHarnessIsStarted(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	put := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, exe := range []string{"claude", "codex"} {
		put(filepath.Join(bin, exe), "#!/bin/sh\necho in $(pwd)\necho \"$@\"\nenv\ncd \"$HOME\" && find . -type f -perm 600 | sort; find . -type d -name '.c*' ! -perm 700\ncat .codex/* .claude.json .claude-code.json 2>/dev/null\nexit 0\n")
	}
	in := map[string]string{"claude-code": "in " + dir, "codex-cli": "in /"} // Codex outside the repository, whose settings it would obey
	for who, want := range map[[2]string][]string{                           // the harness, and a Reviewer's candidate
		{"claude-code", "c"}: {`"-candidate=c","code",`, "--allowedTools Bash,Read,mcp__code\n"},
		{"claude-code", ""}:  {`"-writes","code","` + dir + `","`, `/.code"]`, "CLAUDE_CODE_OAUTH_TOKEN=signed\n", "/.claude-code.json ", "\n./.claude-code.json\n./.claude.json\n", `{"` + dir + `":{"hasTrustDialogAccepted":true}}`, "Bash,Read,Edit,Write,mcp__code\n"},
		{"codex-cli", "c"}:   {`"-candidate=c","code","` + dir + `","`, `/.code"]`, "\n./.codex/auth.json\n./.codex/config.toml\nsigned"},
	} {
		which := who[0]
		for _, missing := range []string{"", "sign-in", "instructions.md", "HOME", "DIR", "program"} {
			from, home, path := t.TempDir(), t.TempDir(), bin+":"
			for _, name := range []string{"sign-in", "instructions.md"} {
				if name != missing {
					put(filepath.Join(from, name), "signed\n")
				} else if which == "codex-cli" { // empty, not absent
					put(filepath.Join(from, name), "\n")
				}
			}
			if missing == "program" {
				path = ""
			}
			c := exec.Command(os.Args[0], "-test.run=^TestStarted$")
			c.Dir = home
			c.Env = []string{"PATH=" + path + "/usr/bin:/bin", "HOME=" + home, "WHICH=" + which, "FROM=" + from, "DIR=" + dir, "TERM=t", "GOCACHE=/c", "GOMODCACHE=/m", "GOTOOLCHAIN=local", "SECRET=x", "CANDIDATE=" + who[1]}
			if missing == "HOME" || missing == "DIR" {
				c.Env = append(c.Env, missing+"=in-the-tree") // the last one counts
			}
			raw, err := c.CombinedOutput()
			out := string(raw)
			if missing != "" {
				why := map[string]string{"sign-in": "there is no sign-in", "instructions.md": "there is no instructions.md"}[missing]
				if left, _ := os.ReadDir(home); err == nil || len(left) != 0 || !strings.Contains(out, why) {
					t.Errorf("%s starts without %s, or doesn't say so: %s", which, missing, out)
				}
				continue
			}
			for _, w := range append(want, in[which]+"\n", first+" The repository is in "+dir+".", "HOME="+home+"\n", "TERM=t\n", "GOCACHE=/c\n", "GOMODCACHE=/m\n", "GOTOOLCHAIN=local\n") {
				if err != nil || !strings.Contains(out, w) || strings.Contains(out, "SECRET") {
					t.Errorf("%s: %v, no %q in %s", which, err, w, out)
				}
			}
		}
	}
}

func TestWhatAHarnessIsTold(t *testing.T) {
	code := []string{"/w", "-candidate=c", "code", `/a "b"`}
	for which, want := range map[string]harness{
		"claude-code": {
			in: "/tree",
			argv: []string{"claude", first + " The repository is in /tree.", "--model", "m-1[1m]", "--effort", "low", "--permission-mode", "dontAsk", "--setting-sources", "", "--strict-mcp-config",
				"--mcp-config", ".claude-code.json", "--tools", "Bash,Read,ToolSearch", "--allowedTools", "Bash,Read,mcp__code"},
			env: []string{"CLAUDE_CODE_OAUTH_TOKEN=s", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1",
				"CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1"},
			files: map[string]string{
				".claude.json":      `{"hasCompletedOnboarding":true,"projects":{"/tree":{"hasTrustDialogAccepted":true}}}`,
				".claude-code.json": `{"mcpServers":{"code":{"args":["-candidate=c","code","/a \"b\""],"command":"/w"}}}`,
			}},
		"codex-cli": {
			in:   "/",
			argv: []string{"codex", "--no-daemon", "--model", "m-1[1m]", "--sandbox", "danger-full-access", "--ask-for-approval", "never", first + " The repository is in /tree."},
			files: map[string]string{".codex/auth.json": "s", ".codex/config.toml": `model_reasoning_effort = "low"
check_for_update_on_startup = false
cli_auth_credentials_store = "file"
web_search = "disabled"
project_doc_max_bytes = 0
[skills]
include_instructions = false
bundled.enabled = false
[agents]
enabled = false
[projects."/"]
trust_level = "trusted"
[mcp_servers.code]
command = "/w"
args = ["-candidate=c","code","/a \"b\""]
env_vars = ["PATH", "GOMODCACHE", "GOCACHE", "GOTOOLCHAIN"]
required = true
startup_timeout_sec = 60
`}},
	} {
		if h, err := plan(which, "m-1[1m]", "low", "/tree", "s", code, false); err != nil || !reflect.DeepEqual(h, want) {
			t.Errorf("%v\n%q\n%q", err, h, want)
		}
	}
	for _, bad := range [][3]string{{"claude", "m", "low"}, {"codex-cli", "--yolo", "low"}, {"codex-cli", "m", ""}, {"claude-code", "m\n", "low"}, {"claude-code", "m", "-p"}, {"claude-code", "a b", "low"}, {"claude-code", ".m", "low"}} {
		if _, err := plan(bad[0], bad[1], bad[2], "/tree", "s", code, true); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	for _, args := range [][]string{{"start", "codex-cli", "m", "low", "/tree"}, {"-writes", "-candidate=c", "start", "codex-cli", "m", "low", "/tree"}, {"-writes", "start", "codex-cli", "m"}} {
		if got := run(args, os.Stdout, os.Stderr); got != usage {
			t.Errorf("%q: %d", args, got)
		}
	}
}
