//go:build linux

package workerdocker

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/blac9216/PriFly/internal/launcher"
	"golang.org/x/sys/unix"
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
	clean  func() error

	making sync.Mutex // held while a container is made or started
	closed atomic.Bool
	server *http.Server
	over   context.CancelFunc // ends the calls that go on until their client leaves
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
	var ctx context.Context
	ctx, d.over = context.WithCancel(context.Background())
	d.server = &http.Server{Handler: d.handler(), MaxHeaderBytes: 16 << 10, ReadHeaderTimeout: timeout, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return ctx }, ConnContext: whileThere}
	go d.server.Serve(own{l, d.User, make(chan struct{}, atOnce)})
}

// whileThere ends when the client is gone. Only its socket tells that apart from one that has said all, or that nobody reads.
func whileThere(ctx context.Context, c net.Conn) context.Context {
	ctx, end := context.WithCancel(ctx)
	raw, err := c.(held).SyscallConn()
	go func() {
		defer end()
		for p := []unix.PollFd{{}}; err == nil && p[0].Revents&unix.POLLHUP == 0; time.Sleep(time.Second) {
			err = raw.Control(func(fd uintptr) { p[0].Fd = int32(fd); unix.Poll(p, 0) }) // an error once it is closed
		}
	}()
	return ctx
}

// shut ends every request. Once it returns, nothing more is made or started: what was asked of the engine has its
// answer, or never gets one. It waits for one such call at most.
func (d *Door) shut() {
	d.closed.Store(true)
	d.making.Lock()
	defer d.making.Unlock()
	d.over()
	d.server.Close()
}

// alone runs f, which makes or starts something, unless the attempt is over, or new work waits, or the engine is another one.
func (d *Door) alone(ctx context.Context, f func() error) error {
	d.making.Lock()
	defer d.making.Unlock()
	if d.closed.Load() {
		return ErrClosed
	} else if err := d.clean(); err != nil {
		return err
	} else if is, err := d.engine.ID(ctx); err != nil {
		return err
	} else if is != d.id {
		return ErrReplaced
	}
	return f()
}

var version = regexp.MustCompile(`^/v1\.[0-9]{1,3}(/.*)$`)

func say(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// fail answers with err, as the engine would.
func (d *Door) fail(w http.ResponseWriter, err error) {
	status, text := http.StatusInternalServerError, err.Error()
	var a answered
	switch {
	case errors.As(err, &a):
		var said struct{ Message string }
		json.Unmarshal(a.body, &said)
		status, text = a.status, string(d.own([]byte(said.Message)))
	case errors.As(err, new(refused)), errors.Is(err, ErrClosed):
		status = http.StatusForbidden
	case errors.Is(err, ErrName), errors.Is(err, ErrMost):
		status = http.StatusConflict
	case errors.Is(err, ErrDirty), errors.Is(err, ErrReplaced):
		status = http.StatusServiceUnavailable
	}
	say(w, status, object{"message": text})
}

// on has f answer a call. known are the settings that its address may have.
func (d *Door) on(m *http.ServeMux, pattern string, f func(http.ResponseWriter, *http.Request) error, known ...string) {
	m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := knows(r, known); err != nil {
			d.fail(w, err)
		} else if err = f(w, r); err != nil {
			d.fail(w, err)
		}
	})
}

// handler knows the calls that a Worker may make, each with or without the version of the API in front.
func (d *Door) handler() http.Handler {
	m := http.NewServeMux()
	// What on adds goes on when the client leaves: what was cut off, nobody knows.
	on := func(pattern string, f func(w http.ResponseWriter, r *http.Request, body []byte) error, known ...string) {
		d.on(m, pattern, func(w http.ResponseWriter, r *http.Request) error {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
			if err != nil {
				return refused{"the request", "it is longer than 64 KiB, or didn't come whole"}
			}
			ctx, end := context.WithTimeout(context.WithoutCancel(r.Context()), 2*timeout)
			defer end()
			return f(w, r.WithContext(ctx), body)
		}, known...)
	}
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		d.fail(w, refused{fmt.Sprintf("%s %.100s", r.Method, r.URL.Path), "it isn't among the calls that a Worker may make"})
	})
	on("POST /containers/create", d.make, "name")
	for _, kind := range []string{"networks", "volumes"} {
		on("POST /"+kind+"/create", func(w http.ResponseWriter, r *http.Request, body []byte) error { return d.add(w, r, kind, body) })
	}
	container := func(pattern string, f func(r *http.Request, c Container) error, known ...string) {
		on(pattern, func(w http.ResponseWriter, r *http.Request, _ []byte) error {
			c, err := d.find(r.Context(), r.PathValue("id"))
			if err == nil {
				err = f(r, c)
			}
			if err == nil {
				w.WriteHeader(http.StatusNoContent)
			}
			return err
		}, known...)
	}
	container("POST /containers/{id}/start", func(r *http.Request, c Container) error { return d.start(r, c, "/start", nil) })
	container("POST /containers/{id}/restart", func(r *http.Request, c Container) error { return d.start(r, c, "/restart", r.URL.Query()) }, "t")
	container("DELETE /containers/{id}", d.remove, "force", "v")
	d.looks(m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NewResponseController(w).SetReadDeadline(time.Now().Add(timeout)) // for the rest of the request
		if part := version.FindStringSubmatch(r.URL.Path); part != nil {
			r.URL.Path, r.URL.RawPath = part[1], strings.TrimPrefix(r.URL.RawPath, strings.TrimSuffix(r.URL.Path, part[1]))
		}
		m.ServeHTTP(w, r)
	})
}

// knows refuses a request with another setting in its address than these.
func knows(r *http.Request, known []string) error {
	if _, err := url.ParseQuery(r.URL.RawQuery); err != nil {
		return refused{"the address", "not all that is chosen in it can be read"}
	}
	for key, v := range r.URL.Query() {
		if len(v) > 1 || !slices.Contains(known, key) && v[0] != "" {
			return refused{fmt.Sprintf("%.80q", key), "it can't be chosen, or not twice"}
		}
		if n, err := strconv.ParseUint(v[0], 10, 64); key == "t" && (err != nil || n > grace) {
			return refused{"t", fmt.Sprintf("no more than %d seconds can be chosen", grace)}
		}
	}
	return nil
}

// find is the attempt's container of this name, or with an ID that begins so.
func (d *Door) find(ctx context.Context, what string) (Container, error) {
	all, err := d.keep.Live(ctx)
	if err != nil {
		return Container{}, err
	}
	for _, c := range all {
		if c.Attempt.ID == d.Attempt && c.Container != "" && (c.Name == what || len(what) >= 12 && strings.HasPrefix(c.Container, what)) {
			return c, nil
		}
	}
	return Container{}, answered{http.StatusNotFound, []byte(`{"message": "No such container"}`)}
}

// make has a container made: armed, asked for once, and saved with its ID. After a lost answer it stays armed.
func (d *Door) make(w http.ResponseWriter, r *http.Request, body []byte) error {
	name := cmp.Or(r.URL.Query().Get("name"), newID("c"))
	settings, err := d.create(name, body)
	if err == nil {
		settings, err = d.cover(r.Context(), settings)
	}
	if err != nil {
		return err
	}
	ctx := r.Context()
	return d.alone(ctx, func() error {
		if err := d.fits(ctx, settings); err != nil {
			return err
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(settings))
		c, err := d.keep.Create(ctx, d.Attempt, d.id, name, sum)
		if errors.Is(err, ErrMost) || errors.Is(err, ErrName) {
			if err = d.tidy(ctx); err == nil {
				c, err = d.keep.Create(ctx, d.Attempt, d.id, name, sum)
			}
		}
		if err != nil {
			return err
		}
		var got struct{ ID string }
		err = d.engine.call(ctx, "POST", "/containers/create", url.Values{"name": {d.prefix() + name}}, settings, &got)
		if a := (answered{}); errors.As(err, &a) && a.status < 500 {
			return errors.Join(err, d.retire(ctx, c, d.prefix()+name))
		} else if err != nil {
			return err
		}
		if _, err = d.keep.Step(ctx, c, "CREATE_OBSERVED", got.ID); err == nil {
			say(w, http.StatusCreated, object{"Id": got.ID, "Warnings": []string{}})
		}
		return err
	})
}

// tidy retires what the engine removed by itself, as "docker run --rm" asks.
func (d *Door) tidy(ctx context.Context) error {
	there, err := d.engine.list(ctx, "/containers/json", d.Attempt)
	all, err2 := d.keep.Live(ctx)
	err = errors.Join(err, err2)
	for _, c := range all {
		if _, is := there[c.Container]; err == nil && c.Attempt.ID == d.Attempt && c.Container != "" && !is {
			err = d.retire(ctx, c, c.Container)
		}
	}
	return err
}

// start has it started. Each start is armed anew.
func (d *Door) start(r *http.Request, c Container, action string, query url.Values) error {
	return d.alone(r.Context(), func() error {
		if _, err := d.keep.Step(r.Context(), c, "START_ARMED", ""); err != nil {
			return err
		}
		return d.engine.call(r.Context(), "POST", "/containers/"+c.Container+action, query, nil, nil)
	})
}

// remove takes the container away, and with it the volumes that only its image named.
func (d *Door) remove(r *http.Request, c Container) error {
	force, _ := strconv.ParseBool(r.URL.Query().Get("force"))
	err := d.engine.call(r.Context(), "DELETE", "/containers/"+c.Container, url.Values{"v": {"1"}, "force": {fmt.Sprint(force)}}, nil, nil)
	if err != nil && !gone(err) {
		return err
	}
	return d.retire(r.Context(), c, c.Container)
}

// retire saves that c is gone, once the engine says that it has nothing of this name or ID.
func (d *Door) retire(ctx context.Context, c Container, what string) error {
	err := d.engine.call(ctx, "GET", "/containers/"+what+"/json", nil, nil, nil)
	if err == nil {
		return fmt.Errorf("the container %q is still there", c.Name)
	} else if !gone(err) {
		return err
	}
	_, err = d.keep.Step(ctx, c, "RETIRED", "")
	return err
}
