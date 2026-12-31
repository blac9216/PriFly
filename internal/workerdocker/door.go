//go:build linux

package workerdocker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"sync"
	"sync/atomic"

	"github.com/blac9216/PriFly/internal/launcher"
)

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

	engine Engine
	keep   *Keeper
	id     string // the engine's

	making sync.Mutex // held while a container is made or started
	closed atomic.Bool
	server *http.Server
}

// atOnce is how many connections an attempt may have at a time. Without a limit it could use up those of the controller.
const atOnce = 64

// own gives the connections of one user, and at most as many at a time as free has room for. The others get no answer.
type own struct {
	net.Listener
	user uint32
	free chan struct{}
}

type held struct {
	*net.UnixConn
	leave func()
}

func (h held) Close() error {
	defer h.leave()
	return h.UnixConn.Close()
}

func (o own) Accept() (net.Conn, error) {
	for {
		c, err := o.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if user, err := launcher.PeerUser(c); err == nil && user == o.user {
			select {
			case o.free <- struct{}{}:
				return held{c.(*net.UnixConn), sync.OnceFunc(func() { <-o.free })}, nil
			default:
			}
		}
		c.Close()
	}
}

// serve answers the attempt's user on l until shut.
func (d *Door) serve(l net.Listener) {
	d.server = &http.Server{Handler: d.handler(), ErrorLog: log.New(io.Discard, "", 0)}
	go d.server.Serve(own{l, d.User, make(chan struct{}, atOnce)})
}

// shut ends every request. Once it returns, nothing more is made or started: what was asked of the engine has its
// answer, or never gets one. It waits for one such call at most.
func (d *Door) shut() {
	d.closed.Store(true)
	d.making.Lock()
	defer d.making.Unlock()
	d.server.Close()
}

var version = regexp.MustCompile(`^/v1\.[0-9]{1,3}(/.*)$`)

func say(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// fail answers with err, as the engine would.
func fail(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if errors.As(err, new(refused)) {
		status = http.StatusForbidden
	}
	say(w, status, object{"message": err.Error()})
}

// handler knows the calls that a Worker may make, each with or without the version of the API in front.
func (d *Door) handler() http.Handler {
	m := http.NewServeMux()
	on := func(pattern string, f func(http.ResponseWriter, *http.Request) error) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := f(w, r); err != nil {
				fail(w, err)
			}
		})
	}
	on("/", func(_ http.ResponseWriter, r *http.Request) error {
		return refused{fmt.Sprintf("%s %.100s", r.Method, r.URL.Path), "it isn't among the calls that a Worker may make"}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if part := version.FindStringSubmatch(r.URL.Path); part != nil {
			r.URL.Path, r.URL.RawPath = part[1], ""
		}
		m.ServeHTTP(w, r)
	})
}
