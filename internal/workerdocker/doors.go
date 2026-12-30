//go:build linux

package workerdocker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sync"
)

var exact = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Doors has the doors of all attempts.
type Doors struct {
	Engine Engine

	images sync.Mutex // held while one is loaded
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
