//go:build linux

// Package workerdocker lets Worker Attempts use a container engine of their own, which never is the one that runs PriFly
// (C4). A container is made and started only after that step is published, and an attempt can't be ended before all that
// it had there is proved gone.
package workerdocker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

const api = "/v1.52"

var timeout = 60 * time.Second // for one call that ends by itself. Only a test changes it.

type object = map[string]any

// label is on everything that is made for an attempt. It is for finding things: what is an attempt's own is decided by its records.
const label = "prifly.attempt"

// Engine is the Workers' engine, on this socket. Only this process can reach it.
type Engine struct{ Socket string }

func (e Engine) transport() *http.Transport {
	return &http.Transport{DisableKeepAlives: true, DisableCompression: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", e.Socket)
	}}
}

// answered is an answer of the engine that isn't the wanted one. No answer at all is another error, and means that nobody knows.
type answered struct {
	status int
	body   []byte
}

func (a answered) Error() string {
	return fmt.Sprintf("the Workers' engine answered %d: %.300q", a.status, a.body)
}

// gone says that the engine knows no such thing, after a call about one thing by its name. It also answers 404 for what a call needs, and for a path that it doesn't know.
func gone(err error) bool {
	var a answered
	return errors.As(err, &a) && a.status == http.StatusNotFound
}

// call makes one call, once: a request with a body is never sent again, and the others change nothing twice.
func (e Engine) call(ctx context.Context, method, path string, query url.Values, body []byte, into any) error {
	ctx, end := context.WithTimeout(ctx, timeout)
	defer end()
	r, err := http.NewRequestWithContext(ctx, method, "http://engine"+api+path+"?"+query.Encode(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	got, err := e.transport().RoundTrip(r)
	if err != nil {
		return err
	}
	defer got.Body.Close()
	b, err := io.ReadAll(io.LimitReader(got.Body, 16<<20))
	if err != nil {
		return err
	} else if got.StatusCode >= 300 && got.StatusCode != http.StatusNotModified { // it is started, or stopped, already
		return answered{got.StatusCode, b}
	} else if into == nil {
		return nil
	}
	return json.Unmarshal(b, into)
}

// ID is the engine's own. Another one at the same socket has none of the first one's containers.
func (e Engine) ID(ctx context.Context) (string, error) {
	var info struct{ ID string }
	err := e.call(ctx, "GET", "/info", nil, nil, &info)
	if err == nil && info.ID == "" {
		err = errors.New("the Workers' engine doesn't say which one it is")
	}
	return info.ID, err
}

// of limits a list to what is labelled as this attempt's, or as any attempt's.
func of(attempt string) url.Values {
	want := label
	if attempt != "" {
		want += "=" + attempt
	}
	b, _ := json.Marshal(map[string][]string{"label": {want}})
	return url.Values{"filters": {string(b)}, "all": {"1"}}
}

// rid takes one thing away, and returns without an error only once the engine says that it has none of this ID.
func (e Engine) rid(ctx context.Context, kind, id string) error {
	path, look := "/"+kind+"/"+id, "/"+kind+"/"+id
	var query url.Values
	if kind == "containers" || kind == "images" {
		query, look = url.Values{"force": {"1"}, "v": {"1"}}, path+"/json"
	}
	err := e.call(ctx, "DELETE", path, query, nil, nil)
	if e2 := e.call(ctx, "GET", look, nil, nil, nil); !gone(e2) {
		return errors.Join(fmt.Errorf("%s is not proved gone", path), err, e2)
	}
	return nil
}

type thing struct {
	ID, Name string   // a volume has only a name, which is its ID here
	Names    []string // of a container
	Labels   map[string]string
}

// errNoList is for an answer without a list, or with null in its place. The engine (29.10) writes an empty one as [].
var errNoList = errors.New("the Workers' engine answered without a list")

// things are what has PriFly's label.
func (e Engine) things(ctx context.Context, path, attempt string) (all []thing, err error) {
	if path != "/volumes" {
		if err = e.call(ctx, "GET", path, of(attempt), nil, &all); err == nil && all == nil {
			err = errNoList
		}
		return all, err
	}
	var got struct {
		Volumes  []thing
		Warnings []string // the engine couldn't ask everything that makes volumes, so more can be there
	}
	if err = e.call(ctx, "GET", path, of(attempt), nil, &got); err == nil && got.Volumes == nil {
		err = errNoList
	}
	if len(got.Warnings) > 0 {
		err = errors.Join(err, fmt.Errorf("the engine's list of volumes is not complete: %q", got.Warnings))
	}
	for i := range got.Volumes {
		got.Volumes[i].ID = got.Volumes[i].Name
	}
	return got.Volumes, err
}

// list says of each which attempt has it.
func (e Engine) list(ctx context.Context, path, attempt string) (map[string]string, error) {
	all, err := e.things(ctx, path, attempt)
	out := map[string]string{}
	for _, o := range all {
		out[o.ID] = o.Labels[label]
	}
	return out, err
}
