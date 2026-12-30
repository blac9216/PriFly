//go:build linux && engine

package launcher_test

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/launcher"
)

// These tests use the launcher that test-real.sh started from the Compose file. They run as the controller's user. Every
// group has another number than its user, so that one taken for the other shows.

var (
	home    = os.Getenv("PRIFLY_HOME")
	service = launcher.Launcher{Socket: home + "/launcher/s", User: 10002}
	stack   = prefix + "launcher-1"
	herdr   = "10001:64201"
)

func attempt(t *testing.T, name, user string) launcher.Container {
	t.Helper()
	s := spec(t, name, "tick")
	s.User, s.Mounts = user, nil
	if err := os.Mkdir(home+"/given/"+name, 0o755); err != nil {
		t.Fatal(err)
	}
	made, err := service.Create(ctx, s, "i1", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { docker(t, "rm", "--force", made.ID) })
	return made
}

// pane runs the attach mode as this user, as HerdR would, and returns its output line by line. Something is typed in it
// all the time, and until looks for that.
func pane(t *testing.T, name, user, attempt, id string) (chan string, *exec.Cmd) {
	t.Helper()
	run := exec.Command("docker", "--host", "unix://"+socket, "run", "--rm", "--interactive", "--name", prefix+name, "--user", user, "--network", "none",
		"--volume", home+"/launcher:/run/launcher", "--entrypoint", "prifly-launcher", prefix+"herdr", "attach", "-socket=/run/launcher/s", "-launcher=10002", attempt, id)
	in, _ := run.StdinPipe()
	out, _ := run.StdoutPipe()
	run.Stderr = run.Stdout
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for err := error(nil); err == nil; time.Sleep(10 * time.Millisecond) {
			_, err = in.Write([]byte("typed\n"))
		}
	}()
	lines := make(chan string, 1<<16)
	go func() {
		for in := bufio.NewScanner(out); in.Scan(); {
			lines <- in.Text()
		}
		close(lines)
	}()
	t.Cleanup(func() { exec.Command("docker", "--host", "unix://"+socket, "rm", "--force", prefix+name).Run() })
	return lines, run
}

// until reads lines up to the first that has want in it. None may show that the attempt received what was typed.
func until(t *testing.T, lines chan string, want string) {
	t.Helper()
	all, late := "", time.After(30*time.Second)
	for {
		select {
		case line, more := <-lines:
			all += line + "\n"
			if strings.Contains(line, "typed") {
				t.Fatalf("the attempt received what was typed: %q", all)
			}
			if strings.Contains(line, want) {
				return
			}
			if !more {
				t.Fatalf("no %q in %q", want, all)
			}
		case <-late:
			t.Fatalf("no %q in time in %q", want, all)
		}
	}
}

func TestStackRefusesOthers(t *testing.T) {
	made := attempt(t, "refuses", "64100:64109")
	for user, want := range map[string]string{"64009:64201": "may ask nothing", "10003:64203": "may not ask"} {
		lines, run := pane(t, "other", user, "refuses", made.ID)
		until(t, lines, want)
		if run.Wait() == nil {
			t.Errorf("user %s: the attach mode succeeded", user)
		}
	}
	lines, _ := pane(t, "early", herdr, "refuses", made.ID)
	until(t, lines, "nothing was started now")
	if state := docker(t, "inspect", "--format", "{{.State.Status}}", made.ID); state != "created" {
		t.Errorf("without a permit it is %s", state)
	}
	docker(t, "rm", "--force", made.ID)
	until(t, lines, "is gone")
	// The program ends before it listens if one of its groups is in the range for attempts, or without its permits.
	for group, want := range map[string]string{"64105": "group 64105 is in the range", "64205": "the permits can't be read"} {
		out, err := exec.Command("docker", "--host", "unix://"+socket, "run", "--rm", "--user", "10002:64201", "--group-add", group, "--cap-add", "DAC_READ_SEARCH", "--network", "none", prefix+"launcher",
			"serve", "-socket=/none/s", "-engine=/e", "-host-engine=/e", "-host-herdr=/h", "-host-socket=/s", "-controller=10003", "-herdr=10001", "-first=64100", "-last=64109").CombinedOutput()
		if err == nil || !strings.Contains(string(out), want) {
			t.Errorf("with group %s: %v, %s", group, err, out)
		}
	}
}

func TestStackLauncherGoesAway(t *testing.T) {
	made := attempt(t, "away", "64100:64109")
	since := docker(t, "info", "--format", "{{.SystemTime}}")
	if err := service.Permit(ctx, "away", made.ID); err != nil {
		t.Fatal(err)
	}
	lines, _ := pane(t, "away-pane", herdr, "away", made.ID)
	until(t, lines, "the container was started")
	until(t, lines, "I am 64100 64109")
	until(t, lines, "tick 3")
	started, again := docker(t, "inspect", "--format", "{{.State.StartedAt}}", made.ID), docker(t, "inspect", "--format", "{{.State.StartedAt}}", prefix+"away-pane")

	// Killed: the supervisor starts it again.
	pid := docker(t, "inspect", "--format", "{{.State.Pid}}", stack)
	docker(t, "run", "--rm", "--pid", "host", "--network", "none", os.Getenv("IMAGE"), "/standin", "kill", pid)
	until(t, lines, "Output may be missing")
	until(t, lines, "tick")
	if docker(t, "inspect", "--format", "{{.RestartCount}}", stack) != "1" {
		t.Error("the supervisor did not start the launcher again")
	}
	// Stopped, and started a while later.
	docker(t, "stop", stack)
	until(t, lines, "Output may be missing")
	time.Sleep(3 * time.Second)
	docker(t, "start", stack)
	until(t, lines, "tick")
	if docker(t, "inspect", "--format", "{{.State.StartedAt}}", made.ID) != started || docker(t, "inspect", "--format", "{{.State.StartedAt}}", prefix+"away-pane") != again {
		t.Error("the attempt or its pane was started again")
	}
	// The attempt ends while the launcher is away.
	docker(t, "stop", stack)
	docker(t, "kill", made.ID)
	docker(t, "start", stack)
	until(t, lines, "has ended")
	events := docker(t, "events", "--since", since, "--until", docker(t, "info", "--format", "{{.SystemTime}}"), "--filter", "container="+made.ID, "--filter", "event=start")
	if strings.Count(events, "\n") != 0 || events == "" {
		t.Errorf("starts: %q", events)
	}
	lines, _ = pane(t, "late", herdr, "away", made.ID)
	until(t, lines, "has ended")
}

// The whole stack runs here, HerdR's service too.
func TestStackSettings(t *testing.T) {
	for name, settings := range map[string]string{"herdr": "[] false [no-new-privileges:true]", "launcher": "[CAP_CHOWN CAP_DAC_READ_SEARCH CAP_FOWNER] false [no-new-privileges:true] / false"} {
		got := docker(t, "inspect", "--format", "{{.State.Running}} {{.HostConfig.NetworkMode}} {{.HostConfig.ReadonlyRootfs}} {{.HostConfig.CapDrop}} {{.HostConfig.CapAdd}} {{.HostConfig.Privileged}} {{.HostConfig.SecurityOpt}}{{range .Mounts}}{{if eq .Source \"/\"}} / {{.RW}}{{end}}{{end}}", prefix+name+"-1")
		if want := "true none true [ALL] " + settings; got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	// The launcher refuses a mount that leads to HerdR's socket only if it was told where the engine keeps that volume.
	if at := docker(t, "volume", "inspect", "--format", "{{.Mountpoint}}", strings.TrimSuffix(prefix, "-")+"_herdr"); !strings.Contains(docker(t, "inspect", "--format", "{{.Args}}", stack), "-host-herdr="+at+"/s ") {
		t.Errorf("the launcher was not told of %s", at)
	}
	holders := ""
	for _, id := range strings.Fields(docker(t, "ps", "--all", "--quiet", "--filter", "label=com.docker.compose.project="+strings.TrimSuffix(prefix, "-"))) {
		for _, source := range strings.Fields(docker(t, "inspect", "--format", "{{range .Mounts}}{{.Source}} {{end}}", id)) {
			if source == socket || strings.HasPrefix(socket, strings.TrimSuffix(source, "/")+"/") {
				holders += docker(t, "inspect", "--format", "{{.Name}} {{.Config.User}}", id)
				break // the launcher has the host's / too
			}
		}
	}
	if want := "/" + stack + " " + "10002:" + os.Getenv("ENGINE_GROUP"); holders != want {
		t.Errorf("the engine's socket is open to %q", holders)
	}
}

func TestStackFolders(t *testing.T) {
	made := attempt(t, "folders", "64100:64109")
	got := docker(t, "inspect", "--format", "{{range .HostConfig.Mounts}}{{.Source}} {{.Target}} {{.ReadOnly}} {{end}}", made.ID)
	if got != home+"/given/folders /run/prifly/given true "+home+"/work/i1/tree /work/tree false "+home+"/work/i1/cache /work/cache false" {
		t.Errorf("the attempt got %s", got)
	}
	user := "64100:64109"
	refused := func(why, item, view string, mounts ...launcher.Mount) {
		t.Helper()
		s := spec(t, "folders", "tick")
		s.Name, s.User, s.Mounts = s.Name+"2", user, mounts
		_, err := service.Create(ctx, s, item, view)
		if e, ok := err.(*launcher.Error); !ok || e.Outcome != launcher.Refused || !strings.Contains(e.Error(), why) {
			t.Errorf("want %q, got %v", why, err)
		}
	}
	for _, path := range []string{"/run/containerd/containerd.sock", "/run/containerd", home + "/work/i1/tree"} {
		refused("can't name a path", "", "", launcher.Mount{Source: path, Target: "/work/tree"})
	}
	refused("can't name a folder", "../given", "")
	refused("is not for folders", "", "a2")
	for n, why := range []string{"is not in the range", "is not in the range", "is not in the range"} { // PriFly's own users
		user = strconv.Itoa(10001+n) + ":64109"
		refused(why, "", "")
	}
	user = "64100:64109"
	// The check is made for each request, not when the launcher starts.
	os.Chmod(home+"/given", 0o777)
	refused("others than its owner may write to "+home+"/given", "i1", "")
	os.Chmod(home+"/given", 0o755)
	// The capability is on the program's file, and reaches it although no-new-privileges is on.
	status, _ := os.ReadFile("/proc/" + docker(t, "inspect", "--format", "{{.State.Pid}}", stack) + "/status")
	if !strings.Contains(string(status), "CapEff:\t000000000000000d\n") || !strings.Contains(string(status), "NoNewPrivs:\t1\n") {
		t.Errorf("the launcher runs with %s", status)
	}
}
