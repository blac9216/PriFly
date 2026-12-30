//go:build linux

package launcher

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

var good = Spec{Name: "one", Labels: map[string]string{AttemptLabel: "a1"}, Image: "sha256:" + strings.Repeat("2b", 32),
	Argv: []string{"/worker", "a b"}, Env: []string{"HOME=/tmp/home"}, User: "1000:1000", Dir: "/work",
	Mounts: []Mount{{"/srv/work", "/work", false}, {"/srv/secret/", "/run/secret", true}}}

// body is the whole request that good leads to.
const body = `{"Entrypoint":["/worker","a b"],"Env":["HOME=/tmp/home"],"HostConfig":{"CapDrop":["ALL"],"CgroupnsMode":"private",` +
	`"ConsoleSize":[40,120],"Init":true,"IpcMode":"private","LogConfig":{"Config":{},"Type":"none"},"Memory":4294967296,"MemorySwap":4294967296,` +
	`"Mounts":[{"Source":"/srv/work","Target":"/work","Type":"bind"},{"ReadOnly":true,"Source":"/srv/secret","Target":"/run/secret","Type":"bind"}],` +
	`"NanoCpus":2000000000,"NetworkMode":"bridge","PidsLimit":256,"ReadonlyRootfs":true,"RestartPolicy":{"MaximumRetryCount":0,"Name":"no"},` +
	`"Runtime":"runc","SecurityOpt":["no-new-privileges"],"ShmSize":67108864,"Tmpfs":{"/tmp":"rw,exec,nosuid,nodev,size=1g,mode=1777"}},` +
	`"Hostname":"attempt","Image":"sha256:2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b","Labels":{"prifly.attempt":"a1"},` +
	`"OpenStdin":true,"StdinOnce":false,"Tty":true,"User":"1000:1000","WorkingDir":"/work"}`

// made is how Docker Engine 29.10.2 describes the container that body makes, with some of its unused settings.
func made() object {
	var config object
	must(0, json.Unmarshal([]byte(body), &config))
	host := config["HostConfig"].(object)
	delete(config, "HostConfig")
	maps.Copy(config, object{"Cmd": nil, "Volumes": nil, "AttachStdin": false, "Domainname": ""})
	maps.Copy(host, object{"Binds": nil, "PortBindings": object{}, "CapAdd": nil, "Privileged": false, "PidMode": "", "Devices": nil,
		"CpuShares": 0.0, "MaskedPaths": []any{"/proc/kcore"}, "ReadonlyPaths": []any{"/proc/sys"}})
	mount := func(source, target string, writable bool) object {
		return object{"Type": "bind", "Source": source, "Destination": target, "Mode": "", "RW": writable, "Propagation": "rprivate"}
	}
	return object{"Id": id, "Name": "/one", "Image": good.Image, "Config": config, "HostConfig": host,
		"Mounts":          []any{mount("/srv/secret", "/run/secret", false), mount("/srv/work", "/work", true)},
		"NetworkSettings": object{"Networks": object{"bridge": object{}}},
		"State":           object{"Running": false, "StartedAt": never, "FinishedAt": never, "ExitCode": 0}}
}

// creating answers a create with created, and an inspect with read.
func creating(created, read http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/create") {
			created(w, r)
		} else {
			read(w, r)
		}
	}
}

func status(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		io.WriteString(w, body)
	}
}

func describe(v object) http.HandlerFunc { return status(200, string(must(json.Marshal(v)))) }

var (
	created  = status(201, `{"Id":"`+id+`","Warnings":[]}`)
	requests = "POST /v1.52/containers/create?name=one\nGET /v1.52/containers/" + id + "/json\n"
)

func TestCreateSendsTheseBytesAndReadsThemBack(t *testing.T) {
	var sent, kind string
	e := fake(t, creating(func(w http.ResponseWriter, r *http.Request) {
		sent, kind = string(must(io.ReadAll(r.Body))), r.Header.Get("Content-Type")
		created(w, r)
	}, describe(made())))
	got, err := e.Create(context.Background(), good)
	if err != nil || got.ID != id || got.State != NeverStarted || e.sent() != requests || kind != "application/json" || sent != body {
		t.Errorf("got %+v, %v after\n%s%s", got, err, e.sent(), sent)
	}
}

func TestEveryDifferenceIsRefusedByName(t *testing.T) {
	others := func(v any) []any { // each a value of the same type, if there is one. In a list or map, one part differs.
		switch v := v.(type) {
		case bool:
			return []any{!v}
		case float64:
			return []any{v + 1}
		case string:
			return []any{v + "x"}
		case object:
			more := maps.Clone(v)
			more["x"] = "y"
			all := []any{more}
			for key := range v {
				less, changed := maps.Clone(v), maps.Clone(v)
				delete(less, key)
				changed[key] = "z"
				all = append(all, less, changed)
			}
			return all
		case []any:
			all := []any{append(slices.Clone(v), "x")}
			for i := range v {
				changed := slices.Clone(v)
				changed[i] = "z"
				all = append(all, changed, slices.Delete(slices.Clone(v), i, i+1))
			}
			return all
		}
		return []any{[]any{"x"}}
	}
	check := func(setting string, change func(object)) {
		t.Helper()
		described := made()
		change(described)
		e := fake(t, creating(created, describe(described)))
		_, err := e.Create(context.Background(), good)
		failed, ok := err.(*Error)
		if !ok || failed.Outcome != Refused || failed.Setting != setting || failed.ID != id || failed.Err.Error() != setting+" was not read back as asked for" || e.sent() != requests {
			t.Errorf("%s: got %v after\n%s", setting, err, e.sent())
		}
		// What only says what became of a container is not in its digest.
		if got := must(parse(must(json.Marshal(described)))); (got.Digest() == good.Made().Digest()) != (setting == "State") {
			t.Errorf("%s: the digest of %v", setting, described)
		}
	}
	for _, part := range []string{"Config", "HostConfig"} {
		for key, value := range made()[part].(object) {
			if key != "MaskedPaths" && key != "ReadonlyPaths" {
				for _, other := range others(value) {
					check(part+"."+key, func(d object) { d[part].(object)[key] = other })
				}
			}
			if !empty(value) {
				check(part+"."+key, func(d object) { delete(d[part].(object), key) })
			}
		}
		check(part+".New", func(d object) { d[part].(object)["New"] = true })
	}
	check("Name", func(d object) { d["Name"] = "/two" })
	check("Image", func(d object) { d["Image"] = good.Image + "0" })
	check("Mounts", func(d object) { d["Mounts"] = append(d["Mounts"].([]any), object{"Type": "volume"}) })
	check("Mounts", func(d object) { d["Mounts"] = append(d["Mounts"].([]any), d["Mounts"].([]any)[0]) })
	check("Mounts", func(d object) { d["Mounts"] = d["Mounts"].([]any)[1:] })
	for i, mount := range made()["Mounts"].([]any) {
		for _, other := range others(mount) {
			check("Mounts", func(d object) { d["Mounts"].([]any)[i] = other })
		}
	}
	check("Networks", func(d object) { d["NetworkSettings"] = object{"Networks": object{"bridge": object{}, "two": object{}}} })
	check("Networks", func(d object) { d["NetworkSettings"] = object{} })
	check("State", func(d object) { d["State"].(object)["Running"] = true })
	check("State", func(d object) { d["State"].(object)["StartedAt"] = "2026-12-27T10:00:00Z" })
}

func TestCreateRefusedBeforeAnyRequest(t *testing.T) {
	e := fake(t, creating(created, describe(made())))
	for _, c := range []struct {
		why    string
		change func(*Spec)
	}{
		{"not a container name", func(s *Spec) { s.Name = "" }},
		{"not a container name", func(s *Spec) { s.Name = "a/b" }},
		{"not a container name", func(s *Spec) { s.Name = id }},
		{"no label names the attempt", func(s *Spec) { s.Labels = map[string]string{"x": "y"} }},
		{"not an exact image ID", func(s *Spec) { s.Image = "worker:latest" }},
		{"not an exact image ID", func(s *Spec) { s.Image = good.Image[:70] }},
		{"not an exact image ID", func(s *Spec) { s.Image = good.Image + "0" }},
		{"not an exact image ID", func(s *Spec) { s.Image = "x@" + good.Image }},
		{"no program", func(s *Spec) { s.Argv = nil }},
		{"not valid UTF-8", func(s *Spec) { s.Argv = []string{"/worker", "\xff"} }},
		{"not valid UTF-8", func(s *Spec) { s.Env = []string{"A=\xff\xfe"} }},
		{"not valid UTF-8", func(s *Spec) { s.Labels = map[string]string{AttemptLabel: "\xff"} }},
		{"not valid UTF-8", func(s *Spec) { s.Mounts = []Mount{{"/srv\xff", "/work", true}} }},
		{"not absolute", func(s *Spec) { s.Mounts = []Mount{{"srv", "/work", true}} }},
	} {
		spec := good
		c.change(&spec)
		_, err := e.Create(context.Background(), spec)
		if failed, ok := err.(*Error); !ok || failed.Outcome != Refused || failed.Call != "create" || failed.ID != "" || !strings.Contains(err.Error(), c.why) || e.sent() != "" {
			t.Errorf("want %q, got %v after %q", c.why, err, e.sent())
		}
	}
	if err := (Spec{Name: id[:63], Labels: good.Labels, Image: good.Image, Argv: good.Argv}).check(); err != nil {
		t.Error(err)
	}
}

func TestCreateLosesAReply(t *testing.T) {
	cut := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) } // closes the connection
	late := func(http.ResponseWriter, *http.Request) { time.Sleep(1500 * time.Millisecond) }
	for i, c := range []struct {
		created, read http.HandlerFunc
		want          Outcome
		id            string
	}{
		{cut, nil, Unknown, ""},
		{late, nil, Unknown, ""},
		{status(200, `{"Id":"`+id+`"}`), nil, Unknown, ""},
		{status(201, `{"Id":"one"}`), nil, Unknown, ""},
		{status(201, `{"Id":"`+id), nil, Unknown, ""},
		{status(500, ""), nil, Unknown, ""},
		{status(409, "in use"), nil, Refused, ""},
		{created, cut, Unknown, id},
		{created, late, Unknown, id},
		{created, status(500, ""), Unknown, id},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			e := fake(t, creating(c.created, c.read))
			_, err := e.Create(context.Background(), good)
			want := requests
			if c.id == "" {
				want = strings.SplitAfter(requests, "\n")[0]
			}
			if failed, ok := err.(*Error); !ok || failed.Outcome != c.want || failed.ID != c.id || e.sent() != want {
				t.Errorf("got %v after\n%s", err, e.sent())
			}
		})
	}
}
