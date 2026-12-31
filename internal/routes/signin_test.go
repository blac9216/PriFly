//go:build linux

package routes

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
)

func claims(ends any) string {
	b, _ := json.Marshal(map[string]any{"exp": ends})
	return base64.RawURLEncoding.EncodeToString(b)
}

func auth(ends any) string {
	token := "head." + claims(ends) + ".PLANTED"
	return fmt.Sprintf(`{"auth_mode": "chatgpt", "OPENAI_API_KEY": null, "tokens": {"id_token": "id", "access_token": %q, "refresh_token": "LONG-LIVED", "account_id": "acc"}, "last_refresh": "2026-12-28T00:00:00Z", "other": "LONG-LIVED"}`, token)
}

func signIns(t *testing.T) SignIns {
	a, err := Read([]byte(table))
	if err != nil {
		t.Fatal(err)
	}
	s := SignIns{Dir: filepath.Join(t.TempDir(), "sign-ins"), Accounts: a.Accounts}
	claude := s.Accounts["claude-main"]
	ends := start.Add(2 * time.Hour)
	claude.Until = &ends
	s.Accounts["claude-main"] = claude
	if err := os.Mkdir(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s SignIns) put(t *testing.T, account, text string) {
	t.Helper()
	path := filepath.Join(s.Dir, account)
	os.Remove(path)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAnAttemptGetsOnlyWhatItNeedsToWork(t *testing.T) {
	s := signIns(t)
	ends := start.Add(2 * time.Hour)
	s.put(t, "claude-main", "sk-ant-oat01-stand_in-00\n")
	s.put(t, "codex-main", auth(ends.Unix()))
	for account, want := range map[string]string{"claude-main": "sk-ant-oat01-stand_in-00", "codex-main": `"refresh_token":""`} {
		got, err := s.For(account, ends.Add(-30*time.Minute))
		if err != nil || !strings.Contains(string(got), want) || strings.Contains(string(got), "LONG-LIVED") || strings.HasSuffix(string(got), "\n") {
			t.Errorf("%s: %s, %v", account, got, err)
		}
		if err := s.Lasts(account, ends.Add(-30*time.Minute+time.Second)); err == nil || !strings.Contains(err.Error(), "sign in again") {
			t.Error("it ends too early:", err)
		}
	}
	got, _ := s.For("codex-main", start)
	var is struct {
		Mode   string          `json:"auth_mode"`
		Key    json.RawMessage `json:"OPENAI_API_KEY"`
		Tokens map[string]string
	}
	if err := json.Unmarshal(got, &is); err != nil || is.Mode != "chatgpt" || string(is.Key) != "null" || is.Tokens["id_token"] != "id" || is.Tokens["account_id"] != "acc" || !strings.HasSuffix(is.Tokens["access_token"], ".PLANTED") || !strings.Contains(string(got), `"last_refresh":"2026-12-28T00:00:00Z"`) {
		t.Errorf("%s %v", got, err)
	}
}

func TestWhatIsNoSubscriptionsSignIn(t *testing.T) {
	s := signIns(t)
	good := auth(start.Add(24 * time.Hour).Unix())
	for text, account := range map[string]string{
		"sk-ant-api03-PLANTED-0000": "claude-main",
		"x sk-ant-oat01-PLANTED-00": "claude-main",
		"sk-ant-oat01-PLANTED-00 x": "claude-main",
		"":                          "claude-main",
		"PLANTED":                   "codex-main",
		strings.Replace(good, "null", `"PLANTED"`, 1): "codex-main",
		strings.Replace(good, "chatgpt", "apikey", 1): "codex-main",
		strings.Replace(good, `"id"`, `""`, 1):        "codex-main",
		strings.Replace(good, `"acc"`, `""`, 1):       "codex-main",
		strings.Replace(good, "head.", "", 1):         "codex-main",
		strings.Replace(good, ".PLANTED", "", 1):      "codex-main",
		auth("PLANTED"):                               "codex-main",
		auth(start.Add(24 * time.Hour).UnixMilli()):   "codex-main", // milliseconds
		auth(-1): "codex-main",
		strings.Replace(good, `"access_token"`, `"other"`, 1): "codex-main",
	} {
		s.put(t, account, text)
		if got, err := s.For(account, start); err == nil || got != nil || strings.Contains(err.Error(), "PLANTED") {
			t.Errorf("%q: %s, %v", text, got, err)
		}
	}
	for what, text := range map[string]string{"no exp": strings.Replace(good, "."+claims(start.Add(24*time.Hour).Unix())+".", ".e30.", 1), "an empty one": auth(nil)} {
		s.put(t, "codex-main", text)
		if err := s.Lasts("codex-main", start); err == nil || !strings.HasSuffix(err.Error(), "nothing says how long it lasts") {
			t.Errorf("%s: %v", what, err)
		}
	}
	s.put(t, "claude-main", "sk-ant-oat01-stand_in-00")
	claude := s.Accounts["claude-main"]
	claude.Until = nil
	s.Accounts["claude-main"] = claude
	if s.Lasts("claude-main", start) == nil {
		t.Error("nobody said how long it lasts")
	}
}

// While a sign-in is renewed nobody gets the old one. That passes by itself.
func TestARenewalIsWaitedFor(t *testing.T) {
	s := signIns(t)
	s.put(t, "codex-main", auth(start.Add(24*time.Hour).Unix()))
	if err := os.Mkdir(filepath.Join(s.Dir, ".codex-main.renewed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := s.For("codex-main", start); got != nil || !errors.Is(err, candidate.ErrBusy) || !errors.Is(err, candidate.ErrNotYet) {
		t.Errorf("%s, %v", got, err)
	}
	s.put(t, "claude-main", "sk-ant-oat01-stand_in-00")
	if err := s.Lasts("claude-main", start); err != nil {
		t.Error("another account's:", err)
	}
}

func TestOnlyPriFlyReadsTheSignIns(t *testing.T) {
	s := signIns(t)
	good := auth(start.Add(24 * time.Hour).Unix())
	path := filepath.Join(s.Dir, "codex-main")
	for what, how := range map[string]func() error{
		"others read the file":    func() error { return os.Chmod(path, 0o640) },
		"others enter the folder": func() error { return os.Chmod(s.Dir, 0o750) },
		"it is a link":            func() error { return os.Rename(path, path+"x") },
		"it is a folder":          func() error { os.Remove(path); return os.Mkdir(path, 0o700) },
		"it is a pipe":            func() error { os.Remove(path); return syscall.Mkfifo(path, 0o600) },
		"there is no file":        func() error { return os.Remove(path) },
		"the folder isn't there":  func() error { return os.Rename(s.Dir, s.Dir+"x") },
		"the folder is a link": func() error {
			return errors.Join(os.Rename(s.Dir, s.Dir+"x"), os.Symlink(s.Dir+"x", s.Dir))
		},
	} {
		s = signIns(t)
		path = filepath.Join(s.Dir, "codex-main")
		s.put(t, "codex-main", good)
		if err := s.Lasts("codex-main", start); err != nil {
			t.Fatal(err)
		}
		if err := how(); err != nil {
			t.Fatal(err)
		}
		if what == "it is a link" {
			if err := os.Symlink(path+"x", path); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Lasts("codex-main", start); err == nil || errors.Is(err, candidate.ErrBusy) || strings.HasSuffix(what, "a pipe") && !strings.Contains(err.Error(), "no plain file") {
			t.Error(what, err)
		}
	}
	s = signIns(t)
	s.Accounts["../codex-main"] = s.Accounts["codex-main"]
	if err := os.WriteFile(s.Dir+"/../codex-main", []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if s.Lasts("../codex-main", start) == nil || s.Lasts("other", start) == nil {
		t.Error("an account that isn't there")
	}
	if s.put(t, "other", good); s.Lasts("other", start) == nil {
		t.Error("an account that no table has")
	}
}
