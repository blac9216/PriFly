//go:build linux

package launcher

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// AttemptLabel is on every container that this package makes. Its value names the attempt.
const AttemptLabel = "prifly.attempt"

// Spec is what the caller chooses about a container. All else is fixed. A variable or label that comes with the
// image must be named here too: Create refuses whatever was not asked for.
type Spec struct {
	Name   string            // for finding it, with Labels
	Labels map[string]string // with an AttemptLabel
	Image  string            // its exact ID, "sha256:" and 64 digits
	Argv   []string          // replaces the image's entrypoint and command
	Env    []string          // NAME=value. HOME must be in /tmp. Only that and /dev/shm can be written to.
	User   string
	Dir    string // the working directory
	Pilot  bool   // no network, and a smaller share of the host. Only for Pilot's own user
	Mounts []Mount
}

// Mount is one folder or file of the host, by the path that the engine sees.
type Mount struct {
	Source, Target string
	ReadOnly       bool
}

var (
	exactImage = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	shortName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`) // a longer one can look like an ID
)

func (s Spec) check() error {
	switch {
	case !shortName.MatchString(s.Name):
		return fmt.Errorf("%q is not a container name of at most 63 characters", s.Name)
	case s.Labels[AttemptLabel] == "":
		return errors.New("no label names the attempt")
	case !exactImage.MatchString(s.Image):
		return fmt.Errorf("%q is not an exact image ID", s.Image)
	case len(s.Argv) == 0:
		return errors.New("no program is named")
	case !utf8.ValidString(fmt.Sprint(s)): // JSON would change it, also in what is compared
		return errors.New("a value is not valid UTF-8")
	}
	return nil
}

// guard refuses a mount of a control socket, or of a folder that holds one. It is a first guard, not the proof: in a
// container, this process does not see all the host's links, and other mounts and hard links can lead to a socket too.
// So can a path that changes later. The engine follows it when the container starts, and reading back does not show it.
func (c *Client) guard(mounts []Mount) error {
	for _, mount := range mounts {
		if !filepath.IsAbs(mount.Source) {
			return fmt.Errorf("the mounted path %q is not absolute", mount.Source)
		}
		source := filepath.Clean(mount.Source) // as it is sent
		for _, socket := range []string{c.seen.Engine, c.seen.HerdR, c.seen.Launcher} {
			real, err := follow(source)
			followed, err2 := follow(socket)
			if err := cmp.Or(err, err2); err != nil {
				return err
			}
			for _, s := range []string{filepath.Clean(socket), followed} {
				if holds(source, s) || holds(real, s) {
					return fmt.Errorf("mounting %q would give the attempt the socket %q", mount.Source, socket)
				}
			}
		}
	}
	return nil
}

func holds(path, socket string) bool {
	return path == socket || strings.HasPrefix(socket, strings.TrimSuffix(path, "/")+"/")
}

// follow follows the links in the part of path that exists here. It fails if one can't be followed to its end here.
func follow(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		return real, nil
	}
	if _, missing := os.Lstat(path); !errors.Is(missing, os.ErrNotExist) {
		return "", fmt.Errorf("where %q leads is not known: %w", path, err)
	}
	real, err = follow(filepath.Dir(path))
	return filepath.Join(real, filepath.Base(path)), err
}

type object = map[string]any

// settings returns the engine's Config and HostConfig: what is sent, and what must be read back.
func (s Spec) settings() (config, host object) {
	mounts := []object{}
	for _, m := range s.Mounts {
		mount := object{"Type": "bind", "Source": filepath.Clean(m.Source), "Target": m.Target}
		if m.ReadOnly {
			mount["ReadOnly"] = true
		}
		mounts = append(mounts, mount)
	}
	config = object{
		"Image": s.Image, "Entrypoint": s.Argv, "Env": s.Env, "User": s.User, "WorkingDir": s.Dir, "Labels": s.Labels,
		"Hostname": "attempt", // else it is a part of the ID
		// A harness needs a terminal. Its input stays open for a later intervention, also after someone detaches.
		"Tty": true, "OpenStdin": true, "StdinOnce": false,
	}
	network, processors, memory := "bridge", 2_000_000_000, 4<<30 // P9a's for an attempt
	if s.Pilot {
		// P9a gives no number for Pilot. This is half of an attempt's, so that Pilot can't use up what PriFly itself runs on.
		network, processors, memory = "none", processors/2, memory/2
	}
	host = object{
		"RestartPolicy": object{"Name": "no", "MaximumRetryCount": 0},
		"CapDrop":       []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"}, "ReadonlyRootfs": true,
		"NanoCpus": processors, "Memory": memory, "PidsLimit": 256,
		"MemorySwap":  memory, // memory and swap together, so no swap
		"NetworkMode": network, "IpcMode": "private", "CgroupnsMode": "private", "Runtime": "runc",
		"Tmpfs":       object{"/tmp": "rw,exec,nosuid,nodev,size=1g,mode=1777"}, // exec, else the engine adds noexec
		"ConsoleSize": []int{40, 120}, "ShmSize": 64 << 20,
		"Init":      true,                                       // else ended processes stay, and count toward PidsLimit
		"LogConfig": object{"Type": "none", "Config": object{}}, // else the engine keeps all output, without a bound
		"Mounts":    mounts,
	}
	return config, host
}

// Create makes a container that is not started, and proves every setting by reading it back. If its error has an
// ID, that container was made, whatever the outcome says, and this call did not start it.
func (c *Client) Create(ctx context.Context, spec Spec) (Container, error) {
	fail := func(o Outcome, status int, err error) (Container, error) {
		return Container{}, &Error{Call: "create", Outcome: o, Status: status, Err: err}
	}
	if err := cmp.Or(spec.check(), c.guard(spec.Mounts)); err != nil {
		return fail(Refused, 0, err)
	}
	config, host := spec.settings()
	config["HostConfig"] = host
	body, _ := json.Marshal(config) // strings, numbers and bools cannot fail
	data, _, failed := c.send(ctx, "create", "POST", "/containers/create?name="+url.QueryEscape(spec.Name), body, http.StatusCreated)
	if failed != nil {
		return Container{}, failed
	}
	var created struct{ ID string }
	if err := json.Unmarshal(data, &created); err != nil || !exactID.MatchString(created.ID) {
		return fail(Unknown, http.StatusCreated, errors.New("the reply names no container"))
	}
	got, err := c.Inspect(ctx, created.ID)
	if err != nil {
		return Container{}, err
	}
	setting := got.Differs(spec)
	if setting == "" && got.State != NeverStarted {
		setting = "State"
	}
	if setting != "" {
		return Container{}, &Error{Call: "create", Outcome: Refused, ID: got.ID, Setting: setting,
			Err: fmt.Errorf("%s was not read back as asked for", setting)} // no value: it may be private
	}
	return got, nil
}

// Differs names the first setting that is not as spec and the fixed settings ask, or returns "".
// A setting that they do not mention must be empty, so one that the engine or the image adds is found too.
func (c Container) Differs(spec Spec) string {
	want, got := spec.Made().form(), c.form()
	both := maps.Clone(want)
	maps.Copy(both, got)
	for _, key := range slices.Sorted(maps.Keys(both)) {
		if !reflect.DeepEqual(want[key], got[key]) {
			return key
		}
	}
	return ""
}

// Digest is one value for all that Differs compares: a container has the digest of spec.Made() only if it does not differ.
func (c Container) Digest() string {
	data, _ := json.Marshal(c.form()) // it came from JSON, and its keys are sorted
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Made is the container that spec asks for, as the engine describes it before it has an ID.
func (s Spec) Made() Container {
	config, host := s.settings()
	hidden := []string{"/proc/kcore"} // the engine has lists of its own of what it hides in /proc and /sys
	host["MaskedPaths"], host["ReadonlyPaths"] = hidden, hidden
	mounts := []object{} // what the engine makes of each one, in any order. A volume of the image appears only here.
	for _, m := range s.Mounts {
		mounts = append(mounts, object{"Type": "bind", "Source": filepath.Clean(m.Source), "Destination": m.Target,
			"RW": !m.ReadOnly, "Mode": "", "Propagation": "rprivate"})
	}
	return Container{Name: s.Name, Image: s.Image, Config: plain(config), HostConfig: plain(host), Mounts: mounts, Networks: []string{host["NetworkMode"].(string)}, State: NeverStarted}
}

// form gives the settings names of their own and leaves out what is empty.
func (c Container) form() object {
	host := maps.Clone(c.HostConfig)
	for _, key := range []string{"MaskedPaths", "ReadonlyPaths"} {
		host[key] = !empty(host[key]) // whatever the engine's lists hold, there must be one
	}
	mounts := slices.SortedFunc(slices.Values(c.Mounts), func(a, b object) int {
		return strings.Compare(fmt.Sprint(a["Destination"]), fmt.Sprint(b["Destination"]))
	})
	out := object{}
	for prefix, part := range map[string]object{"": {"Name": c.Name, "Image": c.Image, "Mounts": mounts, "Networks": c.Networks}, "Config.": c.Config, "HostConfig.": host} {
		for key, value := range plain(part) {
			if !empty(value) {
				out[prefix+key] = value
			}
		}
	}
	return out
}

// plain gives v the types that JSON has, so that what was sent can be compared with what was read.
func plain(v object) object {
	data, _ := json.Marshal(v)
	var out object
	json.Unmarshal(data, &out)
	return out
}

func empty(v any) bool {
	switch v := v.(type) {
	case []any:
		return len(v) == 0
	case object:
		return len(v) == 0
	}
	return v == nil || v == "" || v == false || v == 0.0
}
