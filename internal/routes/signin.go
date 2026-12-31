//go:build linux

package routes

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
)

// spare is how much longer than its attempt a sign-in has to last: Codex renews one 5 minutes before its end, and a clock can
// be off.
const spare = 30 * time.Minute

// SignIns is the owner of the subscriptions' sign-ins: a folder that only this process's user can enter, with one file for
// each account, named by it. No error says what is in a file.
type SignIns struct {
	Dir      string
	Accounts map[string]Account
}

var (
	setupToken = regexp.MustCompile(`^sk-ant-oat[0-9A-Za-z_-]{8,}$`) // of "claude setup-token". An API key begins with sk-ant-api
	jwt        = regexp.MustCompile(`^[^.]+\.([A-Za-z0-9_-]+)\.[^.]+(\..*)?$`)
)

// Lasts says why an account's sign-in can't be given to an attempt that may run until then. It is a Chooser's Lasts.
func (s SignIns) Lasts(account string, until time.Time) error {
	_, err := s.For(account, until)
	return err
}

// For is what an attempt is given of an account's sign-in, if that lasts. With it the attempt can't renew the sign-in, so
// nothing that it does ends the owner's own, or another attempt's.
func (s SignIns) For(account string, until time.Time) (give []byte, err error) {
	raw, err := s.read(account)
	if err != nil {
		return nil, fmt.Errorf("the sign-in of %s can't be read: %w", account, err)
	}
	if _, err := os.Lstat(s.renewed(account)); err == nil {
		return nil, fmt.Errorf("the sign-in of %s is being renewed: %w", account, candidate.ErrBusy)
	}
	a, ends := s.Accounts[account], time.Time{}
	switch a.Harness {
	case "claude-code":
		if give = []byte(strings.TrimSpace(string(raw))); !setupToken.Match(give) || a.Until == nil {
			return nil, fmt.Errorf("the sign-in of %s isn't a subscription's, or nobody said how long it lasts", account)
		}
		ends = *a.Until
	case "codex-cli":
		if give, ends, err = codex(raw); err != nil {
			return nil, fmt.Errorf("the sign-in of %s: %w", account, err)
		}
	default:
		return nil, fmt.Errorf("%s has no harness", account)
	}
	if ends.Before(until.Add(spare)) {
		return nil, fmt.Errorf("the sign-in of %s ends too early for it: sign in again", account)
	}
	return give, nil
}

// renewed is the folder in which an account's sign-in is renewed. While it is there, nobody is given the old one.
func (s SignIns) renewed(account string) string {
	return filepath.Join(s.Dir, "."+account+".renewed")
}

func (s SignIns) read(account string) ([]byte, error) {
	if !name.MatchString(account) {
		return nil, errors.New("it has no file")
	}
	dir, err := os.Lstat(s.Dir)
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("its folder isn't private")
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, account), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("there is no such file")
	}
	defer f.Close()
	if i, err := f.Stat(); err != nil || !i.Mode().IsRegular() || i.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("it is no plain file, or others can read it too")
	}
	return io.ReadAll(io.LimitReader(f, 64<<10))
}

// codex takes what an attempt needs from Codex's auth.json, and nothing else. An empty refresh_token lets Codex work until the
// access token ends, and never renew it. Without that member it asks for a new sign-in (0.177.4).
func codex(raw []byte) (give []byte, ends time.Time, err error) {
	var in struct {
		Mode   string `json:"auth_mode"`
		Key    any    `json:"OPENAI_API_KEY"`
		Tokens struct {
			ID      string `json:"id_token"`
			Access  string `json:"access_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
		Last string `json:"last_refresh"`
	}
	if json.Unmarshal(raw, &in) != nil { // its error could quote the file
		return nil, ends, errors.New("it is no sign-in of Codex")
	}
	if in.Mode != "chatgpt" || in.Key != nil || in.Tokens.ID == "" || in.Tokens.Account == "" {
		return nil, ends, errors.New("it isn't a subscription's")
	}
	var claims struct {
		Exp *int64 `json:"exp"`
	}
	if m := jwt.FindStringSubmatch(in.Tokens.Access); m == nil {
		return nil, ends, errors.New("nothing says how long it lasts")
	} else if b, err := base64.RawURLEncoding.DecodeString(m[1]); err != nil || json.Unmarshal(b, &claims) != nil || claims.Exp == nil || *claims.Exp > 253402300799 { // the year 9999
		return nil, ends, errors.New("nothing says how long it lasts")
	}
	give, err = json.Marshal(map[string]any{"auth_mode": in.Mode, "OPENAI_API_KEY": nil, "last_refresh": in.Last,
		"tokens": map[string]string{"id_token": in.Tokens.ID, "access_token": in.Tokens.Access, "refresh_token": "", "account_id": in.Tokens.Account}})
	return give, time.Unix(*claims.Exp, 0), err
}
