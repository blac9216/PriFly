//go:build linux

package workerdocker

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// An image is loaded once, and only what the engine says it has then counts.
func TestLoad(t *testing.T) {
	e := &engine{images: map[string]string{}}
	s := &Doors{Engine: listen(t, e)}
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
	e.change(func() { e.images[img] = "sha256:" + strings.Repeat("b", 64) })
	if err := s.Load(ctx, img, give(img)); err == nil || opened != 2 {
		t.Error("another image counts: ", err, opened)
	}
	e.change(func() { e.refuse = map[string]int{"GET /images": 500} })
	if err := s.Load(ctx, img, give(img)); err == nil || opened != 2 {
		t.Error(err, opened)
	}
}
