//go:build linux

package workerdocker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

// What one container may have at most.
const (
	memory = 2 << 30 // and no swap
	cpus   = 2_000_000_000
	pids   = 256
	shared = 64 << 20
	grace  = 10        // seconds until the engine kills it. The engine waits as long before it ends itself, and has 10 if nobody chooses
	tmpfs  = 256 << 20 // for one volume, or one temporary memory
)

// What a Worker calls its folders. Its own container has them there too.
const (
	treeAt  = "/work/tree"
	cacheAt = "/work/cache"
)

var short = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

// Access is what an attempt gets of the Workers' engine.
type Access struct {
	Attempt     string
	User        uint32
	Tree, Cache string   // its folders, as the engine sees them, or "" for none
	Images      []string // the digests of those that PriFly loaded for it
}

// Door is one attempt's way to the engine. Its names are its own: the engine has them with the attempt's ID in front.
type Door struct {
	Access
}

// refused is a setting that no Worker may have. Its text goes to the Worker.
type refused struct{ setting, why string }

func (r refused) Error() string {
	return "PriFly doesn't allow this in a Worker's Docker: " + r.setting + ": " + r.why
}

func (d *Door) prefix() string { return d.Attempt + "." }

// ask reads the settings of one request, and refuses each that nobody took.
type ask struct {
	at   string
	from object
	err  error
}

func asked(body []byte) (*ask, error) {
	a := &ask{}
	if err := json.Unmarshal(body, &a.from); err != nil {
		return nil, refused{"the request", "it is no JSON object"}
	}
	return a, once(json.NewDecoder(bytes.NewReader(body)), "")
}

// once refuses a name that stands twice in one object, since only the last one would be read. The JSON is known to be well formed.
func once(d *json.Decoder, at string) (err error) {
	t, _ := d.Token()
	open, _ := t.(json.Delim)
	for seen := map[any]bool{}; open != 0 && d.More() && err == nil; {
		in := at
		if open == '{' {
			name, _ := d.Token()
			if in += fmt.Sprint(name); seen[name] {
				return refused{in, "it is there twice"}
			}
			seen[name], in = true, in+"."
		}
		err = once(d, in)
	}
	if open != 0 && err == nil {
		_, err = d.Token()
	}
	return err
}

// in reads the settings below one, in the same way.
func (a *ask) in(key string) *ask { return &ask{at: a.at + key + ".", from: take[object](a, key)} }

// take returns a setting of this type, or nothing if it isn't there.
func take[T any](a *ask, key string) (v T) {
	raw := a.from[key]
	delete(a.from, key)
	if raw == nil {
		return v
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &v); err != nil {
		a.refuse(key, "it can't be read")
	}
	return v
}

// pass takes settings of this type that a Worker may choose freely.
func pass[T any](a *ask, out object, keys ...string) {
	for _, key := range keys {
		if a.from[key] != nil {
			out[key] = take[T](a, key)
		}
	}
}

func (a *ask) refuse(key, why string) { a.err = errors.Join(a.err, refused{a.at + key, why}) }

// any takes settings that change nothing here.
func (a *ask) any(keys ...string) {
	for _, k := range keys {
		delete(a.from, k)
	}
}

// only takes a setting that may say only what holds anyway, or nothing.
func (a *ask) only(key string, values ...any) {
	if v := take[any](a, key); !empty(v) && !slices.ContainsFunc(values, func(w any) bool { return fmt.Sprint(w) == fmt.Sprint(v) }) {
		a.refuse(key, "it can't be chosen")
	}
}

// rest refuses what is left, unless it says nothing.
func (a *ask) rest() error {
	for _, key := range slices.Sorted(maps.Keys(a.from)) {
		a.only(key)
	}
	return a.err
}

func empty(v any) bool {
	switch v := v.(type) {
	case []any:
		return !slices.ContainsFunc(v, func(v any) bool { return !empty(v) })
	case object:
		return len(v) == 0
	}
	return v == nil || v == "" || v == false || v == 0.0
}

func (a *ask) atMost(key string, limit int64) int64 {
	n := take[int64](a, key)
	if n < 0 || n > limit {
		a.refuse(key, fmt.Sprintf("at most %d", limit))
	}
	if n == 0 {
		return limit
	}
	return n
}

func (d *Door) labels(a *ask) map[string]string {
	out := map[string]string{}
	for k, v := range take[map[string]string](a, "Labels") {
		if strings.HasPrefix(k, "prifly") {
			a.refuse("Labels", "those of PriFly can't be chosen")
		}
		out[k] = v
	}
	out[label] = d.Attempt
	return out
}

// network is the engine's name for what a Worker calls a network. No name means that the container has none.
func (d *Door) network(a *ask, key, name string) string {
	switch {
	case name == "" || name == "default" || name == "none":
		return "none"
	case name == "host" || name == "bridge" || !short.MatchString(name): // also "container:…"
		a.refuse(key, fmt.Sprintf("%.80q is not a network of the attempt's own", name))
	}
	return d.prefix() + name
}

// mounts are whole folders of the attempt, volumes of its own, and temporary memory. A folder below one could be swapped
// for a link before the engine opens it.
func (d *Door) mounts(host *ask) []object {
	out := []object{}
	add := func(a *ask, key, kind, source, target string, readOnly bool) {
		if !path.IsAbs(target) || path.Clean(target) != target || target == "/" {
			a.refuse(key, fmt.Sprintf("%.80q is not a place in the container", target))
		}
		m := object{"Type": kind, "Target": target, "ReadOnly": readOnly}
		switch at := map[string]string{treeAt: d.Tree, cacheAt: d.Cache}[path.Clean(source)]; {
		case kind == "tmpfs" && source == "":
			m["TmpfsOptions"] = object{"SizeBytes": tmpfs}
		case kind == "volume" && short.MatchString(source):
			m["Source"], m["VolumeOptions"] = d.prefix()+source, object{"NoCopy": true, "Labels": object{label: d.Attempt}, "DriverConfig": object{"Name": "local", "Options": d.space()}}
		case kind == "bind" && at != "":
			m["Source"], m["BindOptions"] = at, object{"Propagation": "rprivate"}
		default:
			a.refuse(key, fmt.Sprintf("%.80q: only the whole of %s or %s, or a volume with a name", source, treeAt, cacheAt))
		}
		out = append(out, m)
	}
	for _, b := range take[[]string](host, "Binds") {
		source, rest, _ := strings.Cut(b, ":")
		target, options, _ := strings.Cut(rest, ":")
		if options != "" && options != "ro" && options != "rw" {
			host.refuse("Binds", fmt.Sprintf("the option %.40q", options))
		}
		kind := "volume"
		if path.IsAbs(source) {
			kind = "bind"
		}
		add(host, "Binds", kind, source, target, options == "ro")
	}
	for _, m := range take[[]object](host, "Mounts") {
		in := &ask{at: host.at + "Mounts.", from: m}
		add(in, "Source", take[string](in, "Type"), take[string](in, "Source"), take[string](in, "Target"), take[bool](in, "ReadOnly"))
		host.err = errors.Join(host.err, in.rest())
	}
	memories := take[map[string]string](host, "Tmpfs")
	for _, target := range slices.Sorted(maps.Keys(memories)) {
		if memories[target] != "" {
			host.refuse("Tmpfs", fmt.Sprintf("the options %.80q", memories[target]))
		}
		add(host, "Tmpfs", "tmpfs", "", target, false)
	}
	return out
}

// space is what a volume is: memory with a limit, that the attempt's user may write to. An ordinary volume belongs to
// root. What is in it is gone once no running container has it. The engine copies nothing of an image into it (NoCopy). With
// copying, the volume would get the owner that the place has in the image, and could lock out every container that has it.
func (d *Door) space() object {
	return object{"type": "tmpfs", "device": "tmpfs", "o": fmt.Sprintf("size=%d,mode=0700,uid=%d,gid=%[2]d", tmpfs, d.User)}
}

// place makes the request for a network or a volume. A network joins the attempt's own containers, and nothing else: it
// has no way out, and the engine's machine has no address in it.
func (d *Door) place(volume bool, body []byte) (name string, made []byte, err error) {
	a, err := asked(body)
	if err != nil {
		return "", nil, err
	}
	name = take[string](a, "Name")
	if !short.MatchString(name) || !volume && slices.Contains([]string{"none", "host", "bridge", "default"}, name) {
		a.refuse("Name", "it needs one of letters, digits, '_', '.' and '-', with at most 63 characters, that the engine doesn't use itself")
	}
	out := object{"Name": d.prefix() + name, "Labels": d.labels(a)}
	if volume {
		a.only("Driver", "local")
		out["Driver"], out["DriverOpts"] = "local", d.space()
	} else {
		a.only("Driver", "bridge")
		a.only("Scope", "local")
		a.only("EnableIPv4", true)
		a.any("CheckDuplicate", "Internal", "Attachable")
		ipam := a.in("IPAM")
		ipam.only("Driver", "default")
		a.err = errors.Join(a.err, ipam.rest())
		const mode = "com.docker.network.bridge.gateway_mode_"
		out["Driver"], out["Internal"], out["Options"] = "bridge", true, object{mode + "ipv4": "isolated", mode + "ipv6": "isolated"}
	}
	if err := a.rest(); err != nil {
		return "", nil, err
	}
	made, err = json.Marshal(out)
	return name, made, err
}

// create makes what is sent to the engine from what a Worker asked for. All that it doesn't name has the engine's own value.
func (d *Door) create(name string, body []byte) ([]byte, error) {
	a, err := asked(body)
	if err != nil {
		return nil, err
	}
	host, health, nets := a.in("HostConfig"), a.in("Healthcheck"), a.in("NetworkingConfig")
	restart, logs := host.in("RestartPolicy"), host.in("LogConfig")
	if !short.MatchString(name) {
		a.refuse("the name", "it needs one of letters, digits, '_', '.' and '-', with at most 63 characters")
	}
	image := take[string](a, "Image")
	if !slices.Contains(d.Images, image) {
		a.refuse("Image", fmt.Sprintf("%.120q is not the digest of an image that PriFly loaded for this attempt", image))
	}
	user := fmt.Sprintf("%d:%[1]d", d.User)
	if u := take[string](a, "User"); u != "" && u != user && u != fmt.Sprint(d.User) {
		a.refuse("User", "every container runs as the attempt's own user, "+user)
	}
	out := object{"Image": image, "User": user, "Labels": d.labels(a)}
	pass[[]string](a, out, "Cmd", "Entrypoint", "Env")
	pass[string](a, out, "WorkingDir", "Hostname", "StopSignal")
	pass[bool](a, out, "Tty", "OpenStdin", "StdinOnce", "AttachStdin", "AttachStdout", "AttachStderr")
	pass[uint32](a, out, "StopTimeout")
	if n, _ := out["StopTimeout"].(uint32); n > grace {
		a.refuse("StopTimeout", fmt.Sprintf("at most %d seconds", grace))
	}
	if len(health.from) > 0 {
		asks := object{}
		pass[[]string](health, asks, "Test")
		pass[int64](health, asks, "Interval", "Timeout", "StartPeriod", "StartInterval", "Retries")
		out["Healthcheck"] = asks
	}
	a.any("ExposedPorts") // it only documents
	if !empty(take[any](host, "PortBindings")) {
		host.refuse("PortBindings", "no port is opened outside the attempt's networks")
	}
	network, points := d.network(host, "NetworkMode", take[string](host, "NetworkMode")), object{}
	for name, p := range take[map[string]object](nets, "EndpointsConfig") {
		at := &ask{at: nets.at + "EndpointsConfig.", from: p}
		if d.network(at, name, name) != "none" { // else it has no other names either
			points[d.prefix()+name] = object{"Aliases": take[[]string](at, "Aliases")}
		}
		nets.err = errors.Join(nets.err, at.rest())
	}
	restart.only("Name", "no") // nothing starts a container again by itself
	logs.only("Type", "json-file")
	for _, o := range take[[]string](host, "SecurityOpt") {
		if o != "no-new-privileges" && o != "no-new-privileges:true" && o != "no-new-privileges=true" {
			host.refuse("SecurityOpt", "it can't be weakened")
		}
	}
	for _, key := range []string{"MaskedPaths", "ReadonlyPaths"} {
		if take[any](host, key) != nil { // an empty list says that nothing is hidden
			host.refuse(key, "it can't be chosen")
		}
	}
	host.any("ConsoleSize", "CapDrop") // every capability is dropped
	host.only("MemorySwap", host.from["Memory"])
	host.only("MemorySwappiness", -1)
	host.only("IpcMode", "private")
	host.only("CgroupnsMode", "private")
	host.only("Isolation", "default")
	mounts, most := d.mounts(host), host.atMost("Memory", memory)
	made := object{
		"CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"}, "RestartPolicy": object{"Name": "no"},
		"Memory": most, "MemorySwap": most, "NanoCpus": host.atMost("NanoCpus", cpus), "PidsLimit": host.atMost("PidsLimit", pids), "ShmSize": host.atMost("ShmSize", shared),
		"LogConfig": object{"Type": "json-file", "Config": object{"max-size": "5m", "max-file": "2"}}, "IpcMode": "private", "CgroupnsMode": "private",
		"Mounts": mounts, "NetworkMode": network}
	pass[bool](host, made, "ReadonlyRootfs", "Init", "AutoRemove")
	out["HostConfig"] = made
	if network != "none" {
		out["NetworkingConfig"] = object{"EndpointsConfig": points}
	} else if len(points) > 0 {
		a.refuse("NetworkingConfig", "it needs NetworkMode to name a network too")
	}
	if err := errors.Join(host.rest(), restart.rest(), logs.rest(), health.rest(), nets.rest(), a.rest()); err != nil {
		return nil, err
	}
	return json.Marshal(out)
}
