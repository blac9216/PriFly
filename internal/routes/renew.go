//go:build linux

package routes

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// due is how long before its end a sign-in is renewed. A renewal that fails has that long to work after all.
const due = 72 * time.Hour

// limit is how long Codex may take.
var limit = 2 * time.Minute

// ErrNotAsked is of a sign-in that is due, and that nobody asked to renew: an attempt runs on the account, or the program stops.
// So nobody knows whether anything is wrong.
var ErrNotAsked = errors.New("the renewal has to wait")

// Renewer renews the Codex sign-ins, so that the owner doesn't have to sign in again. Only it ever has what a sign-in is
// renewed with, and each account's is PriFly's alone: a sign-in that another Codex uses too would end for one of them.
type Renewer struct {
	SignIns
	Codex string // the pinned program's path
	Now   func() time.Time
	// Idle says that no attempt runs on the account. What was given to one may end when the sign-in is renewed.
	Idle func(ctx context.Context, account string) (bool, error)
	Env  []string // more of an environment, for tests
}

// Renew renews an account's sign-in if that is due and no attempt runs on the account, and says whether it did. While it does,
// no attempt gets the old one, so none starts. Call it for one account at a time. One of Claude Code can't be renewed.
func (r Renewer) Renew(ctx context.Context, account string) (did bool, err error) {
	if r.Accounts[account].Harness != "codex-cli" {
		return false, nil
	}
	raw, err := r.read(account)
	if err != nil {
		return false, fmt.Errorf("the sign-in of %s can't be read: %w", account, err)
	}
	_, ends, err := codex(raw)
	if err != nil {
		return false, err
	}
	// Codex saves the new sign-in in this folder before it answers. If PriFly ends in between, it is found here the next time.
	home := r.renewed(account)
	if did, err := r.adopt(account, raw); did || err != nil {
		return did, err
	}
	if err := os.RemoveAll(home); err != nil || ends.Sub(r.Now()) > due {
		return false, err
	}
	if err := errors.Join(os.Mkdir(home, 0o700), os.WriteFile(filepath.Join(home, "from"), sum(raw), 0o600), os.WriteFile(filepath.Join(home, "auth.json"), raw, 0o600),
		os.WriteFile(filepath.Join(home, "config.toml"), []byte("cli_auth_credentials_store = \"file\"\ncheck_for_update_on_startup = false\n"), 0o600)); err != nil {
		return false, errors.Join(err, os.RemoveAll(home))
	}
	idle, err := r.Idle(ctx, account) // asked now, when none can start any more
	if ctx.Err() != nil {
		idle, err = false, nil // PriFly stops, whatever the answer is
	}
	if err != nil || !idle {
		if err = errors.Join(err, os.RemoveAll(home)); err == nil {
			err = ErrNotAsked
		}
		return false, err
	}
	asked := r.ask(context.WithoutCancel(ctx), home)                       // whoever stops it here can lose the new sign-in, and the old one has ended
	if now, err := r.read(account); err != nil || !bytes.Equal(now, raw) { // the owner signed in anew meanwhile, and that one counts
		return false, errors.Join(err, os.RemoveAll(home))
	}
	if did, err = r.adopt(account, raw); !did && err == nil {
		err = fmt.Errorf("the sign-in of %s wasn't renewed, and ends at %s: %w", account, ends.UTC().Format(time.RFC3339), errors.Join(errors.New("Codex kept the old one"), asked, os.RemoveAll(home)))
	}
	return did, err
}

// sum stands for the sign-in that a renewal began with.
func sum(raw []byte) []byte { s := sha256.Sum256(raw); return s[:] }

// adopt takes what Codex made of the sign-in was. It follows that one, whenever it ends: the old one can't be renewed again.
// What was made of another one is older than the sign-in that the owner put there since.
func (r Renewer) adopt(account string, was []byte) (bool, error) {
	home := r.renewed(account)
	kept := filepath.Join(home, "auth.json")
	from, err := os.ReadFile(filepath.Join(home, "from"))
	raw, err2 := os.ReadFile(kept)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err2, os.ErrNotExist) || err == nil && !bytes.Equal(from, sum(was)) {
		return false, nil
	}
	if err := errors.Join(err, err2); err != nil {
		return false, err
	}
	if _, _, err := codex(raw); err != nil || !renews(raw, was) {
		return false, nil
	}
	f, err := os.OpenFile(kept, os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	dir, err := os.Open(r.Dir)
	if err != nil {
		return false, errors.Join(err, f.Close())
	}
	defer dir.Close()
	err = errors.Join(f.Chmod(0o600), f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(kept, filepath.Join(r.Dir, account))
	}
	return err == nil, errors.Join(err, dir.Sync(), os.RemoveAll(home))
}

// renews says that a sign-in is another one than was, and has what the next renewal needs. Codex may write the same one in other words.
func renews(raw, was []byte) bool {
	var is, old struct {
		Tokens struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
		} `json:"tokens"`
	}
	return errors.Join(json.Unmarshal(raw, &is), json.Unmarshal(was, &old)) == nil && is.Tokens.Refresh != "" && is != old
}

// ask has Codex renew the sign-in in home. No model is called, and no Worker takes part. What it says is never repeated.
func (r Renewer) ask(ctx context.Context, home string) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	run := exec.CommandContext(ctx, r.Codex, "app-server")
	run.Dir, run.WaitDelay, run.SysProcAttr = home, 5*time.Second, &syscall.SysProcAttr{Setpgid: true}
	run.Cancel = func() error { return syscall.Kill(-run.Process.Pid, syscall.SIGKILL) }
	run.Env = append([]string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=/usr/local/bin:/usr/bin:/bin"}, r.Env...)
	in, err := run.StdinPipe()
	if err != nil {
		return err
	}
	out, err := run.StdoutPipe()
	if err != nil {
		return err
	}
	if err := run.Start(); err != nil {
		return errors.New("Codex doesn't start")
	}
	defer context.AfterFunc(ctx, func() { _ = out.Close() })() // also if something that Codex began still holds it
	lines := bufio.NewReader(out)
	answered := false
	for id, ask := range []string{`{"id":0,"method":"initialize","params":{"clientInfo":{"name":"prifly","title":"PriFly","version":"1"}}}`,
		`{"method":"initialized"}` + "\n" + `{"id":1,"method":"account/read","params":{"refreshToken":true}}`} {
		answered = false
		if _, err := io.WriteString(in, ask+"\n"); err != nil {
			break
		}
		for !answered {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				break
			}
			var said struct {
				ID     *int
				Method string // Codex can ask something too, with an ID of its own
			}
			answered = json.Unmarshal(line, &said) == nil && said.ID != nil && *said.ID == id && said.Method == ""
		}
		if !answered {
			break
		}
	}
	_ = run.Cancel() // it has saved by now, or it won't
	_ = run.Wait()
	if !answered {
		return errors.New("Codex gave no answer")
	}
	return nil
}
