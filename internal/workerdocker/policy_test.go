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
	return &Door{Access{Attempt: att(1), User: 20001, Images: []string{img}}}
}

// What PriFly allows is all that the engine is asked for, whatever else the request says.
func TestWhatIsMadeIsLimited(t *testing.T) {
	d := limited()
	body, _ := json.Marshal(object{"Image": img, "Cmd": []string{"x"}, "Entrypoint": []string{"y"}, "Env": []string{"A=b"}, "WorkingDir": "/w", "Hostname": "h", "User": "20001", "Labels": object{"a": "b"},
		"StopSignal": "INT", "StopTimeout": 3, "Tty": true, "OpenStdin": true, "StdinOnce": true, "AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Healthcheck": object{"Test": []string{"CMD", "z"}, "Retries": 2}, "ExposedPorts": object{"80/tcp": object{}},
		"NetworkingConfig": object{"EndpointsConfig": object{"n": object{"Aliases": []string{"w"}}, "m": nil}},
		"HostConfig":       object{"NetworkMode": "n", "Memory": 1 << 20, "MemorySwap": 1 << 20, "PidsLimit": pids, "Init": true, "ReadonlyRootfs": true, "AutoRemove": true, "RestartPolicy": object{"Name": "no"}, "SecurityOpt": []string{"no-new-privileges:true"}, "CapDrop": []string{"KILL"}, "MemorySwappiness": -1}})
	b, err := d.create("web", body)
	must(t, err)
	want := fmt.Sprintf(`{"AttachStderr":true,"AttachStdin":true,"AttachStdout":true,"Cmd":["x"],"Entrypoint":["y"],"Env":["A=b"],"Healthcheck":{"Test":["CMD","z"],"Interval":0,"Timeout":0,"StartPeriod":0,"StartInterval":0,"Retries":2},"HostConfig":{"AutoRemove":true,"CapDrop":["ALL"],"CgroupnsMode":"private","Init":true,"IpcMode":"private","LogConfig":{"Config":{"max-file":"2","max-size":"5m"},"Type":"json-file"},"Memory":1048576,"MemorySwap":1048576,"NanoCpus":2000000000,"NetworkMode":"%[1]s.n","PidsLimit":256,"ReadonlyRootfs":true,"RestartPolicy":{"Name":"no"},"SecurityOpt":["no-new-privileges"],"ShmSize":67108864},"Hostname":"h","Image":%[2]q,"Labels":{"a":"b","prifly.attempt":%[1]q},"NetworkingConfig":{"EndpointsConfig":{"%[1]s.m":{"Aliases":null},"%[1]s.n":{"Aliases":["w"]}}},"OpenStdin":true,"StdinOnce":true,"StopSignal":"INT","StopTimeout":3,"Tty":true,"User":"20001:20001","WorkingDir":"/w"}`, d.Attempt, img)
	if string(b) != want {
		t.Errorf("asked for\n%s\nwant\n%s", b, want)
	}
	b, err = d.create("web", []byte(`{"Image": "`+img+`"}`))
	if text := string(b); err != nil || !strings.Contains(text, `"Memory":2147483648,"MemorySwap":2147483648,`) || !strings.Contains(text, `"NetworkMode":"none"`) {
		t.Error(text, err)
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
		got, err := limited().create("web", c.Asked)
		want, err2 := limited().create("web", c.Says)
		if err != nil || err2 != nil || string(got) != string(want) {
			t.Errorf("%s: %v %v\n%s\nwant\n%s", c.By, err, err2, got, want)
		}
	}
}

func TestWhatIsRefused(t *testing.T) {
	d := limited()
	host := func(key string, v any) object { return object{"Image": img, "HostConfig": object{key: v}} }
	net := func(mode, name string, v any) object {
		return object{"Image": img, "HostConfig": object{"NetworkMode": mode}, "NetworkingConfig": object{"EndpointsConfig": object{name: v}}}
	}
	for setting, bodies := range map[string][]object{
		"Image": {{"Image": "alpine"}, {}}, "User": {{"Image": img, "User": "0"}, {"Image": img, "User": "20001:0"}}, "Labels": {{"Image": img, "Labels": object{label: att(2)}}},
		"Secret": {{"Image": img, "Secret": true}}, "image": {{"image": "alpine"}}, "Env": {{"Image": img, "Env": "A=b"}}, "Volumes": {{"Image": img, "Volumes": object{"/a": object{}}}},
		"Healthcheck": {{"Image": img, "Healthcheck": object{"Shell": "x"}}}, "StopTimeout": {{"Image": img, "StopTimeout": -1}}, "HostConfig": {{"Image": img, "HostConfig": "x"}},
		"HostConfig.Privileged": {host("Privileged", true)}, "HostConfig.Devices": {host("Devices", []object{{"PathOnHost": "/dev/sda"}})}, "HostConfig.DeviceCgroupRules": {host("DeviceCgroupRules", []string{"a *:* rwm"})},
		"HostConfig.DeviceRequests": {host("DeviceRequests", []object{{"Count": -1}})}, "HostConfig.CapAdd": {host("CapAdd", []string{"SYS_ADMIN"})}, "HostConfig.GroupAdd": {host("GroupAdd", []string{"0"})},
		"HostConfig.NetworkMode": {host("NetworkMode", "host"), host("NetworkMode", "bridge"), host("NetworkMode", "container:web")}, "HostConfig.PidMode": {host("PidMode", "host"), host("PidMode", "container:web")},
		"HostConfig.IpcMode": {host("IpcMode", "host"), host("IpcMode", "shareable")}, "HostConfig.UsernsMode": {host("UsernsMode", "host")}, "HostConfig.UTSMode": {host("UTSMode", "host")}, "HostConfig.CgroupnsMode": {host("CgroupnsMode", "host")},
		"HostConfig.CgroupParent": {host("CgroupParent", "/")}, "HostConfig.Runtime": {host("Runtime", "x")}, "HostConfig.VolumesFrom": {host("VolumesFrom", []string{"web"})}, "HostConfig.Sysctls": {host("Sysctls", object{"a": "b"})},
		"HostConfig.Binds": {host("Binds", []string{"/:/host"})}, "HostConfig.Mounts": {host("Mounts", []object{{"Type": "bind", "Source": "/", "Target": "/a"}})}, "HostConfig.Isolation": {host("Isolation", "x")},
		"HostConfig.Memory": {host("Memory", memory+1), host("Memory", -1), host("Memory", "1")}, "HostConfig.PidsLimit": {host("PidsLimit", pids+1), host("PidsLimit", -1)}, "HostConfig.NanoCpus": {host("NanoCpus", cpus+1)}, "HostConfig.ShmSize": {host("ShmSize", shared+1)},
		"HostConfig.MemorySwap": {host("MemorySwap", -1)}, "HostConfig.MemorySwappiness": {host("MemorySwappiness", 60)}, "HostConfig.OomKillDisable": {host("OomKillDisable", true)}, "HostConfig.Ulimits": {host("Ulimits", []object{{"Name": "core"}})},
		"HostConfig.RestartPolicy": {host("RestartPolicy", object{"Name": "always"})}, "HostConfig.PortBindings": {host("PortBindings", object{"80/tcp": []object{{"HostPort": "80"}}})}, "HostConfig.PublishAllPorts": {host("PublishAllPorts", true)},
		"HostConfig.SecurityOpt": {host("SecurityOpt", []string{"seccomp=unconfined"}), host("SecurityOpt", []string{"no-new-privileges:false"})}, "HostConfig.MaskedPaths": {host("MaskedPaths", []string{})}, "HostConfig.ReadonlyPaths": {host("ReadonlyPaths", []string{})},
		"HostConfig.LogConfig": {host("LogConfig", object{"Type": "syslog"}), host("LogConfig", object{"Config": object{"max-size": "9g"}})}, "NetworkingConfig": {net("", "n", nil)}, "NetworkingConfig.Other": {{"Image": img, "NetworkingConfig": object{"Other": true}}},
		"NetworkingConfig.EndpointsConfig.host": {net("n", "host", nil)}, "NetworkingConfig.EndpointsConfig.IPAMConfig": {net("n", "n", object{"IPAMConfig": object{"IPv4Address": "1.2.3.4"}})},
	} {
		for _, body := range bodies {
			b, _ := json.Marshal(body)
			if got, err := d.create("web", b); err == nil || !strings.Contains(err.Error(), "PriFly doesn't allow this in a Worker's Docker: "+setting+": ") {
				t.Errorf("%s: %s %v, want %s refused", b, got, err, setting)
			}
		}
	}
	for name, body := range map[string]string{"../x": `{"Image": "` + img + `"}`, "web": "x"} {
		if got, err := d.create(name, []byte(body)); err == nil {
			t.Errorf("%s %s: %s", name, body, got)
		}
	}
}
