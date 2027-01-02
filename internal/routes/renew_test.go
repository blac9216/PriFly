//go:build linux

package routes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// renewer has a stand-in for Codex: a script that does what the word after it says once it is asked to renew.
func renewer(t *testing.T, does string) Renewer {
	t.Helper()
	s := signIns(t)
	claude, far := s.Accounts["claude-main"], start.Add(1000*time.Hour)
	claude.Until = &far
	s.Accounts["claude-main"] = claude
	program := filepath.Join(t.TempDir(), "codex")
	script := `#!/bin/sh
[ "$1" = app-server ] && [ "$HOME" = "$CODEX_HOME" ] && [ -z "$SECRET" ] || exit 1
read first; echo '{"method":"note"}'; echo '{"id":0,"result":{}}'
read then; read ask; echo '{"id":1,"method":"ask"}'; echo '{"id":7,"result":{}}'
case "$first$then$ask" in *initialize*initialized*account/read*'"refreshToken":true'*) ;; *) exit 1;; esac
grep -q LONG-LIVED "$HOME/auth.json" || exit 1
` + does + `
echo '{"id":1,"error":{"message":"PLANTED"}}'; sleep 60`
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRET", "x")
	return Renewer{SignIns: s, Codex: program, Now: func() time.Time { return start }, Idle: func(context.Context, string) (bool, error) { return true, nil }, Env: []string{"NEW=" + auth(start.Add(240*time.Hour).Unix())}}
}

const saves = `printf %s "$NEW" >"$HOME/auth.json"`

func (r Renewer) lasts(t *testing.T, d time.Duration) bool {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(r.Dir, ".*"))
	if err != nil {
		t.Fatal(err)
	}
	return r.Lasts("codex-main", start.Add(d-spare)) == nil && len(left) == 0
}

func TestASignInIsRenewedBeforeItEnds(t *testing.T) {
	for left, want := range map[time.Duration]bool{due: true, -time.Hour: true, due + time.Second: false} {
		r := renewer(t, saves)
		r.put(t, "codex-main", auth(start.Add(left).Unix()))
		if did, err := r.Renew(context.Background(), "codex-main"); did != want || err != nil || r.lasts(t, 240*time.Hour) != want {
			t.Error(left, did, err)
		}
	}
	r := renewer(t, saves)
	r.put(t, "claude-main", "sk-ant-oat01-stand_in-00")
	if did, err := r.Renew(context.Background(), "claude-main"); did || err != nil {
		t.Error("Claude Code's isn't renewed", did, err)
	}
	if did, err := r.Renew(context.Background(), "codex-main"); did || err == nil {
		t.Error("there is none", did, err)
	}
}

func TestNoAttemptRunsWhileASignInIsRenewed(t *testing.T) {
	r := renewer(t, saves)
	r.put(t, "codex-main", auth(start.Add(time.Hour).Unix()))
	runs, away := true, error(nil)
	r.Idle = func(_ context.Context, account string) (bool, error) {
		if account != "codex-main" || r.Lasts(account, start.Add(-time.Hour)) == nil {
			t.Error("an attempt could start on", account)
		}
		return !runs, away
	}
	if did, err := r.Renew(context.Background(), "codex-main"); did || err != ErrNotAsked || !r.lasts(t, time.Hour) || r.lasts(t, 2*time.Hour) {
		t.Error("renewed while an attempt runs", did, err)
	}
	runs, away = false, errors.New("away")
	if did, err := r.Renew(context.Background(), "codex-main"); did || !errors.Is(err, away) || !r.lasts(t, time.Hour) {
		t.Error("renewed though nobody knows", did, err)
	}
}

func TestARenewalThatFailsLeavesTheSignIn(t *testing.T) {
	for what, does := range map[string]string{"refused": ":", "no answer": "exit 0", "no sign-in": `echo PLANTED >"$HOME/auth.json"`, "one that can't be renewed": `printf %s "$OLD" >"$HOME/auth.json"`, "one that nobody can use": `printf %s "$ODD" >"$HOME/auth.json"`, "none": `rm "$HOME/auth.json"`, "the same one in other words": `echo >>"$HOME/auth.json"`} {
		r := renewer(t, does)
		r.Env = append(r.Env, "OLD="+strings.Replace(auth(start.Add(99*time.Hour).Unix()), "LONG-LIVED", "", 1), "ODD="+auth("one day"))
		r.put(t, "codex-main", auth(start.Add(time.Hour).Unix()))
		did, err := r.Renew(context.Background(), "codex-main")
		if did || err == nil || strings.Contains(err.Error(), "PLANTED") || strings.Contains(err.Error(), "gave no answer") != (what == "no answer") || !r.lasts(t, time.Hour) {
			t.Error(what, did, err)
		}
		r.Codex = renewer(t, saves).Codex
		if did, err := r.Renew(context.Background(), "codex-main"); !did || err != nil || !r.lasts(t, 240*time.Hour) {
			t.Error("the next one, after", what, did, err)
		}
	}
	r := renewer(t, "")
	r.put(t, "codex-main", auth(start.Unix()))
	wrote := os.WriteFile(r.Codex, []byte("#!/bin/sh\nread a; exec <&-; echo '{\"id\":0}'; sleep 0.1"), 0o755)
	if did, err := r.Renew(context.Background(), "codex-main"); wrote != nil || did || err == nil || !strings.Contains(err.Error(), "gave no answer") {
		t.Error("it ends after its first answer:", did, err)
	}
	limit = 300 * time.Millisecond
	defer func() { limit = 2 * time.Minute }()
	for _, does := range []string{"sleep 60", "setsid sleep 30 & exit 0"} {
		r := renewer(t, does)
		r.put(t, "codex-main", auth(start.Unix()))
		began := time.Now()
		if did, err := r.Renew(context.Background(), "codex-main"); did || err == nil || time.Since(began) > 10*time.Second || !r.lasts(t, 0) {
			t.Error("it doesn't end:", does, did, err)
		}
	}
}

func TestAStopBeginsNoRenewalAndEndsNone(t *testing.T) {
	r := renewer(t, `touch "$HOME/../asked"; sleep 0.3; `+saves)
	r.put(t, "codex-main", auth(start.Add(time.Hour).Unix()))
	for what, says := range map[string]error{"nobody hears it": nil, "it is heard": context.Canceled} {
		ctx, stop := context.WithCancel(context.Background())
		r.Idle = func(context.Context, string) (bool, error) { stop(); return says == nil, says }
		for range 2 { // the stop comes while it is asked, and is there already
			if did, err := r.Renew(ctx, "codex-main"); did || err != ErrNotAsked || !r.lasts(t, time.Hour) || r.lasts(t, 2*time.Hour) {
				t.Error("begun after a stop,", what, did, err)
			}
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	r.Idle = func(context.Context, string) (bool, error) { return true, nil }
	go func() {
		for _, err := os.Stat(filepath.Join(r.Dir, "asked")); err != nil; _, err = os.Stat(filepath.Join(r.Dir, "asked")) {
			time.Sleep(time.Millisecond)
		}
		stop()
	}()
	if did, err := r.Renew(ctx, "codex-main"); !did || err != nil || ctx.Err() == nil || !r.lasts(t, 240*time.Hour) {
		t.Error("the stop cut it off", did, err)
	}
}

func TestTheOwnersNewSignInCounts(t *testing.T) {
	r := renewer(t, `printf %s "$OWN" >"$HOME/../codex-main"; `+saves)
	r.Env = append(r.Env, "OWN="+auth(start.Add(100*time.Hour).Unix()))
	r.put(t, "codex-main", auth(start.Add(time.Hour).Unix()))
	if did, err := r.Renew(context.Background(), "codex-main"); did || err != nil || !r.lasts(t, 100*time.Hour) || r.lasts(t, 101*time.Hour) {
		t.Error("the owner's is lost", did, err)
	}
}

func TestANewSignInMayEndSooner(t *testing.T) {
	r := renewer(t, `printf %s "$SHORT" >"$HOME/auth.json"`)
	r.put(t, "codex-main", auth(start.Add(71*time.Hour).Unix()))
	short := auth(start.Add(24 * time.Hour).Unix())
	for _, next := range []string{short, strings.Replace(short, "LONG-LIVED", "ANOTHER", 1)} { // and only what renews it may be new
		r.Env = append(r.Env, "SHORT="+next)
		if did, err := r.Renew(context.Background(), "codex-main"); !did || err != nil || !r.lasts(t, 24*time.Hour) || r.lasts(t, 71*time.Hour) {
			t.Error(did, err)
		}
	}
}

func TestARenewalThatNobodySawIsntLost(t *testing.T) {
	r := renewer(t, "exit 1")
	r.put(t, "codex-main", auth(start.Unix()))
	home := filepath.Join(r.Dir, ".codex-main.renewed")
	put := func(ends time.Time, from string) {
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.WriteFile(filepath.Join(home, "from"), sum([]byte(from)), 0o600), os.WriteFile(filepath.Join(home, "auth.json"), []byte(auth(ends.Unix())), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	put(start.Add(240*time.Hour), auth(start.Unix()))
	if did, err := r.Renew(context.Background(), "codex-main"); !did || err != nil || !r.lasts(t, 240*time.Hour) {
		t.Error(did, err)
	}
	// The owner signed in again meanwhile, so what was left is older, also when it ends later. It keeps nobody waiting.
	r.put(t, "codex-main", auth(start.Add(100*time.Hour).Unix()))
	put(start.Add(240*time.Hour), auth(start.Unix()))
	if did, err := r.Renew(context.Background(), "codex-main"); did || err != nil || !r.lasts(t, 100*time.Hour) || r.lasts(t, 101*time.Hour) {
		t.Error("an older sign-in came back", did, err)
	}
}
