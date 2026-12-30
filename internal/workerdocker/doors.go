//go:build linux

package workerdocker

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
)

var exact = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Socket is the name of an attempt's socket in the folder that it is given.
const Socket = "docker.sock"

// Doors has the doors of all attempts.
type Doors struct {
	Engine Engine
	Keep   *Keeper
	Given  string // the private folder that holds one folder for each attempt, which only that one gets

	mu   sync.Mutex
	open map[string]*Door

	images sync.Mutex // held while one is loaded
}

// Open makes the attempt's socket, unless it is open. It is repeated after a restart of this process.
func (s *Doors) Open(ctx context.Context, a Access) error {
	if a.User == 0 || slices.ContainsFunc(a.Images, func(i string) bool { return !exact.MatchString(i) }) {
		return fmt.Errorf("%+v: it needs a user of its own, and each image its digest", a)
	}
	engine, err := s.Engine.ID(ctx)
	if err != nil {
		return err
	}
	return s.begin(&Door{Access: a, engine: s.Engine, keep: s.Keep, id: engine})
}

func (s *Doors) begin(d *Door) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open[d.Attempt] != nil {
		return nil
	}
	path := filepath.Join(s.Given, d.Attempt, Socket)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o666); err != nil { // whose connection it is, is asked for each one
		l.Close()
		return err
	}
	if s.open == nil {
		s.open = map[string]*Door{}
	}
	s.open[d.Attempt] = d
	d.serve(l)
	return nil
}

// Load proves that the engine has the image with this digest. If it doesn't yet, it gets the archive that open opens.
// That takes as long as ctx allows.
func (s *Doors) Load(ctx context.Context, digest string, open func() (io.ReadCloser, error)) error {
	if !exact.MatchString(digest) {
		return fmt.Errorf("%q is not the digest of an image", digest)
	}
	s.images.Lock()
	defer s.images.Unlock()
	has := func() error {
		var got struct{ ID string }
		err := s.Engine.call(ctx, "GET", "/images/"+digest+"/json", nil, nil, &got)
		if err == nil && got.ID != digest {
			err = fmt.Errorf("the Workers' engine has %q for %s", got.ID, digest)
		}
		return err
	}
	if err := has(); !gone(err) {
		return err
	}
	archive, err := open()
	if err != nil {
		return err
	}
	defer archive.Close()
	r, err := http.NewRequestWithContext(ctx, "POST", "http://engine"+api+"/images/load?quiet=1", archive)
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/x-tar")
	got, err := s.Engine.transport().RoundTrip(r)
	if err != nil {
		return err
	}
	defer got.Body.Close()
	b, err := io.ReadAll(io.LimitReader(got.Body, 1<<20))
	if err != nil {
		return err
	} else if got.StatusCode != http.StatusOK {
		return answered{got.StatusCode, b}
	}
	if err := has(); err != nil {
		return fmt.Errorf("the archive didn't hold %s: %w", digest, err)
	}
	return nil
}
