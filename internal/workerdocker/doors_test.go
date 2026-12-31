//go:build linux

package workerdocker

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// engine stands in for the Workers' engine: it has images, by their digest, and answers every call for one with status, if that is set.
type engine struct {
	images map[string]string
	status int
}

func (e *engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Method == "POST" { // the archive is the digest
		e.images[string(body)] = string(body)
		return
	}
	id := e.images[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, api+"/images/"), "/json")]
	if e.status != 0 {
		w.WriteHeader(e.status)
	} else if id == "" {
		w.WriteHeader(http.StatusNotFound)
	}
	fmt.Fprintf(w, `{"Id": %q}`, id)
}

// An image is loaded once, and only what the engine says it has then counts.
func TestLoad(t *testing.T) {
	e := &engine{images: map[string]string{}}
	s := &Doors{Engine: Engine{filepath.Join(t.TempDir(), "e")}}
	l, err := net.Listen("unix", s.Engine.Socket)
	must(t, err)
	server := &http.Server{Handler: e}
	go server.Serve(l)
	defer server.Close()
	opened := 0
	give := func(what string) func() (io.ReadCloser, error) {
		return func() (io.ReadCloser, error) { opened++; return io.NopCloser(strings.NewReader(what)), nil }
	}
	if err := s.Load(ctx, img, give("another")); err == nil || !strings.Contains(err.Error(), "didn't hold") {
		t.Error(err)
	}
	broken := errors.New("it can't be opened")
	if err := s.Load(ctx, img, func() (io.ReadCloser, error) { return nil, broken }); err != broken {
		t.Error(err)
	}
	must(t, s.Load(ctx, img, give(img)))
	must(t, s.Load(ctx, img, give(img)))
	if opened != 2 {
		t.Error(opened)
	}
	if err := s.Load(ctx, "alpine", give("alpine")); err == nil {
		t.Error("a name isn't a digest")
	}
	e.images[img] = "sha256:" + strings.Repeat("b", 64)
	if err := s.Load(ctx, img, give(img)); err == nil || opened != 2 {
		t.Error("another image counts: ", err, opened)
	}
	e.status = 500
	if err := s.Load(ctx, img, give(img)); err == nil || opened != 2 {
		t.Error(err, opened)
	}
}
