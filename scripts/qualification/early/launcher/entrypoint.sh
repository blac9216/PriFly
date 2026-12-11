#!/bin/sh
# Starts one Q12 attempt's harness in interactive mode inside its container (#221). launcher.sh creates the
# container with this as its command, the run id in PRIFLY_RUN, the workspace path in PRIFLY_WORKSPACE (the
# working directory), HOME on a private tmpfs, the credential file read-only at /prifly/cred and the result
# directory at /prifly/result. A HerdR pane then starts it attached, output only (docker start --attach).
# Usage: entrypoint.sh codex-cli|claude-code MODEL EFFORT
# Before the harness starts it writes the harness's first-run state into HOME, so neither stops at a
# question: Claude Code's onboarding and folder trust, Codex's folder trust and update check. It prints one
# marker line, PRIFLY-ATTEMPT <run> <harness> START, that launch waits for. The harness's first prompt asks
# it to run sh /prifly/submit.sh once; that is the attempt's typed result. The credential never appears on
# an argv or in the container's configuration: Claude Code reads it from its environment
# (CLAUDE_CODE_OAUTH_TOKEN, set here from the file), Codex from $HOME/.codex/auth.json (copied here).
set -eu
[ $# -eq 3 ] || { echo "usage: entrypoint.sh codex-cli|claude-code MODEL EFFORT" >&2; exit 2; }
harness=$1 model=$2 effort=$3
prompt="Run this exact shell command once, then stop and wait: sh /prifly/submit.sh"
umask 077
case $harness in
  claude-code)
    printf '{"hasCompletedOnboarding":true,"projects":{"%s":{"hasTrustDialogAccepted":true}}}\n' \
      "$PRIFLY_WORKSPACE" >"$HOME/.claude.json"
    CLAUDE_CODE_OAUTH_TOKEN="$(cat /prifly/cred)"
    export CLAUDE_CODE_OAUTH_TOKEN
    echo "PRIFLY-ATTEMPT $PRIFLY_RUN $harness START"
    # The prompt goes first: --allowedTools takes every following word up to the next option.
    exec claude "$prompt" --model "$model" --effort "$effort" --permission-mode dontAsk \
      --allowedTools "Bash(sh /prifly/submit.sh)" ;;
  codex-cli)
    mkdir -p "$HOME/.codex"
    cat /prifly/cred >"$HOME/.codex/auth.json"
    printf '%s\n' "model_reasoning_effort = \"$effort\"" 'check_for_update_on_startup = false' \
      'cli_auth_credentials_store = "file"' "[projects.\"$PRIFLY_WORKSPACE\"]" 'trust_level = "trusted"' \
      >"$HOME/.codex/config.toml"
    echo "PRIFLY-ATTEMPT $PRIFLY_RUN $harness START"
    exec codex --no-daemon --model "$model" --sandbox danger-full-access --ask-for-approval never "$prompt" ;;
  *) echo "entrypoint: unknown harness $harness" >&2; exit 2 ;;
esac
