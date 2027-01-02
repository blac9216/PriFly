//go:build linux

package workerdocker

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// box is a container of the stand-in.
type box struct {
	ID, Name, Driver string
	Labels           map[string]string
	starts           int

	HostConfig struct {
		Mounts []struct {
			Type, Source, Target string
			ReadOnly             bool
			VolumeOptions        struct {
				Labels       map[string]string
				DriverConfig struct{ Options map[string]string }
			}
		}
	}
}

// engine stands in for the Workers' engine. A test sets how it behaves with change.
type engine struct {
	sync.Mutex
	id      string            // or engine-1
	images  map[string]string // by digest, the ID that it gives for one
	wants   object            // the places where an image wants a volume
	boxes   []*box
	nets    []*box
	volumes []*box
	refuse  map[string]int // calls that begin so are answered with this status, and not done
	lose    string         // calls that begin so are done, and get no answer
	stays   bool           // nothing is removed, whatever it answers
	before  func(call string)
	does    http.HandlerFunc // answers instead
	calls   []string
}

func (e *engine) change(f func()) {
	e.Lock()
	defer e.Unlock()
	f()
}

// quiet calls aren't noted: each create asks for the engine and the image.
func (*engine) quiet(call string) bool {
	return call == "GET /info" || strings.HasPrefix(call, "GET /images/") && call != "GET /images/json"
}

func (e *engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, api)
	call := r.Method + " " + path
	var before func(string)
	var does http.HandlerFunc
	if e.change(func() { before, does = e.before, e.does }); before != nil && !e.quiet(call) {
		before(call + "?" + r.URL.RawQuery)
	}
	if does != nil {
		does(w, r)
		return
	}
	e.Lock()
	defer e.Unlock()
	if !e.quiet(call) {
		e.calls = append(e.calls, call+"?"+r.URL.RawQuery)
	}
	for begin, status := range e.refuse {
		if strings.HasPrefix(call, begin) {
			say(w, status, object{"message": strings.TrimSpace("refused " + r.URL.Query().Get("name"))})
			return
		}
	}
	status, answer := e.do(call, strings.Split(path[1:], "/"), r.URL.Query(), body)
	if e.lose != "" && strings.HasPrefix(call, e.lose) {
		panic(http.ErrAbortHandler)
	}
	say(w, status, answer)
}

// do does a call. The archive that it loads is the image's digest.
func (e *engine) do(call string, part []string, query url.Values, body []byte) (int, any) {
	name := slices.Concat(part, []string{""})[1]
	all := map[string]*[]*box{"containers": &e.boxes, "networks": &e.nets, "volumes": &e.volumes}[part[0]]
	switch {
	case call == "GET /info":
		return 200, object{"ID": cmp.Or(e.id, "engine-1")}
	case call == "POST /images/load":
		e.images[string(body)] = string(body)
		return 200, nil
	case call == "GET /images/json":
		out := []object{}
		for id := range e.images {
			out = append(out, object{"Id": id})
		}
		return 200, out
	case strings.HasPrefix(call, "DELETE /images/"):
		delete(e.images, name)
		return 200, nil
	case part[0] == "images" && e.images[name] != "":
		return 200, object{"Id": e.images[name], "Config": object{"Volumes": e.wants}}
	case all == nil:
		return 404, object{"message": "no such thing: " + name}
	case name == "create":
		b := &box{ID: fmt.Sprintf("%064x", len(e.calls)), Name: query.Get("name")}
		json.Unmarshal(body, b)
		*all = append(*all, b)
		for _, m := range b.HostConfig.Mounts {
			if m.Type == "volume" && !slices.ContainsFunc(e.volumes, func(v *box) bool { return v.Name == m.Source }) {
				e.volumes = append(e.volumes, &box{Name: cmp.Or(m.Source, b.ID+m.Target), Labels: m.VolumeOptions.Labels})
			}
		}
		return 201, object{"Id": b.ID, "Name": b.Name}
	case name == "json" || name == "":
		var f struct{ Label []string }
		json.Unmarshal([]byte(query.Get("filters")), &f)
		out := []object{}
		for _, b := range *all {
			is := []string{label, label + "=" + b.Labels[label]}
			if b.Labels[label] != "" && !slices.ContainsFunc(f.Label, func(l string) bool { return !slices.Contains(is, l) }) {
				out = append(out, map[string]object{"containers": {"Id": b.ID, "Names": []string{"/" + b.Name}, "Labels": b.Labels}, "networks": {"Id": b.ID, "Name": b.Name, "Labels": b.Labels}, "volumes": {"Name": b.Name, "Labels": b.Labels}}[part[0]])
			}
		}
		if part[0] == "volumes" {
			return 200, object{"Volumes": out}
		}
		return 200, out
	}
	at := slices.IndexFunc(*all, func(b *box) bool { return b.ID == name || b.Name == name })
	switch {
	case at < 0:
		return 404, object{"message": "no such thing: " + name}
	case strings.HasPrefix(call, "DELETE") && !e.stays:
		*all = slices.Delete(*all, at, at+1)
	case strings.HasPrefix(call, "POST"):
		(*all)[at].starts++
	}
	return 200, object{"Id": name}
}

// listen lets h answer on a socket of its own.
func listen(t *testing.T, h http.Handler) Engine {
	t.Helper()
	path := filepath.Join(t.TempDir(), "e")
	l, err := net.Listen("unix", path)
	must(t, err)
	s := &http.Server{Handler: h}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	return Engine{path}
}
