//go:build linux

package workerdocker

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

var img = "sha256:" + strings.Repeat("a", 64)

// limited is a door that nobody serves.
func limited() *Door {
	return &Door{Access: Access{Attempt: att(1), User: 20001, Tree: "/home/work/i1/tree", Cache: "/home/work/i1/cache", Images: []string{img}}}
}

// What PriFly allows is all that the engine is asked for, whatever else the request says.
func TestWhatIsMadeIsLimited(t *testing.T) {
	d := limited()
	body, _ := json.Marshal(object{"Image": img, "Cmd": []string{"x"}, "Entrypoint": []string{"y"}, "Env": []string{"A=b"}, "WorkingDir": "/w", "Hostname": "h", "User": "20001", "Labels": object{"a": "b"},
		"StopSignal": "INT", "StopTimeout": grace, "Tty": true, "OpenStdin": true, "StdinOnce": true, "AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Healthcheck": object{"Test": []string{"CMD", "z"}, "Retries": 2, "Interval": 7}, "ExposedPorts": object{"80/tcp": object{}},
		"NetworkingConfig": object{"EndpointsConfig": object{"n": object{"Aliases": []string{"w"}}, "m": nil}},
		"HostConfig":       object{"NetworkMode": "n", "Binds": []string{"/work/tree:/src:ro", "v:/data"}, "Memory": 1 << 20, "MemorySwap": 1 << 20, "PidsLimit": pids, "Init": true, "ReadonlyRootfs": true, "AutoRemove": true, "RestartPolicy": object{"Name": "no"}, "SecurityOpt": []string{"no-new-privileges:true"}, "CapDrop": []string{"KILL"}, "MemorySwappiness": -1}})
	b, err := d.create("web", body)
	must(t, err)
	want := fmt.Sprintf(`{"AttachStderr":true,"AttachStdin":true,"AttachStdout":true,"Cmd":["x"],"Entrypoint":["y"],"Env":["A=b"],"Healthcheck":{"Interval":7,"Retries":2,"Test":["CMD","z"]},"HostConfig":{"AutoRemove":true,"CapDrop":["ALL"],"CgroupnsMode":"private","Init":true,"IpcMode":"private","LogConfig":{"Config":{"max-file":"2","max-size":"5m"},"Type":"json-file"},"Memory":1048576,"MemorySwap":1048576,"Mounts":[{"BindOptions":{"Propagation":"rprivate"},"ReadOnly":true,"Source":"/home/work/i1/tree","Target":"/src","Type":"bind"},{"ReadOnly":false,"Source":"%[1]s.v","Target":"/data","Type":"volume","VolumeOptions":{"DriverConfig":{"Name":"local","Options":{"device":"tmpfs","o":"size=268435456,mode=0700,uid=20001,gid=20001","type":"tmpfs"}},"Labels":{"prifly.attempt":%[1]q},"NoCopy":true}}],"NanoCpus":2000000000,"NetworkMode":"%[1]s.n","PidsLimit":256,"ReadonlyRootfs":true,"RestartPolicy":{"Name":"no"},"SecurityOpt":["no-new-privileges"],"ShmSize":67108864},"Hostname":"h","Image":%[2]q,"Labels":{"a":"b","prifly.attempt":%[1]q},"NetworkingConfig":{"EndpointsConfig":{"%[1]s.m":{"Aliases":null},"%[1]s.n":{"Aliases":["w"]}}},"OpenStdin":true,"StdinOnce":true,"StopSignal":"INT","StopTimeout":10,"Tty":true,"User":"20001:20001","WorkingDir":"/w"}`, d.Attempt, img)
	if string(b) != want {
		t.Errorf("asked for\n%s\nwant\n%s", b, want)
	}
	b, err = d.create("web", []byte(`{"Image": "`+img+`", "HostConfig": {"NetworkMode": "default", "RestartPolicy": {"Name": "no", "MaximumRetryCount": 0}, "LogConfig": {"Type": "json-file", "Config": null}, "Mounts": [{"Type": "bind", "Source": "/work/cache/", "Target": "/c", "ReadOnly": true}, {"Type": "bind", "Source": "/work/tree", "Target": "/w"}], "Tmpfs": {"/t": ""}}, "NetworkingConfig": {"EndpointsConfig": {"default": {"Aliases": null}}}}`))
	if text := string(b); err != nil || !strings.Contains(text, `"Memory":2147483648,"MemorySwap":2147483648,`) || !strings.Contains(text, `"NetworkMode":"none"`) || strings.Contains(text, "default") || strings.Contains(text, "Healthcheck") ||
		!strings.Contains(text, `"ReadOnly":true,"Source":"/home/work/i1/cache","Target":"/c"`) || !strings.Contains(text, `"ReadOnly":false,"Source":"/home/work/i1/tree","Target":"/w"`) || !strings.Contains(text, `"Target":"/t","TmpfsOptions":{"SizeBytes":268435456}`) {
		t.Error(text, err)
	}
	for volume, want := range map[bool]string{true: `{"Driver":"local","DriverOpts":{"device":"tmpfs","o":"size=268435456,mode=0700,uid=20001,gid=20001","type":"tmpfs"},"Labels":{"a":"b","prifly.attempt":"%s"},"Name":"%[1]s.n"}`,
		false: `{"Driver":"bridge","Internal":true,"Labels":{"a":"b","prifly.attempt":"%s"},"Name":"%[1]s.n","Options":{"com.docker.network.bridge.gateway_mode_ipv4":"isolated","com.docker.network.bridge.gateway_mode_ipv6":"isolated"}}`} {
		if name, b, err := d.place(volume, []byte(`{"Name": "n", "Labels": {"a": "b"}}`)); err != nil || name != "n" || string(b) != fmt.Sprintf(want, d.Attempt) {
			t.Errorf("%s %s %v", name, b, err)
		}
	}
}

// The requests are what the client 29.10.2 and Compose 5.8.1 sent. Each means the same as the short one beside it, so nothing that it says is lost.
func TestWhatTheRealClientsAsk(t *testing.T) {
	b, err := os.ReadFile("testdata/asked.json")
	must(t, err)
	var all []struct {
		By          string
		Asked, Says json.RawMessage
	}
	must(t, json.Unmarshal(b, &all))
	for _, c := range all {
		make := func(body []byte) ([]byte, error) { return limited().create("web", body) }
		if volume := strings.HasSuffix(c.By, "volume"); volume || strings.HasSuffix(c.By, "network") {
			make = func(body []byte) (made []byte, err error) {
				_, made, err = limited().place(volume, body)
				return made, err
			}
		}
		got, err := make(c.Asked)
		want, err2 := make(c.Says)
		if err != nil || err2 != nil || string(got) != string(want) {
			t.Errorf("%s: %v %v\n%s\nwant\n%s", c.By, err, err2, got, want)
		}
	}
}

func TestWhatIsRefused(t *testing.T) {
	d := limited()
	host := func(key string, v any) object { return object{"Image": img, "HostConfig": object{key: v}} }
	bind := func(s string) object { return host("Binds", []string{s}) }
	mount := func(kind, source, key string, v any) object {
		return host("Mounts", []object{{"Type": kind, "Source": source, "Target": "/a", key: v}})
	}
	net := func(mode, name string, v any) object {
		return object{"Image": img, "HostConfig": object{"NetworkMode": mode}, "NetworkingConfig": object{"EndpointsConfig": object{name: v}}}
	}
	for setting, bodies := range map[string][]object{
		"Image": {{"Image": "alpine"}, {"Image": "sha256:" + strings.Repeat("b", 64)}, {}}, "User": {{"Image": img, "User": "0"}, {"Image": img, "User": "20001:0"}}, "Labels": {{"Image": img, "Labels": object{label: att(2)}}},
		"Secret": {{"Image": img, "Secret": true}}, "image": {{"image": "alpine"}}, "Env": {{"Image": img, "Env": "A=b"}}, "Volumes": {{"Image": img, "Volumes": object{"/a": object{}}}},
		"Healthcheck": {{"Image": img, "Healthcheck": "x"}}, "Healthcheck.test": {{"Image": img, "Healthcheck": object{"test": []string{"x"}}}}, "StopTimeout": {{"Image": img, "StopTimeout": -1}, {"Image": img, "StopTimeout": grace + 1}}, "HostConfig": {{"Image": img, "HostConfig": "x"}},
		"HostConfig.Privileged": {host("Privileged", true)}, "HostConfig.Devices": {host("Devices", []object{{"PathOnHost": "/dev/sda"}})}, "HostConfig.DeviceCgroupRules": {host("DeviceCgroupRules", []string{"a *:* rwm"})},
		"HostConfig.DeviceRequests": {host("DeviceRequests", []object{{"Count": -1}})}, "HostConfig.CapAdd": {host("CapAdd", []string{"SYS_ADMIN"})}, "HostConfig.GroupAdd": {host("GroupAdd", []string{"0"})},
		"HostConfig.NetworkMode": {host("NetworkMode", "host"), host("NetworkMode", "bridge"), host("NetworkMode", "container:web")}, "HostConfig.PidMode": {host("PidMode", "host"), host("PidMode", "container:web")},
		"HostConfig.IpcMode": {host("IpcMode", "host"), host("IpcMode", "shareable")}, "HostConfig.UsernsMode": {host("UsernsMode", "host")}, "HostConfig.UTSMode": {host("UTSMode", "host")}, "HostConfig.CgroupnsMode": {host("CgroupnsMode", "host")},
		"HostConfig.CgroupParent": {host("CgroupParent", "/")}, "HostConfig.Runtime": {host("Runtime", "x")}, "HostConfig.VolumesFrom": {host("VolumesFrom", []string{"web"})}, "HostConfig.Sysctls": {host("Sysctls", object{"a": "b"})},
		"HostConfig.Binds":              {bind("/var/run/docker.sock:/s"), bind("/:/host"), bind("/work/tree/a:/a"), bind("/work/tree/../../etc:/a"), bind("/work/tree:/a:shared"), bind("/data"), bind(":/a"), bind("../x:/a"), bind("v:/a/../b"), bind("v:/"), bind("v:a")},
		"HostConfig.Mounts.Source":      {mount("bind", "/etc", "", nil), mount("volume", "../x", "", nil), mount("volume", "", "", nil), mount("volume", "/work/tree", "", nil), mount("npipe", "v", "", nil), mount("image", "v", "", nil), mount("tmpfs", "/work/tree", "", nil)},
		"HostConfig.Mounts.BindOptions": {mount("bind", "/work/tree", "BindOptions", object{"Propagation": "shared"})}, "HostConfig.Mounts.VolumeOptions": {mount("volume", "v", "VolumeOptions", object{"DriverConfig": object{"Options": object{"device": "/etc"}}})},
		"HostConfig.Mounts.TmpfsOptions": {mount("tmpfs", "", "TmpfsOptions", object{"SizeBytes": 1 << 40})}, "HostConfig.Tmpfs": {host("Tmpfs", object{"/t": "size=9g"}), host("Tmpfs", object{"/": ""})}, "HostConfig.Isolation": {host("Isolation", "x")},
		"HostConfig.Memory": {host("Memory", memory+1), host("Memory", -1), host("Memory", "1")}, "HostConfig.PidsLimit": {host("PidsLimit", pids+1), host("PidsLimit", -1)}, "HostConfig.NanoCpus": {host("NanoCpus", cpus+1)}, "HostConfig.ShmSize": {host("ShmSize", shared+1)},
		"HostConfig.MemorySwap": {host("MemorySwap", -1)}, "HostConfig.MemorySwappiness": {host("MemorySwappiness", 60)}, "HostConfig.OomKillDisable": {host("OomKillDisable", true)}, "HostConfig.Ulimits": {host("Ulimits", []object{{"Name": "core"}})},
		"HostConfig.RestartPolicy.Name": {host("RestartPolicy", object{"Name": "always"}), host("RestartPolicy", object{"Name": "on-failure"}), host("RestartPolicy", object{"Name": "unless-stopped"})},
		"HostConfig.RestartPolicy.name": {host("RestartPolicy", object{"name": "always"})}, "HostConfig.RestartPolicy.MaximumRetryCount": {host("RestartPolicy", object{"Name": "no", "MaximumRetryCount": 7})}, "HostConfig.PortBindings": {host("PortBindings", object{"80/tcp": []object{{"HostPort": "80"}}})}, "HostConfig.PublishAllPorts": {host("PublishAllPorts", true)},
		"HostConfig.SecurityOpt": {host("SecurityOpt", []string{"seccomp=unconfined"}), host("SecurityOpt", []string{"no-new-privileges:false"})}, "HostConfig.MaskedPaths": {host("MaskedPaths", []string{})}, "HostConfig.ReadonlyPaths": {host("ReadonlyPaths", []string{})},
		"HostConfig.LogConfig.Type": {host("LogConfig", object{"Type": "syslog"})}, "HostConfig.LogConfig.type": {host("LogConfig", object{"type": "syslog"})}, "HostConfig.LogConfig.Config": {host("LogConfig", object{"Config": object{"max-size": "9g"}})}, "NetworkingConfig": {net("", "n", nil)}, "NetworkingConfig.Other": {{"Image": img, "NetworkingConfig": object{"Other": true}}},
		"NetworkingConfig.EndpointsConfig.host": {net("n", "host", nil)}, "NetworkingConfig.EndpointsConfig.Aliases": {net("n", "default", object{"Aliases": []string{"w"}}), net("", "none", object{"Aliases": []string{"w"}})}, "NetworkingConfig.EndpointsConfig.IPAMConfig": {net("n", "n", object{"IPAMConfig": object{"IPv4Address": "1.2.3.4"}})},
	} {
		for _, body := range bodies {
			b, _ := json.Marshal(body)
			if got, err := d.create("web", b); err == nil || !strings.Contains(err.Error(), "PriFly doesn't allow this in a Worker's Docker: "+setting+": ") {
				t.Errorf("%s: %s %v, want %s refused", b, got, err, setting)
			}
		}
	}
	for _, key := range strings.Fields("Cmd Entrypoint Env WorkingDir Hostname StopSignal StopTimeout Tty OpenStdin StdinOnce AttachStdin AttachStdout AttachStderr Healthcheck.Test Healthcheck.Interval Healthcheck.Retries HostConfig.ReadonlyRootfs HostConfig.Init HostConfig.AutoRemove") {
		body := object{"Image": img, key: object{"a": "b"}}
		if above, below, is := strings.Cut(key, "."); is {
			body = object{"Image": img, above: object{below: object{"a": "b"}}}
		}
		b, _ := json.Marshal(body)
		if got, err := d.create("web", b); err == nil || !strings.Contains(err.Error(), ": "+key+": it can't be read") {
			t.Errorf("%s: %s %v", b, got, err)
		}
	}
	for body, all := range map[string][]string{"x": {"the request: "}, `{"Image": "alpine", "Secret": 1, "HostConfig": {"Privileged": true, "LogConfig": {"x": 1}}}`: {"Image: ", "Secret: ", "HostConfig.Privileged: ", "HostConfig.LogConfig.x: ", "the name: "},
		`{"HostConfig": {"Privileged": true}, "HostConfig": {}}`: {"HostConfig: it is there twice"}, `{"Env": [], "HostConfig": {"Mounts": [{}, {"a": 1, "a": 1}]}}`: {"HostConfig.Mounts.a: it is there twice"},
		`{"HostConfig": {"Binds": ["/etc:/a", "v:/b"], "Mounts": [{"Type": "tmpfs", "Target": "/c", "Secret": 1}, {"Type": "tmpfs", "Target": "/d"}]}}`: {"HostConfig.Binds: ", "HostConfig.Mounts.Secret: "}} { // each one counts
		got, err := d.create("../x", []byte(body))
		for _, setting := range all {
			if err == nil || !strings.Contains(err.Error(), setting) {
				t.Errorf("%s: %s %v, want %s", body, got, err, setting)
			}
		}
	}
	for setting, bodies := range map[string][]object{
		"Name": {{"Name": "../x"}, {}, {"Name": "host"}}, "Driver": {{"Name": "n", "Driver": "macvlan"}}, "Options": {{"Name": "n", "Options": object{"parent": "eth0"}}}, "Labels": {{"Name": "n", "Labels": object{"prifly.x": ""}}},
		"IPAM.Config": {{"Name": "n", "IPAM": object{"Config": []object{{"Subnet": "10.0.0.0/8"}}}}}, "IPAM.Driver": {{"Name": "n", "IPAM": object{"Driver": "x"}}}, "EnableIPv6": {{"Name": "n", "EnableIPv6": true}}, "Scope": {{"Name": "n", "Scope": "swarm"}},
		"volume Driver": {{"Name": "v", "Driver": "nfs"}}, "volume DriverOpts": {{"Name": "v", "DriverOpts": object{"type": "none", "o": "bind", "device": "/"}}}, "volume Name": {{"Name": "a/b"}},
	} {
		for _, body := range bodies {
			b, _ := json.Marshal(body)
			setting, volume := strings.CutPrefix(setting, "volume ")
			if _, got, err := d.place(volume, b); err == nil || !strings.Contains(err.Error(), "Docker: "+setting+": ") {
				t.Errorf("%s: %s %v, want %s refused", b, got, err, setting)
			}
		}
	}
	for body, want := range map[string]string{"x": "the request: ", `{"Name": "n", "Name": "n"}`: "Name: it is there twice"} {
		for _, volume := range []bool{true, false} {
			if _, got, err := d.place(volume, []byte(body)); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %s %v, want %s", body, got, err, want)
			}
		}
	}
	d.Cache = "" // a Worker without one
	if got, err := d.create("web", []byte(`{"Image": "`+img+`", "HostConfig": {"Binds": ["/work/cache:/c"]}}`)); err == nil {
		t.Errorf("%s", got)
	}
}
