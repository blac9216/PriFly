//go:build linux && engine

package arms

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/workspaces"
)

// engine asks the engine itself, which the controller can't: to make happen what an attempt can meet.
func engine(t *testing.T, method, path string, want ...int) string {
	t.Helper()
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", "/engine.sock")
	}}}
	q, _ := http.NewRequest(method, "http://engine/v1.44"+path, nil)
	a, err := c.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	b, _ := io.ReadAll(a.Body)
	if !slices.Contains(want, a.StatusCode) {
		t.Fatalf("%s %s: %d %s", method, path, a.StatusCode, b)
	}
	return string(b)
}

var panes, away = herdr.Remote{Socket: "/run/prifly-herdr/s", User: 10001}, herdr.Remote{Socket: "/none", User: 10001}

// stack is the controller, beside the services that tests/herdr/test-real.sh started.
func stack(t *testing.T) *rig {
	db := attempttest.Admitted(t, saved.Types())
	k := &saved.Keeper{Lane: db.Lane, Published: db.Published, Generation: 7, Actor: attempttest.ID("act", 1), Now: func() time.Time { return start }}
	return &rig{keeper: k, db: db, Arms: &Arms{Keeper: k, Launcher: launcher.Launcher{Socket: "/run/launcher/s", User: 10002}, Panes: panes,
		Users: saved.Users{First: 64100, Last: 64109}, Actor: k.Actor, Given: "/given", Folders: workspaces.Folders{Root: os.Getenv("PRIFLY_HOME")}, Settle: 10 * time.Second, Now: time.Now}}
}

func TestStackAttempts(t *testing.T) {
	r, n := stack(t), 2 // the last attempt
	service := func(name string) string { return "/containers/" + os.Getenv("STACK") + "-" + name + "-1/" }
	eventually := func(what string, is func() bool) {
		t.Helper()
		for range 150 {
			if is() {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("attempt %d: not within 30 seconds: %s. %q", n, what, r.Stopped())
	}
	until := func(want string) saved.Launch { // it is settled, and stays so
		t.Helper()
		eventually(want, func() bool { _ = r.Look(ctx); _, at := r.at(t, n); return at == want })
		_ = r.Look(ctx)
		return r.want(t, "once more", n, want)
	}
	launch := func(argv ...string) (string, error) {
		n++
		p := r.plan(t, n)
		p.Spec.Image, p.Spec.Argv = os.Getenv("IMAGE"), argv
		err := r.Launch(ctx, p)
		h, _ := r.at(t, n)
		if h.Container == "" {
			t.Fatal(err)
		}
		t.Cleanup(func() { engine(t, "DELETE", "/containers/"+h.Container+"?force=true", 204, 404) })
		return "/containers/" + h.Container, err
	}
	run := func() (string, saved.Launch) {
		t.Helper()
		at, err := launch("/standin", "tick")
		if err != nil {
			t.Fatal(err)
		}
		return at, until(running)
	}
	eventually("a first look", func() bool { return r.Look(ctx) == nil })

	// Neither service is there for a while. The attempt and its pane go on, and nothing more is saved.
	c, h := run()
	if out := engine(t, "GET", c+"/top?ps_args=-eo%20pid,uid,gid,args", 200); !strings.Contains(out, `"64100","64100","/standin tick"`) {
		t.Errorf("%q", out)
	}
	engine(t, "POST", service("launcher")+"stop?t=1", 204)
	if r.Look(ctx) == nil {
		t.Error("the launcher is away, and a look says nothing")
	}
	r.Panes = away
	engine(t, "POST", service("launcher")+"start", 204)
	until(running)
	r.Panes = panes
	eventually("both answer", func() bool { return r.Look(ctx) == nil })
	r.want(t, "both were away", n, running)
	if is, _, _, err := panes.Look(ctx, program(h.Pane)); err != nil || is.State != herdr.StateRunning {
		t.Errorf("%+v, %v", is, err)
	}
	// Each end: killed, removed, and never begun.
	engine(t, "POST", c+"/kill", 204)
	if h := until("ENDED DRAINING"); h.Exit.Code != 137 || h.Exit.Gone {
		t.Errorf("%+v", h.Exit)
	}
	c, _ = run()
	engine(t, "DELETE", c+"?force=true", 204)
	if h := until("ENDED DRAINING"); !h.Exit.Gone {
		t.Errorf("%+v", h.Exit)
	}
	if _, err := launch("/none"); err != nil {
		t.Error(err)
	}
	until("ENDED DRAINING")
	r.Panes = away
	if _, err := launch("/standin", "tick"); err == nil {
		t.Error("launched without its pane")
	}
	until(unknown)
	r.Panes = panes

	// Each way to lose a pane.
	_, h = run()
	if err := panes.Close(ctx, program(h.Pane)); err != nil {
		t.Error(err)
	}
	if h := until("PANE_LOST RUNNING"); h.PaneLost != "ENDED" { // its program ends with it
		t.Error(h.PaneLost)
	}
	run()
	c, err := launch("/standin", "tick")
	if err != nil {
		t.Error(err)
	}
	eventually("it runs, and nobody has looked", func() bool { return strings.Contains(engine(t, "GET", c+"/json", 200), `"Running":true`) })
	engine(t, "POST", service("herdr")+"restart?t=1", 204)
	eventually("it is back", func() bool { _, err := panes.List(ctx); return err == nil })
	if h := until("PANE_LOST RUNNING"); h.PaneLost != "ABSENT" || h.User != 64106 {
		t.Error(h.PaneLost, h.User)
	}
	if h := r.want(t, "another server", n-1, "PANE_LOST RUNNING"); h.PaneLost != "LOST" {
		t.Error(h.PaneLost)
	}
	if all, err := panes.List(ctx); err != nil || len(all) != 0 {
		t.Errorf("a new pane: %+v, %v", all, err)
	}

	// Two containers for one attempt.
	if r.Stopped() != "" {
		t.Error(r.Stopped())
	}
	made, err := r.Launcher.Create(ctx, launcher.Spec{Name: os.Getenv("STACK") + "-stray", Image: os.Getenv("IMAGE"), Argv: []string{"/standin"}, User: "64109:64109",
		Labels: map[string]string{launcher.AttemptLabel: r.attempt}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r.look(t)
	if err := r.Launch(ctx, r.plan(t, n+1)); err == nil || !strings.Contains(err.Error(), made.ID) {
		t.Error("a second container for an attempt doesn't stop a launch:", err)
	}
	engine(t, "DELETE", "/containers/"+made.ID, 204)
	if r.look(t); r.Stopped() != "" {
		t.Error(r.Stopped())
	}
	run()
}

// A cancelled Worker ignores the request to stop, and its detached child writes on. Both are gone before anything of
// theirs is given back, and a start that comes later runs nothing.
func TestStackRetire(t *testing.T) {
	r := stack(t)
	launch := func(n int, how string, through Panes) (string, error) {
		for r.Look(ctx) != nil {
			time.Sleep(200 * time.Millisecond)
		}
		p := r.plan(t, n)
		p.Spec.Image, p.Spec.Argv, r.Panes = os.Getenv("IMAGE"), []string{"/standin", how}, through
		err := r.Launch(ctx, p)
		r.Panes = panes
		h, _ := r.at(t, n)
		t.Cleanup(func() { engine(t, "DELETE", "/containers/"+h.Container+"?force=true", 204, 404) })
		return h.Container, err
	}
	c, err := launch(3, "write", panes)
	if err != nil {
		t.Fatal(err)
	}
	child := "/work/" + attempttest.ID("wi", 3) + "/tree/child"
	wrote := func() string {
		b, _ := os.ReadFile(child)
		return string(b)
	}
	for wrote() == "" {
		time.Sleep(100 * time.Millisecond)
	}
	r.look(t)
	r.cancel(t, 3)
	service := "/containers/" + os.Getenv("STACK") + "-launcher-1/"
	engine(t, "POST", service+"stop?t=1", 204)
	if r.Retire(ctx) == nil {
		t.Error("the launcher is away, and nothing is said")
	}
	r.want(t, "the launcher is away", 3, "SEEN_RUNNING DRAINING")
	engine(t, "POST", service+"start", 204)
	for _, err := r.Launcher.List(ctx); err != nil; _, err = r.Launcher.List(ctx) {
		time.Sleep(100 * time.Millisecond)
	}
	from := time.Now()
	r.retire(t)
	last, took := wrote(), time.Since(from)
	if time.Sleep(time.Second); wrote() != last || took < 10*time.Second || took > 40*time.Second {
		t.Errorf("after %v: it wrote %q, and then %q", took, last, wrote())
	}
	engine(t, "GET", "/containers/"+c+"/json", 404)
	r.want(t, "nothing is its own", 3, "RELEASED TERMINATED")
	if at, err := os.Stat(child); err != nil || at.Sys().(*syscall.Stat_t).Uid != 10003 {
		t.Errorf("between two attempts, the files are not PriFly's: %+v, %v", at, err)
	}
	// The start of attempt 25 is allowed, and comes after its end. Attempt 24 gets the user of both, and the first one's files.
	if c, err = launch(25, "tick", away); err == nil {
		t.Error("launched without its pane")
	}
	r.cancel(t, 25)
	r.retire(t)
	r.want(t, "nothing lasts", 25, "RELEASED TERMINATED")
	_, _ = panes.Start(ctx, attempttest.ID("att", 25), c) // no container is there to attach to
	time.Sleep(time.Second)
	if all, err := r.Launcher.List(ctx); err != nil || len(all) != 0 {
		t.Errorf("%+v, %v", all, err)
	}
	if _, err := launch(24, "write", panes); err != nil {
		t.Fatal(err)
	}
	if h, _ := r.at(t, 24); h.User != 64100 {
		t.Error(h.User)
	}
	for now := wrote(); now == "" || now == last; now = wrote() { // its standin opens the tree again, and writes the file
		time.Sleep(100 * time.Millisecond)
	}
}
