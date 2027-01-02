//go:build linux

package workerdocker

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

var exact = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Socket is the name of an attempt's socket in the folder that it is given.
const Socket = "docker.sock"

// Doors has the doors of all attempts.
type Doors struct {
	Engine Engine
	Keep   *Keeper
	Given  string // the private folder that holds one folder for each attempt, which only that one gets

	mu    sync.Mutex
	open  map[string]*Door
	state *state               // nil until it is read
	tried map[string]time.Time // by attempt: when this process last tried in vain to prove its cleanup

	images sync.Mutex // held while one is loaded, and while those that nobody keeps are taken away
}

// Open makes the attempt's socket, unless it is open. It is repeated after a restart of this process.
func (s *Doors) Open(ctx context.Context, a Access) error {
	if a.User == 0 || slices.ContainsFunc(a.Images, func(i string) bool { return !exact.MatchString(i) }) {
		return fmt.Errorf("%+v: it needs a user of its own, and each image its digest", a)
	}
	s.mu.Lock()
	open := s.open[a.Attempt] != nil
	s.mu.Unlock()
	if open {
		return nil // it is asked for often, and the engine only once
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
	} else if err := s.clean(); err != nil {
		return err
	} else if err := s.use(d.Attempt, d.id); err != nil {
		return err
	}
	d.clean = s.Clean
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

// Retire proves that nothing of an attempt that is over is left on the engine, and takes away what is. After an error the
// attempt can't be ended, and Retire is called again. New Docker work waits
// only if the engine didn't prove it. Saving waits for the storage as long as ctx allows.
func (s *Doors) Retire(ctx context.Context, attempt string) error {
	s.mu.Lock()
	door := s.open[attempt]
	delete(s.open, attempt)
	s.mu.Unlock()
	if door != nil {
		door.shut()
	}
	all, err := s.Keep.Live(ctx)
	if err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(c Container) bool { return c.Attempt.ID != attempt })
	for _, c := range all { // without an ID it is found by its label
		if err == nil && c.Container != "" {
			err = s.Engine.rid(ctx, "containers", c.Container)
		}
	}
	if err == nil {
		err = s.sweep(ctx, attempt, nil)
	}
	if err := s.proved(attempt, err); err != nil {
		return err
	}
	for _, c := range all { // only now: until then the records say what has to go
		if _, err := s.Keep.Step(ctx, c, "RETIRED", ""); err != nil {
			return fmt.Errorf("nothing of %s is left on the Workers' engine, and only saving that is missing: %w", attempt, err)
		}
	}
	return nil
}

// Held says which attempts aren't ended, and what the launch of each keeps.
type Held func() (map[string][]string, error)

// sweep takes away what has the attempt's label, until the engine says that there is none. Without an attempt that is
// what belongs to none that is held.
func (s *Doors) sweep(ctx context.Context, attempt string, held Held) error {
	for _, path := range []string{"/containers/json", "/networks", "/volumes"} {
		kind := strings.Split(path, "/")[1]
		for again := range 2 {
			found, err := s.Engine.list(ctx, path, attempt)
			var stay map[string][]string
			if err == nil && held != nil {
				stay, err = held() // only now: whoever made something was held before
			}
			for id, whose := range found {
				if _, stays := stay[whose]; stays || err != nil {
					continue
				} else if again == 1 {
					err = fmt.Errorf("the Workers' engine still has %s/%s", kind, id)
				} else {
					err = s.Engine.rid(ctx, kind, id)
				}
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// Settle takes away what belongs to no attempt that is held: what a create left that ended late, and images. An image is
// loaded only after the launch that keeps it is saved. While one is loaded, the images wait for a later call.
func (s *Doors) Settle(ctx context.Context, held Held) error {
	if err := s.sweep(ctx, "", held); err != nil {
		return err
	}
	if !s.images.TryLock() {
		return nil // one is loaded, which can take long. The next time sees to the images
	}
	defer s.images.Unlock()
	var images []thing
	err := s.Engine.call(ctx, "GET", "/images/json", url.Values{"all": {"1"}}, nil, &images)
	if err != nil {
		return err
	}
	all, err := held()
	if err == nil && len(all) == 0 {
		err = s.anew()
	}
	kept := slices.Concat(slices.Collect(maps.Values(all))...)
	for _, i := range images {
		if err == nil && !slices.Contains(kept, Image+i.ID) {
			err = s.Engine.rid(ctx, "images", i.ID)
		}
	}
	return err
}

// Load proves that the engine has the image with this digest. If it doesn't yet, it gets the archive that open opens.
// That takes as long as ctx allows.
func (s *Doors) Load(ctx context.Context, digest string, open func() (io.ReadCloser, error)) error {
	if !exact.MatchString(digest) {
		return fmt.Errorf("%q is not the digest of an image", digest)
	}
	for !s.images.TryLock() {
		if time.Sleep(20 * time.Millisecond); ctx.Err() != nil {
			return ctx.Err()
		}
	}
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
