//go:build linux

package workerdocker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// looks adds the calls that change nothing that is saved. The engine answers most of them.
func (d *Door) looks(m *http.ServeMux) {
	d.on(m, "GET /_ping", func(w http.ResponseWriter, _ *http.Request) error { // HEAD too, as for each GET
		w.Header().Set("Api-Version", strings.TrimPrefix(api, "/v"))
		w.Header().Set("Ostype", "linux")
		io.WriteString(w, "OK")
		return nil
	})
	d.on(m, "GET /version", func(w http.ResponseWriter, r *http.Request) error { d.pass(w, r, "/version", nil); return nil })
	d.on(m, "GET /info", func(w http.ResponseWriter, _ *http.Request) error { // the engine's own counts what others have
		say(w, http.StatusOK, object{"ID": d.id, "Name": "prifly", "OSType": "linux", "SecurityOptions": []string{}})
		return nil
	})
	list := func(path string, known ...string) {
		d.on(m, "GET "+path, func(w http.ResponseWriter, r *http.Request) error {
			q, err := d.filtered(r)
			if err == nil {
				d.pass(w, r, path, q)
			}
			return err
		}, append(known, "filters")...)
	}
	list("/containers/json", "all", "limit", "size")
	list("/events", "since", "until")
	for call, known := range map[string][]string{"GET json": {"size"}, "GET logs": {"follow", "stdout", "stderr", "since", "until", "timestamps", "tail", "details"}, "GET top": {"ps_args"}, "POST stop": {"signal", "t"}, "POST kill": {"signal"},
		"POST wait": {"condition"}, "POST attach": {"detachKeys", "logs", "stream", "stdin", "stdout", "stderr"}, "POST resize": {"h", "w"}} {
		method, action, _ := strings.Cut(call, " ")
		d.on(m, method+" /containers/{id}/"+action, func(w http.ResponseWriter, r *http.Request) error {
			c, err := d.find(r.Context(), r.PathValue("id"))
			if err == nil {
				d.pass(w, r, "/containers/"+c.Container+"/"+action, r.URL.Query())
			}
			return err
		}, known...)
	}
}

// pass hands a call on, and back what the engine says, as it comes. It ends with its client, or with the door.
func (d *Door) pass(w http.ResponseWriter, r *http.Request, path string, query url.Values) {
	http.NewResponseController(w).SetReadDeadline(time.Time{}) // what goes on, such as a terminal, has no end of its own
	(&httputil.ReverseProxy{Transport: d.engine.transport(), ErrorLog: d.server.ErrorLog,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL, p.Out.Host = &url.URL{Scheme: "http", Host: "engine", Path: api + path, RawQuery: query.Encode()}, "engine"
			p.Out.Header.Del("Accept") // the engine knows other forms of JSON, and own only this one
		},
		ModifyResponse: func(a *http.Response) error {
			// What top says holds none of the engine's names, and its line can be as long as a Worker likes.
			if strings.HasPrefix(a.Header.Get("Content-Type"), "application/json") && !strings.HasSuffix(path, "/top") {
				a.Header.Del("Content-Length")
				a.Body = &lines{Closer: a.Body, from: bufio.NewReader(a.Body), own: d.own}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) { d.fail(w, err) }}).ServeHTTP(w, r)
}

// own gives the attempt's things and folders the names that the Worker knows, in what the engine says.
func (d *Door) own(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte(d.prefix()), nil)
	for own, at := range map[string]string{treeAt: d.Tree, cacheAt: d.Cache} {
		if at != "" {
			b = bytes.ReplaceAll(b, []byte(`"`+at+`"`), []byte(`"`+own+`"`))
		}
	}
	return b
}

// lines changes each line as it comes. An answer in JSON is one, and events are many.
type lines struct {
	io.Closer
	from *bufio.Reader
	own  func([]byte) []byte
	left []byte
}

func (l *lines) Read(b []byte) (int, error) {
	if len(l.left) == 0 {
		line, err := l.from.ReadBytes('\n')
		if len(line) == 0 {
			return 0, err
		}
		l.left = l.own(line)
	}
	n := copy(b, l.left)
	l.left = l.left[n:]
	return n, nil
}

// filtered is what a list is asked for: only what is the attempt's own, whatever the Worker asked for.
func (d *Door) filtered(r *http.Request) (url.Values, error) {
	q := r.URL.Query()
	filters := map[string][]string{}
	if f := strings.TrimSpace(q.Get("filters")); f != "" && f != "null" && json.Unmarshal([]byte(f), &filters) != nil {
		var older map[string]map[string]bool // each name that is true counts
		if filters = map[string][]string{}; json.Unmarshal([]byte(f), &older) != nil {
			return nil, refused{"filters", "they can't be read"}
		}
		for key, names := range older {
			for name, is := range names {
				if is {
					filters[key] = append(filters[key], name)
				}
			}
		}
	}
	filters["label"] = append(filters["label"], label+"="+d.Attempt)
	b, err := json.Marshal(filters)
	q.Set("filters", string(b))
	return q, err
}
