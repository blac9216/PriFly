//go:build linux && engine

// Package launcher_test uses a real container engine. test-real.sh sets it up.
package launcher_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/replica"
)

var (
	ctx    = context.Background()
	socket = os.Getenv("ENGINE")
	prefix = "prifly-test-" + os.Getenv("RUN") + "-"
)

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", append([]string{"--host", "unix://" + socket}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func client(t *testing.T, engine string) *launcher.Client {
	c, err := launcher.New(engine, launcher.Sockets{Engine: socket, HerdR: "/nonexistent/herdr/s", Launcher: "/nonexistent/launcher/s"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func spec(t *testing.T, name string, argv ...string) launcher.Spec {
	work := t.TempDir()
	if err := os.Chmod(work, 0o777); err != nil {
		t.Fatal(err)
	}
	return launcher.Spec{Name: prefix + name, Labels: map[string]string{launcher.AttemptLabel: name}, Image: os.Getenv("IMAGE"),
		Argv: append([]string{"/standin"}, argv...), Env: []string{"HOME=/tmp"}, User: "65534:65534", Dir: "/",
		Mounts: []launcher.Mount{{Source: work, Target: "/work"}, {Source: t.TempDir(), Target: "/secret", ReadOnly: true}}}
}

func create(t *testing.T, name string, argv ...string) launcher.Container {
	t.Helper()
	made, err := client(t, socket).Create(ctx, spec(t, name, argv...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { docker(t, "rm", "--force", made.ID) })
	return made
}

func refused(t *testing.T, err error, status int) *launcher.Error {
	t.Helper()
	e, ok := err.(*launcher.Error)
	if !ok || e.Outcome != launcher.Refused || e.Status != status {
		t.Fatalf("want refused with status %d, got %v", status, err)
	}
	return e
}

func TestRealCreateAndList(t *testing.T) {
	c := client(t, socket)
	stopped, running, ended := create(t, "stopped"), create(t, "running", "stay"), create(t, "ended")
	foreign := docker(t, "create", "--name", prefix+"foreign", os.Getenv("IMAGE"), "/standin")
	t.Cleanup(func() { docker(t, "rm", foreign) })
	_, err := c.Create(ctx, spec(t, "stopped"))
	refused(t, err, http.StatusConflict)
	docker(t, "start", running.ID, ended.ID)
	docker(t, "wait", ended.ID)
	all, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]launcher.State{}
	for _, one := range all {
		states[one.ID] = one.State
	}
	if states[stopped.ID] != launcher.NeverStarted || states[running.ID] != launcher.Running || states[ended.ID] != launcher.Ended || states[foreign] != "" {
		t.Errorf("listed %v", states)
	}
}

// TestRealMisspelledSetting puts a proxy before the engine that misspells one setting. The engine ignores it.
func TestRealMisspelledSetting(t *testing.T) {
	front := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", front)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "engine"})
	proxy.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", socket) }}
	go http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(strings.Replace(string(body), "ReadonlyRootfs", "ReadonlyRootfz", 1)))
		proxy.ServeHTTP(w, r)
	}))
	defer listener.Close()
	_, err = client(t, front).Create(ctx, spec(t, "misspelled"))
	e := refused(t, err, 0)
	defer docker(t, "rm", e.ID)
	if e.Setting != "HostConfig.ReadonlyRootfs" || docker(t, "inspect", "--format", "{{.State.Status}}", e.ID) != "created" {
		t.Errorf("got %v", e)
	}
}

// run attaches to a new container, starts it, and returns all that it prints.
func run(t *testing.T, c *launcher.Client, name string, argv ...string) string {
	t.Helper()
	made := create(t, name, argv...)
	output, err := c.Attach(ctx, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(20*time.Second, func() { output.Close() }).Stop()
	if err := c.Start(ctx, made.ID); err != nil {
		t.Fatal(err)
	}
	all, err := io.ReadAll(output)
	if err != nil {
		t.Errorf("after %q: %v", all, err)
	}
	return strings.ReplaceAll(string(all), "\r", "")
}

func TestRealSettingsHold(t *testing.T) {
	want := "first line\n/x open /x: read-only file system\n/secret/x open /secret/x: read-only file system\n/work/x <nil>\n/tmp/x <nil>\ntmpfs /tmp tmpfs rw,nosuid,nodev,relatime,size=1048576k 0 0\nterminal 40 120 <nil>\nfrom /tmp: first line\n"
	got := strings.Replace(run(t, client(t, socket), "look", "look"), ",inode64", "", 1) // some kernels show it
	if got != want {
		t.Errorf("got %q", got)
	}
}

// TestRealNoWayToTheDoor asks the door that Litestream uses from a worker's container. One on every address does answer.
func TestRealNoWayToTheDoor(t *testing.T) {
	door, err := replica.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer door.Close()
	open, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	host := docker(t, "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}")
	_, port, _ := net.SplitHostPort(door.Addr().String())
	_, other, _ := net.SplitHostPort(open.Addr().String())
	want := "first line\n127.0.0.1:" + port + " false\n" + host + ":" + port + " false\n" + host + ":" + other + " true\n"
	if got := run(t, client(t, socket), "dial", "dial", "127.0.0.1:"+port, host+":"+port, host+":"+other); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestRealInputStaysOut types on the connection under the client. The second time, the request is changed on its way
// to ask for input, which shows that what is typed does arrive then.
func TestRealInputStaysOut(t *testing.T) {
	for query, want := range map[string]string{"stream=1": "first line\n", "stdin=1&stream=1": "first line\ntyped\nreceived typed\n"} {
		front := filepath.Join(t.TempDir(), "s")
		listener, err := net.Listen("unix", front)
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go func() {
			for {
				near, err := listener.Accept()
				if err != nil {
					return
				}
				go func() {
					defer near.Close()
					far, err := net.Dial("unix", socket)
					if err != nil {
						return
					}
					defer far.Close()
					buffer := make([]byte, 64<<10)
					n, _ := near.Read(buffer)
					io.WriteString(far, strings.Replace(string(buffer[:n]), "stream=1", query, 1))
					for {
						n, err := far.Read(buffer)
						if strings.Contains(string(buffer[:n]), "first line") {
							io.WriteString(far, "typed\n")
						}
						if near.Write(buffer[:n]); err != nil {
							return
						}
					}
				}()
			}
		}()
		if got := run(t, client(t, front), "read-"+query[:5], "read"); got != want {
			t.Errorf("%s: got %q", query, got)
		}
	}
}

func TestRealStart(t *testing.T) {
	c, made := client(t, socket), create(t, "started", "stay")
	refused(t, c.Start(ctx, made.Name), 0)
	if err := c.Start(ctx, made.ID); err != nil {
		t.Fatal(err)
	}
	refused(t, c.Start(ctx, made.ID), http.StatusNotModified) // it runs already
	gone := create(t, "gone")
	docker(t, "rm", gone.ID)
	refused(t, c.Start(ctx, gone.ID), http.StatusNotFound)
	missing := spec(t, "missing")
	missing.Argv = []string{"/missing"}
	none, err := c.Create(ctx, missing)
	if err != nil {
		t.Fatal(err)
	}
	defer docker(t, "rm", "--force", none.ID)
	if err := c.Start(ctx, none.ID); err != nil { // the init process did start
		t.Fatal(err)
	}
	docker(t, "wait", none.ID)
	if got, err := c.Inspect(ctx, none.ID); err != nil || got.State != launcher.Ended {
		t.Errorf("a program that does not exist: %+v, %v", got, err)
	}
}

// A launch saves the digest of what it asks for, and finds its container by it whatever that has done since.
func TestRealDigest(t *testing.T) {
	c, s := client(t, socket), spec(t, "digest", "stay")
	made, err := c.Create(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { docker(t, "rm", "--force", made.ID) })
	check := func(state launcher.State, code int64) {
		t.Helper()
		all, err := c.List(ctx)
		i := slices.IndexFunc(all, func(got launcher.Container) bool { return got.ID == made.ID })
		if err != nil || i < 0 || all[i].State != state || all[i].Code != code || all[i].Digest() != s.Made().Digest() {
			t.Errorf("%s: %v, differs in %q, %+v", state, err, all[max(i, 0)].Differs(s), all)
		}
	}
	check(launcher.NeverStarted, 0)
	if err := c.Start(ctx, made.ID); err != nil {
		t.Fatal(err)
	}
	check(launcher.Running, 0)
	docker(t, "kill", made.ID)
	docker(t, "wait", made.ID)
	check(launcher.Ended, 137)
	s.User = "65533:65533"
	if made.Digest() == s.Made().Digest() {
		t.Error("another user has the same digest")
	}
}
