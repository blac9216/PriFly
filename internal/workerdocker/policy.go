//go:build linux

package workerdocker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	grace  = 10 // seconds until the engine kills it. The engine waits as long before it ends itself, and has 10 if nobody chooses
)

var short = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

// Access is what an attempt gets of the Workers' engine.
type Access struct {
	Attempt string
	User    uint32
	Images  []string // the digests of those that PriFly loaded for it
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
	most := host.atMost("Memory", memory)
	made := object{
		"CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"}, "RestartPolicy": object{"Name": "no"},
		"Memory": most, "MemorySwap": most, "NanoCpus": host.atMost("NanoCpus", cpus), "PidsLimit": host.atMost("PidsLimit", pids), "ShmSize": host.atMost("ShmSize", shared),
		"LogConfig": object{"Type": "json-file", "Config": object{"max-size": "5m", "max-file": "2"}}, "IpcMode": "private", "CgroupnsMode": "private",
		"NetworkMode": network}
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
