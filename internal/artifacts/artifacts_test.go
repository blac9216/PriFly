package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/storage"
)

// world is a storage, the accounting before it, and what the owner is told, under a controlled clock.
type world struct {
	mu       sync.Mutex
	start    time.Time
	objects  map[string][]byte
	fails    func(key string, at time.Duration) int // the status of a failed create, or 0
	sends    map[string]int
	starts   []time.Duration // of each reservation
	asked    []string        // what each one reserved
	open     int             // reservations that were not given back
	granting error
	pauses   []time.Duration
	told     []string // whose pause it was, and whether a round ran out
	tight    bool     // the first reservation has no room after all
}

func newWorld() (*world, *Uploads) {
	w := &world{start: time.Now(), objects: map[string][]byte{}, sends: map[string]int{}, fails: func(string, time.Duration) int { return 0 }}
	return w, w.uploads()
}

func (w *world) uploads() *Uploads { // as after a restart
	return &Uploads{Prefix: "a/", Grants: w,
		OnPause: func(digest string, why error, until time.Time) {
			w.pauses = append(w.pauses, time.Until(until))
			w.told = append(w.told, fmt.Sprint(digest, errors.Is(why, storage.ErrRanOut)))
		}}
}

type room struct {
	*world
	bytes         int64
	writes, reads int
}

func (w *world) Reserve(ctx context.Context, bytes int64, writes, reads int) (Reservation, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.granting != nil {
		return nil, w.granting
	}
	w.starts, w.asked = append(w.starts, time.Since(w.start)), append(w.asked, fmt.Sprint(bytes, " ", writes, " ", reads))
	w.open++
	if w.tight {
		w.tight, writes = false, 0
	}
	return &room{w, bytes, writes, reads}, nil
}

func (r *room) Release() { r.mu.Lock(); r.open--; r.mu.Unlock() }

func (r *room) Place(context.Context) (func(), error) { return func() {}, nil }

func (r *room) Send(ctx context.Context, q storage.Request) (storage.Answer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !q.Create {
		if r.reads--; r.reads < 0 {
			return storage.Answer{}, errors.New("no room for a read")
		}
		if b, ok := r.objects[q.Key]; ok {
			return storage.Answer{Status: 200, Body: b}, nil
		}
		return storage.Answer{Status: 404}, nil
	}
	r.writes, r.bytes = r.writes-1, r.bytes-int64(len(q.Body))
	if r.writes < 0 || r.bytes < 0 || q.MediaType == "" {
		return storage.Answer{}, errors.New("no room for a write, or no type")
	}
	r.sends[q.Key]++
	r.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	r.mu.Lock()
	if ctx.Err() != nil {
		return storage.Answer{Err: ctx.Err()}, nil
	}
	if s := r.fails(q.Key, time.Since(r.start)); s != 0 {
		return storage.Answer{Status: s}, nil
	}
	if _, ok := r.objects[q.Key]; ok {
		return storage.Answer{Status: 412}, nil
	}
	r.objects[q.Key] = q.Body
	return storage.Answer{Status: 200}, nil
}

func yes(context.Context) error { return nil }

func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestPutProvesWhatItStored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		body := []byte("evidence")
		for range 2 { // the second needs no request
			p, err := u.Put(t.Context(), "text/plain", body, yes)
			if err != nil || p.Digest != digest(body) || p.Size != 8 || p.Location != "r2:a/"+digest(body) {
				t.Errorf("got %+v, %v", p, err)
			}
		}
		if _, err := w.uploads().Put(t.Context(), "text/plain", body, yes); err != nil { // after a restart it is found there
			t.Error(err)
		}
		if w.sends["a/"+digest(body)] != 2 || !slices.Equal(w.asked, []string{"32 4 4", "32 4 4"}) || w.open != 0 {
			t.Errorf("sent %v, reserved %v, %d open", w.sends, w.asked, w.open)
		}
		if p, err := u.Put(t.Context(), "text/plain", nil, yes); err != nil || p.Size != 0 {
			t.Errorf("nothing at all: %+v, %v", p, err)
		}
		no := errors.New("not allowed")
		for _, b := range [][]byte{body, []byte("other")} { // also one that is stored already
			if _, err := u.Put(t.Context(), "x", b, func(context.Context) error { return no }); !errors.Is(err, no) || len(w.asked) != 3 {
				t.Errorf("a command that isn't allowed: %v, %v", err, w.asked)
			}
		}
		w.granting = errors.New("the grant is over")
		if _, err := u.Put(t.Context(), "x", []byte("other"), yes); !errors.Is(err, w.granting) || w.sends["a/"+digest([]byte("other"))] != 0 {
			t.Errorf("without a grant: %v", err)
		}
	})
}

func TestAnOutagePausesOnlyItsOwnArtifact(t *testing.T) {
	for _, outage := range []time.Duration{time.Minute, 5 * time.Minute, 20 * time.Minute} {
		synctest.Test(t, func(t *testing.T) {
			w, u := newWorld()
			bad, checks := []byte("bad"), 0
			w.fails = func(key string, at time.Duration) int {
				if key == "a/"+digest(bad) && at < outage {
					return 503
				}
				return 0
			}
			var done sync.WaitGroup
			for range 2 { // two commands with the same content share its pauses
				done.Go(func() {
					if _, err := u.Put(t.Context(), "x", bad, func(context.Context) error { checks++; return nil }); err != nil {
						t.Error(err)
					}
				})
			}
			time.Sleep(time.Second)
			if _, err := u.Put(t.Context(), "x", []byte("good"), yes); err != nil || time.Since(w.start) > 2*time.Second {
				t.Errorf("another command waited until %v: %v", time.Since(w.start), err)
			}
			done.Wait()
			for i, p := range w.pauses {
				if want := []time.Duration{30, 60, 120, 240, 300}[min(i, 4)] * time.Second; p != want {
					t.Errorf("pause %d took %v, want %v", i+1, p, want)
				}
				if w.told[i] != digest(bad)+"true" || w.asked[i+2] != "3 1 4" {
					t.Errorf("round %d reserved %q after %q", i+2, w.asked[i+2], w.told[i])
				}
				if gap := w.starts[i+2] - w.starts[i+1]; i > 0 && gap < p { // starts[1] is the good one's
					t.Errorf("round %d came %v after the one before", i+2, gap)
				}
			}
			if at := time.Since(w.start); at < outage || at > outage+6*time.Minute || w.sends["a/"+digest(bad)] != 4+len(w.pauses) || checks < 2*len(w.pauses) || w.open != 0 {
				t.Errorf("%v: done after %v, %d sends in %d rounds, %d checks, %d open", outage, at, w.sends["a/"+digest(bad)], len(w.pauses)+1, checks, w.open)
			}
		})
	}
}

func TestWhatEndsAnUpload(t *testing.T) {
	body := []byte("evidence")
	key := "a/" + digest(body)
	for there, want := range map[string]error{"": storage.ErrFinal, "evidencf": storage.ErrOtherBytes} {
		synctest.Test(t, func(t *testing.T) {
			w, u := newWorld()
			if w.fails = func(string, time.Duration) int { return 403 }; there != "" {
				w.fails, w.objects[key] = func(string, time.Duration) int { return 0 }, []byte(there)
			}
			if _, err := u.Put(t.Context(), "x", body, yes); !errors.Is(err, want) || w.sends[key] != 1 || string(w.objects[key]) != there {
				t.Errorf("%v after %d sends, stored %q", err, w.sends[key], w.objects[key])
			}
		})
	}
	synctest.Test(t, func(t *testing.T) { // a send that its reservation refuses is tried in another round
		w, u := newWorld()
		w.tight = true
		if _, err := u.Put(t.Context(), "x", body, yes); err != nil || w.sends[key] != 1 || len(w.asked) != 2 {
			t.Errorf("%v, reserved %v", err, w.asked)
		}
	})
	synctest.Test(t, func(t *testing.T) { // a long wait for room doesn't get around the check
		w, u := newWorld()
		asked := 0
		no := errors.New("withdrawn")
		if _, err := u.Put(t.Context(), "x", body, func(context.Context) error {
			if asked++; asked == 2 {
				return no
			}
			return nil
		}); !errors.Is(err, no) || w.sends[key] != 0 || w.open != 0 {
			t.Errorf("%v after %d sends, %d open", err, w.sends[key], w.open)
		}
	})
}
