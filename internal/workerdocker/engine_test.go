//go:build linux

package workerdocker

import (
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
	ID, Name string
	Labels   map[string]string
	starts   int
}

// engine stands in for the Workers' engine. A test sets how it behaves with change.
type engine struct {
	sync.Mutex
	images map[string]string // by digest, the ID that it gives for one
	boxes  []*box
	refuse map[string]int // calls that begin so are answered with this status, and not done
	lose   string         // calls that begin so are done, and get no answer
	stays  bool           // nothing is removed, whatever it answers
	before func(call string)
	does   map[string]http.HandlerFunc // calls that it answers in another way
	calls  []string
}

func (e *engine) change(f func()) {
	e.Lock()
	defer e.Unlock()
	f()
}

func (e *engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, api)
	call := r.Method + " " + path
	var before func(string)
	var does http.HandlerFunc
	if e.change(func() { before, does = e.before, e.does[call] }); before != nil {
		before(call + "?" + r.URL.RawQuery)
	}
	if does != nil {
		does(w, r)
		return
	}
	e.Lock()
	defer e.Unlock()
	e.calls = append(e.calls, call+"?"+r.URL.RawQuery)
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
	at := slices.IndexFunc(e.boxes, func(b *box) bool { return b.ID == name || b.Name == name })
	switch {
	case call == "GET /info":
		return 200, object{"ID": "engine-1"}
	case call == "POST /images/load":
		e.images[string(body)] = string(body)
		return 200, nil
	case part[0] == "images" && e.images[name] != "":
		return 200, object{"Id": e.images[name]}
	case call == "GET /containers/json":
		var f struct{ Label []string }
		json.Unmarshal([]byte(query.Get("filters")), &f)
		all := []object{}
		for _, b := range e.boxes {
			is := []string{label, label + "=" + b.Labels[label]}
			if b.Labels[label] != "" && !slices.ContainsFunc(f.Label, func(l string) bool { return !slices.Contains(is, l) }) {
				all = append(all, object{"Id": b.ID, "Names": []string{"/" + b.Name}, "Labels": b.Labels})
			}
		}
		return 200, all
	case call == "POST /containers/create":
		b := &box{ID: fmt.Sprintf("%064x", len(e.calls)), Name: query.Get("name")}
		json.Unmarshal(body, b)
		e.boxes = append(e.boxes, b)
		return 201, object{"Id": b.ID}
	case part[0] != "containers" || at < 0:
		return 404, object{"message": "no such thing: " + name}
	case strings.HasPrefix(call, "DELETE") && !e.stays:
		e.boxes = slices.Delete(e.boxes, at, at+1)
	case strings.HasPrefix(call, "POST"):
		e.boxes[at].starts++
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
