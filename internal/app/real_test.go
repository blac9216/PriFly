//go:build linux && engine

package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/arms"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/buildinfo"
	"github.com/blac9216/PriFly/internal/herdr"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/internal/workspaces"
)

// This runs as the controller, with both sockets. tests/herdr/test-real.sh built it and the services with one commit.
func TestStackBuilds(t *testing.T) {
	s := Services{launcher.Launcher{Socket: "/run/launcher/s", User: 10002}, herdr.Remote{Socket: "/run/prifly-herdr/s", User: 10001}, buildinfo.Current().Exact()}
	if why := s.Missing(ctx); s.Build == "" || len(why) != 0 {
		t.Errorf("the same build %q: %q", s.Build, why)
	}
	s.Build = strings.Replace(s.Build, "commit=", "commit=another", 1)
	if why := s.Missing(ctx); len(why) != 2 || strings.Count(strings.Join(why, ""), "and the controller") != 2 {
		t.Errorf("another build: %q", why)
	}
}

// This one also gets the folder for attempts, as the controller's container does.
func TestStackWorker(t *testing.T) {
	r := begin(t)
	real := func() {
		l, p := launcher.Launcher{Socket: "/run/launcher/s", User: 10002}, herdr.Remote{Socket: "/run/prifly-herdr/s", User: 10001}
		r.Launcher, r.Attempts.Panes, r.Build, r.Every = l, p, buildinfo.Current().Exact(), 100*time.Millisecond
		r.Arms = &arms.Arms{Keeper: r.Keeper, Launcher: l, Panes: p, Users: saved.Users{First: 64100, Last: 64109}, Actor: r.Keeper.Actor, Now: time.Now,
			Settle: 10 * time.Second, Given: "/given", Folders: workspaces.Folders{Root: os.Getenv("PRIFLY_HOME")}}
	}
	real()
	stop := r.run(t)
	defer func() { stop() }()
	launch := func(n int, argv ...string) {
		t.Helper()
		p := r.plan(t, n)
		p.Spec.Image, p.Spec.Argv = os.Getenv("IMAGE"), argv
		if err := r.Launch(ctx, p); err != nil {
			t.Fatal(n, err, r.log)
		}
	}
	at := func(n int) saved.Launch {
		h, _, err := r.Keeper.Launch(ctx, att(n))
		if err != nil {
			t.Error(err)
		}
		return h
	}
	launch(1, "/standin", "work")
	var body struct {
		Env                       []string
		Mounts, Given, Tree, Over string
		Identity                  attempts.Identity
	}
	var bound struct {
		attempts.Identity
		Attempt struct{ ID string } `json:"attempt"`
		Result  struct{ Digest string }
	}
	until(t, "the result is published", func() bool {
		time.Sleep(20 * time.Millisecond)
		return r.db.Published.Read(func(v *store.View) error {
			b, _, err := v.Binding(ctx, att(1))
			if err != nil || json.Unmarshal(b, &bound) != nil || bound.Result.Digest == "" {
				return context.Canceled
			}
			raw, err := v.Body(ctx, bound.Result.Digest)
			var m struct{ Body json.RawMessage }
			_ = json.Unmarshal(raw, &m)
			_ = json.Unmarshal(m.Body, &body)
			return err
		}) == nil
	})
	if len(r.got) != 1 || body.Tree != "<nil>" || !strings.Contains(body.Over, "read-only") || !strings.Contains(body.Given, "credentials") || strings.Contains(body.Given, "att_") {
		t.Errorf("%d messages, %+v", len(r.got), body)
	}
	if all := strings.Join(body.Env, " ") + body.Mounts; strings.Contains(strings.ToLower(all), "herdr") || strings.Contains(all, "engine") || strings.Contains(all, att(2)) {
		t.Error(all)
	}
	bound.Identity.Attempt = bound.Attempt.ID
	if body.Identity != bound.Identity || body.Identity != r.db.Who(t, 3) {
		t.Errorf("the file says %+v, and what is published %+v", body.Identity, bound.Identity)
	}
	// Another attempt's file, or its values alone, in the same place: what is sent with it is refused.
	launch(2, "/standin", "talk")
	heard := func() (n int) {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, m := range r.got {
			if m.Attempt == att(2) {
				n++
			}
		}
		return n
	}
	more := func(when string) {
		t.Helper()
		n := heard()
		until(t, "a message is accepted "+when, func() bool { return heard() > n })
	}
	refused := func(why string) {
		t.Helper()
		until(t, "refused for its "+why, func() bool { return r.logged("a message of " + att(2) + " is rejected: " + why) })
	}
	more("at first")
	if r.logged("rejected") {
		t.Error(r.log)
	}
	file := func(n int) string { return filepath.Join("/given", att(n), "credentials") }
	own, err := channel.ReadCredentials(file(2))
	others, err2 := channel.ReadCredentials(file(1))
	if err := errors.Join(err, err2, os.Chmod(file(2), 0o644)); err != nil {
		t.Fatal(err)
	}
	give := func(c channel.Credentials) {
		b, _ := json.Marshal(c)
		if err := os.WriteFile(file(2), b, 0); err != nil { // the same file, which is mounted
			t.Fatal(err)
		}
	}
	give(others)
	refused("secret")
	give(channel.Credentials{Secret: own.Secret, Identity: others.Identity})
	refused("attempt")
	give(own)
	more("with its own file again")
	// The controller is replaced while the attempts run. They go on, in the same containers and panes.
	before, talks := at(1), at(2)
	stop()
	r.start(t, 7)
	real()
	r.log = nil
	stop = r.run(t)
	if h := at(1); h.Step != "SEEN_RUNNING" || h.Container != before.Container {
		t.Errorf("%+v", h)
	}
	more("by the next controller")
	if err := r.Launch(ctx, r.plan(t, 1)); err == nil {
		t.Error("the attempt is launched again")
	}
	launch(3, "/none") // nothing of it ever runs
	until(t, "it has ended", func() bool { time.Sleep(20 * time.Millisecond); return at(3).Step == "RELEASED" })
	if s := r.Arms.Stopped(); s != "" || len(r.Missing(ctx)) != 0 || r.logged("rejected") {
		t.Error(s, r.Missing(ctx), r.log)
	}
	// Another generation takes over. The attempt still runs, and its next message is refused.
	stop()
	r.start(t, 8)
	real()
	r.log = nil
	n := heard()
	stop = r.run(t)
	refused("current_generation")
	if h := at(2); heard() != n || h.Step != "SEEN_RUNNING" || h.Container != talks.Container {
		t.Errorf("%d more messages, %+v", heard()-n, h)
	}
}
