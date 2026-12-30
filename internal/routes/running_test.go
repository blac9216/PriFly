package routes

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/store"
)

func TestNoAccountRunsMoreThanItMay(t *testing.T) {
	r := begin(t)
	r.change(tid("att", 1), "route", r.ref("claude"))
	r.is("claude") // it is over
	for _, state := range []string{"ADMITTED", "RUNNING", "DRAINING"} {
		r.change(tid("att", 1), "state", state)
		r.is("codex", "1 attempts run on claude-main")
	}
	r.change(tid("att", 2), "route", r.ref("codex"))
	r.change(tid("att", 2), "state", "RUNNING")
	r.is("codex", "1 attempts run on claude-main") // two may run on it
	r.change(tid("att", 1), "route", r.ref("codex"))
	r.is("claude", "2 attempts run on codex-main")
	r.change(tid("att", 1), "route", r.ref("claude"))
	codex := r.Table.Accounts["codex-main"]
	codex.Concurrent = 1
	r.Table.Accounts["codex-main"] = codex
	r.is("", "1 attempts run on codex-main", "1 attempts run on claude-main")
	r.change(tid("att", 1), "state", "TERMINATED")
	r.is("claude")
	r.change(tid("att", 1), "route", map[string]any{"kind": "route", "id": tid("rte", 9)}) // of an older table: whose account?
	r.change(tid("att", 1), "state", "RUNNING")
	r.change(tid("att", 2), "state", "TERMINATED")
	r.is("", "1 attempts run on codex-main", "1 attempts run on claude-main")
	r.change(tid("att", 1), "state", "TERMINATED")
	r.change(tid("att", 2), "state", "RUNNING")
	if err := r.Published.Read(func(v *store.View) error {
		one, err := r.Idle(ctx, v, "claude-main")
		other, more := r.Idle(ctx, v, "codex-main")
		if !one || other {
			t.Error("idle:", one, other)
		}
		return errors.Join(err, more)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWhetherWaitingIsEnough(t *testing.T) {
	r := begin(t)
	busy := func(what string, want bool) {
		t.Helper()
		if _, err := r.choose(start); errors.Is(err, candidate.ErrBusy) != want || !errors.Is(err, candidate.ErrNotYet) {
			t.Errorf("%s: %v", what, err)
		}
	}
	says := map[string]error{"claude-main": errors.New("sign in again"), "codex-main": errors.New("sign in again")}
	r.Lasts = func(account string, _ time.Time) error { return says[account] }
	busy("each needs a new sign-in", false)
	says["claude-main"] = fmt.Errorf("it is being renewed: %w", candidate.ErrBusy)
	busy("the first is renewed", true)
	r.change(tid("prj", 1), "allowed_routes", []any{r.ref("codex")})
	busy("the one that is renewed isn't allowed", false)
	r.change(tid("prj", 1), "allowed_routes", []any{r.ref("claude"), r.ref("codex")})
	says["claude-main"] = nil
	r.change(tid("att", 1), "route", r.ref("claude"))
	r.change(tid("att", 1), "state", "RUNNING")
	busy("one has no place, and the other no sign-in", true)
	r.change(tid("prj", 1), "allowed_routes", []any{})
	busy("no Route is allowed", false)
}
