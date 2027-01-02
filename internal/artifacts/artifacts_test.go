package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	types    []string        // each new one that a create had
	starts   []time.Duration // of each reservation
	asked    []string        // what each one reserved
	open     int             // reservations that were not given back
	granting error
	pauses   []time.Duration
	told     []string // whose pause it was, and whether a round ran out
	holds    []Hold
	named    bool  // by published state
	blind    error // published state can't be read
	writing  int
	most     int // creates at one time
	places   chan struct{}
	noPlace  error         // of every wait but the first
	lost     int           // so many answers don't come, though the write arrived
	takes    time.Duration // each write, or 100 ms
	waits    time.Duration // for room
	asks     time.Duration // the accounting, about each send
	tight    bool          // the first reservation has no room after all
	reads    func(storage.Request) storage.Answer
}

func newWorld() (*world, *Uploads) {
	w := &world{start: time.Now(), places: make(chan struct{}, 2), objects: map[string][]byte{}, sends: map[string]int{}, fails: func(string, time.Duration) int { return 0 }}
	return w, w.uploads()
}

func (w *world) uploads() *Uploads { // as after a restart
	return &Uploads{Prefix: "a/", Grants: w,
		Named: func(_ context.Context, of string) (bool, error) {
			if w.blind == ErrNoDecision { // it hangs, and then says something after all
				time.Sleep(time.Hour)
				return true, nil
			}
			return w.named && w.sends["a/"+of] > 0, w.blind
		},
		OnHold: func(h Hold) { w.holds = append(w.holds, h) },
		OnPause: func(digest string, why error, until time.Time) {
			if time.Until(until) <= 0 { // it is held, or goes on
				return
			}
			w.mu.Lock() // several commands may tell it at once
			defer w.mu.Unlock()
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
	if err := pass(ctx, w.waits); err != nil {
		return nil, err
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

// pass takes so long, or until ctx ends.
func pass(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
	return ctx.Err()
}

func (r *room) Release() { // nothing may be sent with it any more
	r.mu.Lock()
	defer r.mu.Unlock()
	r.open, r.writes, r.reads = r.open-1, 0, 0
}

// Place gives two places to all writers, as the transport does (#68).
func (r *room) Place(ctx context.Context) (func(), error) {
	if r.noPlace != nil && len(r.sends) > 0 {
		return nil, r.noPlace
	}
	select {
	case r.places <- struct{}{}:
		return func() { <-r.places }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *room) Send(ctx context.Context, q storage.Request) (storage.Answer, error) {
	if err := pass(ctx, r.asks); err != nil {
		return storage.Answer{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !q.Create {
		if r.reads--; r.reads < 0 {
			return storage.Answer{}, errors.New("no room for a read")
		}
		if r.world.reads != nil {
			return r.world.reads(q), nil
		} else if b, ok := r.objects[q.Key]; ok {
			return storage.Answer{Status: 200, Body: b}, nil
		}
		return storage.Answer{Status: 404}, nil
	}
	r.writes, r.bytes = r.writes-1, r.bytes-int64(len(q.Body))
	if r.writes < 0 || r.bytes < 0 || q.MediaType == "" {
		return storage.Answer{}, errors.New("no room for a write, or no type")
	}
	r.sends[q.Key]++
	if !slices.Contains(r.types, q.MediaType) {
		r.types = append(r.types, q.MediaType)
	}
	r.writing++
	r.most = max(r.most, r.writing)
	d := max(r.takes, 100*time.Millisecond)
	r.mu.Unlock()
	err := pass(ctx, d)
	r.mu.Lock()
	r.writing--
	if err != nil {
		return storage.Answer{Err: err}, nil
	}
	if s := r.fails(q.Key, time.Since(r.start)); s != 0 {
		return storage.Answer{Status: s}, nil
	}
	if _, ok := r.objects[q.Key]; ok {
		return storage.Answer{Status: 412}, nil
	}
	r.objects[q.Key] = q.Body
	if r.lost--; r.lost >= 0 {
		return storage.Answer{Err: errors.New("lost")}, nil
	}
	return storage.Answer{Status: 200}, nil
}

func yes(context.Context) error { return nil }

func later(d time.Duration) { time.Sleep(d); synctest.Wait() }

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
		if _, err := u.Put(t.Context(), "x", make([]byte, 128<<20+1), yes); err == nil || len(w.asked) != 3 {
			t.Errorf("too large: %v, %v", err, w.asked)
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
			var ends [2]time.Duration
			for i := range 2 { // two commands with the same content share its pauses, also if one comes in the middle of one
				done.Go(func() {
					time.Sleep(time.Duration(i) * 20 * time.Second)
					if _, err := u.Put(t.Context(), "x", bad, func(context.Context) error { checks++; return nil }); err != nil {
						t.Error(err)
					}
					ends[i] = time.Since(w.start)
				})
			}
			time.Sleep(time.Second)
			if _, err := u.Put(t.Context(), "x", []byte("good"), yes); err != nil || time.Since(w.start) > 2*time.Second {
				t.Errorf("another command waited until %v: %v", time.Since(w.start), err)
			}
			done.Wait()
			if ends[0] != ends[1] {
				t.Errorf("%v: one ended after %v, the other after %v", outage, ends[0], ends[1])
			}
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

func TestAnArtifactIsHeldAtItsTotal(t *testing.T) {
	for mib, c := range map[int]struct{ first, rounds int }{0: {4, 13}, 1: {4, 13}, 33: {3, 14}, 64: {2, 15}, 128: {1, 16}} {
		synctest.Test(t, func(t *testing.T) {
			w, u := newWorld()
			body := make([]byte, mib<<20)
			name := digest(body)
			key := "a/" + name
			w.fails = func(string, time.Duration) int { return 503 }
			var done sync.WaitGroup
			var results [3]error
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			for i, c := range []context.Context{ctx, t.Context(), t.Context()} {
				done.Go(func() { _, results[i] = u.Put(c, "x", body, yes) })
			}
			for n := range 3 { // twice the owner allows another total in vain
				later(3 * time.Hour)
				if h := w.holds; w.sends[key] != 16*(n+1) || len(w.asked) != c.rounds+16*n || len(h) != n+1 || !errors.Is(h[n].Why, ErrTotal) ||
					!errors.Is(h[n].Why, storage.ErrRanOut) || h[n].Sends != 16*(n+1) || h[n].Damaged || h[n].Digest != name {
					t.Fatalf("%d MiB: %d sends, reserved %q, holds %+v", mib, w.sends[key], w.asked, h)
				}
				if n == 2 {
					w.fails = func(string, time.Duration) int { return 0 }
					cancel() // one command is cancelled: the others stay held
					later(time.Hour)
					if results != [3]error{context.Canceled} || w.sends[key] != 48 {
						t.Errorf("%d MiB: %v after %d sends", mib, results, w.sends[key])
					}
				}
				if err := u.Allow(name); err != nil || u.Allow(name) == nil {
					t.Errorf("allowed what isn't held, or %v", err)
				}
			}
			done.Wait()
			if want := fmt.Sprint(c.first*mib<<20, " ", c.first, " 4"); w.asked[0] != want || w.asked[1] != fmt.Sprint(mib<<20, " 1 4") || w.pauses[len(w.pauses)-1] != 5*time.Minute {
				t.Errorf("%d MiB: reserved %q, paused %v", mib, w.asked, w.pauses)
			}
			if results != [3]error{context.Canceled} || w.sends[key] != 49 || w.open != 0 {
				t.Errorf("%d MiB: %v after %d sends, %d open", mib, results, w.sends[key], w.open)
			}
		})
	}
}

// Sixteen commands with the same content leave, each in the middle of a send. The next one waits as usual, or for the owner.
func TestCommandsThatLeaveDontResetTheTotal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		for i := range 16 {
			pause := []time.Duration{0, 30, 60, 120, 240, 300}[min(i, 5)] * time.Second
			ctx, cancel := context.WithTimeout(t.Context(), pause+50*time.Millisecond)
			if _, err := u.Put(ctx, "x", []byte("body"), yes); !errors.Is(err, context.DeadlineExceeded) || len(w.starts) != i+1 || i > 0 && w.starts[i]-w.starts[i-1] != pause+50*time.Millisecond {
				t.Errorf("command %d: %v, rounds at %v", i+1, err, w.starts)
			}
			cancel()
		}
		if len(w.holds) != 1 || !errors.Is(w.holds[0].Why, ErrTotal) || w.holds[0].Sends != 16 {
			t.Errorf("holds %+v", w.holds)
		}
	})
}

// The first send gets a final answer, and the owner says yes as soon as they are told. That is worth 16 sends, not more.
func TestAnotherTotalAfterAnEarlyHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		w.fails = func(string, time.Duration) int { return []int{403, 503}[min(len(w.holds), 1)] }
		u.OnHold = func(h Hold) {
			if w.holds = append(w.holds, h); len(w.holds) == 1 {
				if err := u.Allow(h.Digest); err != nil {
					t.Error(err)
				}
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Hour)
		defer cancel()
		_, err := u.Put(ctx, "x", []byte("body"), yes)
		if h := w.holds; !errors.Is(err, context.DeadlineExceeded) || len(h) != 2 || h[0].Sends != 1 || h[1].Sends != 17 || !errors.Is(h[1].Why, ErrTotal) || w.sends["a/"+digest([]byte("body"))] != 17 {
			t.Errorf("%v after %v, holds %+v", err, w.sends, h)
		}
	})
}

func TestARestartForgetsTheTotalAndKeepsAPublishedHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		body := []byte("evidence")
		key := "a/" + digest(body)
		w.fails = func(string, time.Duration) int { return 503 }
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
		defer cancel()
		if _, err := u.Put(ctx, "x", body, yes); !errors.Is(err, context.DeadlineExceeded) || w.sends[key] != 9 || w.holds != nil {
			t.Errorf("%v after %d sends, holds %v", err, w.sends[key], w.holds)
		}
		ctx, cancel = context.WithTimeout(t.Context(), 3*time.Hour)
		defer cancel()
		if _, err := w.uploads().Put(ctx, "x", body, yes); !errors.Is(err, context.DeadlineExceeded) || w.sends[key] != 9+16 || len(w.holds) != 1 {
			t.Errorf("%v after %d sends, holds %v", err, w.sends[key], w.holds)
		}
		u = w.uploads()
		u.KeepHeld(digest(body), errors.New("it was held")) // its Attention was published
		w.fails = func(string, time.Duration) int { return 0 }
		var done sync.WaitGroup
		for range 2 {
			done.Go(func() {
				if _, err := u.Put(t.Context(), "x", body, yes); err != nil {
					t.Error(err)
				}
			})
		}
		later(time.Hour)
		if w.sends[key] != 9+16 || len(w.holds) != 1 {
			t.Errorf("a restart lifted a published hold, or told it again: %d sends, holds %v", w.sends[key], w.holds)
		}
		if err := u.Allow(digest(body)); err != nil {
			t.Error(err)
		}
		done.Wait()
	})
}

func TestWhatEndsOrHoldsAnUpload(t *testing.T) {
	body := []byte("evidence")
	key := "a/" + digest(body)
	blind := errors.New("unreadable")
	for name, c := range map[string]struct {
		status  int
		there   string
		named   bool
		blind   error
		why     error
		damaged bool
	}{
		"a refused credential":          {401, "", false, nil, storage.ErrFinal, false},
		"refused, though it is named":   {403, "", true, blind, storage.ErrFinal, false},
		"other bytes":                   {0, "evidencf", false, nil, storage.ErrOtherBytes, false},
		"other bytes, and it is named":  {0, "evidencf", true, nil, storage.ErrOtherBytes, true},
		"other bytes, and nobody knows": {0, "evidencf", false, blind, storage.ErrOtherBytes, false},
		"other bytes, and no answer":    {0, "evidencf", false, ErrNoDecision, storage.ErrOtherBytes, false},
	} {
		synctest.Test(t, func(t *testing.T) {
			w, u := newWorld()
			w.named, w.blind, w.fails = c.named, c.blind, func(string, time.Duration) int { return c.status }
			if c.there != "" {
				w.objects[key] = []byte(c.there)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 24*time.Hour)
			defer cancel()
			if _, err := u.Put(ctx, "x", body, yes); !errors.Is(err, context.DeadlineExceeded) || w.sends[key] != 1 || string(w.objects[key]) != c.there || len(w.holds) != 1 {
				t.Fatalf("%s: %v after %d sends, stored %q, holds %+v", name, err, w.sends[key], w.objects[key], w.holds)
			}
			h, unknown := w.holds[0], c.blind
			if c.why == storage.ErrFinal { // then nobody asks
				unknown = nil
			}
			if !errors.Is(h.Why, c.why) || errors.Is(h.Why, ErrTotal) || h.Sends != 1 || h.Damaged != c.damaged || h.Unknown != unknown {
				t.Errorf("%s: %+v", name, h)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) { // its authority is withdrawn during a pause
		w, u := newWorld()
		w.fails = func(string, time.Duration) int { return 503 }
		no := errors.New("withdrawn")
		_, err := u.Put(t.Context(), "x", body, func(context.Context) error {
			if time.Since(w.start) > 20*time.Second {
				return no
			}
			return nil
		})
		if !errors.Is(err, no) || w.sends[key] != 4 || w.open != 0 {
			t.Errorf("%v after %d sends", err, w.sends[key])
		}
	})
	synctest.Test(t, func(t *testing.T) { // giving up doesn't wait for the pause's end
		w, u := newWorld()
		w.fails = func(string, time.Duration) int { return 503 }
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		if _, err := u.Put(ctx, "x", body, yes); !errors.Is(err, context.DeadlineExceeded) || time.Since(w.start) != 20*time.Second {
			t.Errorf("%v after %v", err, time.Since(w.start))
		}
	})
	synctest.Test(t, func(t *testing.T) { // a send that its reservation refuses is tried in another round
		w, u := newWorld()
		w.tight = true
		if _, err := u.Put(t.Context(), "x", body, yes); err != nil || w.sends[key] != 1 || len(w.asked) != 2 || w.holds != nil {
			t.Errorf("%v, reserved %v", err, w.asked)
		}
	})
	for name, set := range map[string]func(*world){
		"for room":           func(w *world) { w.waits = time.Hour },
		"for the accounting": func(w *world) { w.asks = time.Hour },
	} {
		synctest.Test(t, func(t *testing.T) { // giving up in a wait ends it at once, also behind another command's round
			w, u := newWorld()
			set(w)
			var done sync.WaitGroup
			for i := range 2 {
				done.Go(func() {
					ctx, cancel := context.WithTimeout(t.Context(), time.Duration(20-10*i)*time.Second)
					defer cancel()
					time.Sleep(time.Duration(i))
					if _, err := u.Put(ctx, "x", body, yes); !errors.Is(err, context.DeadlineExceeded) || time.Since(w.start) != time.Duration(20-10*i)*time.Second {
						t.Errorf("%s: %v after %v", name, err, time.Since(w.start))
					}
				})
			}
			done.Wait()
			w.waits, w.asks = 0, 0 // nothing was sent, so the next has the first round, at once
			if _, err := u.Put(t.Context(), "x", body, yes); err != nil || w.asked[len(w.asked)-1] != "32 4 4" || time.Since(w.start) > 21*time.Second {
				t.Errorf("%s: the next: %v after %v, reserved %q", name, err, time.Since(w.start), w.asked)
			}
			if w.open != 0 || w.told != nil || w.sends[key] != 1 {
				t.Errorf("%s: %d open, told %q, sent %v", name, w.open, w.told, w.sends)
			}
		})
	}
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

// Other bytes are found after 100 ms, and published state never says whether they matter. The owner is told in time.
func TestAHoldWaitsTwoSecondsForPublishedState(t *testing.T) {
	for leaves, after := range map[time.Duration]time.Duration{time.Hour: 2100 * time.Millisecond, time.Second: time.Second} {
		synctest.Test(t, func(t *testing.T) {
			w, u := newWorld()
			name := digest([]byte("body"))
			w.objects["a/"+name] = []byte("other")
			u.Named = func(context.Context, string) (bool, error) { time.Sleep(time.Hour); return true, nil }
			told := time.Duration(0)
			u.OnHold = func(h Hold) { w.holds, told = append(w.holds, h), time.Since(w.start) }
			ctx, cancel := context.WithTimeout(t.Context(), leaves)
			defer cancel()
			go func() { _, _ = u.Put(ctx, "x", []byte("body"), yes) }()
			if later(after); told != after || w.holds[0].Damaged || w.holds[0].Unknown == nil || len(w.places)+w.open+len(u.of(name).turn) != 0 {
				t.Errorf("a command that leaves after %v: told after %v of %+v, %d places taken, %d open", leaves, told, w.holds, len(w.places), w.open)
			}
			time.Sleep(time.Hour) // until the question ends
		})
	}
}

// Every write asks for a place, and one that waits to be sent again holds none.
func TestEveryWriteTakesAPlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		w.fails = func(key string, at time.Duration) int { // the first two wait to be sent again, and hold no slot then
			if at < 150*time.Millisecond {
				return 503
			}
			return 0
		}
		var done sync.WaitGroup
		for i := range 6 {
			done.Go(func() {
				if _, err := u.Put(t.Context(), "x", fmt.Append(nil, i), yes); err != nil {
					t.Error(err)
				}
			})
		}
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		w.mu.Lock()
		if len(w.objects) != 4 {
			t.Errorf("%d stored while two wait", len(w.objects))
		}
		w.mu.Unlock()
		done.Wait()
		if w.most != 2 {
			t.Errorf("%d writes at a time", w.most)
		}
	})
}

// Two slow uploads take both places. A third one's round keeps its times, and its command is asked again.
func TestAnUploadWaitsForItsPlace(t *testing.T) {
	for name, c := range map[string]struct {
		withdrawn time.Duration
		sends     int
	}{"given up in its round": {time.Hour, 2}, "withdrawn while it waits": {15 * time.Second, 0}} {
		synctest.Test(t, func(t *testing.T) {
			w, u := newWorld()
			w.takes = 20 * time.Second
			body, no := []byte("third"), errors.New("withdrawn")
			w.fails = func(key string, _ time.Duration) int {
				if key == "a/"+digest(body) {
					return 503
				}
				return 0
			}
			for i := range 2 {
				go func() { _, _ = u.Put(t.Context(), "x", fmt.Append(nil, i), yes) }()
			}
			synctest.Wait()
			go func() {
				time.Sleep(19 * time.Second)
				w.mu.Lock()
				w.takes = 0
				w.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 22500*time.Millisecond)
			defer cancel()
			_, err := u.Put(ctx, "x", body, func(context.Context) error {
				if time.Since(w.start) > c.withdrawn {
					return no
				}
				return nil
			})
			synctest.Wait()
			if errors.Is(err, no) != (c.sends == 0) || w.sends["a/"+digest(body)] != c.sends || w.open != 0 {
				t.Errorf("%s: %v after %d sends, %d open", name, err, w.sends["a/"+digest(body)], w.open)
			}
			w.fails = func(string, time.Duration) int { return 0 }
			at := time.Now() // another command with the same content
			if _, err := u.Put(t.Context(), "x", body, yes); err != nil || (time.Since(at) > 10*time.Second) != (c.sends > 0) || c.sends == 0 && w.asked[3] != "20 4 4" || len(w.places) != 0 {
				t.Errorf("%s: the next came after %v: %v, reserved %v", name, time.Since(at), err, w.asked)
			}
		})
	}
}

// The third question comes late in its round, behind two other writes. The round's time ends before the question's.
func TestARoundCanEndDuringAQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, u := newWorld()
		w.fails = func(string, time.Duration) int { return []int{503, 0}[min(len(w.pauses), 1)] }
		for range 2 {
			time.AfterFunc(500*time.Millisecond, func() { w.places <- struct{}{} })
			time.AfterFunc(9*time.Second, func() { <-w.places })
		}
		var asked atomic.Int32 // a question that was given up can still run at the next one
		_, err := u.Put(t.Context(), "x", []byte("body"), func(ctx context.Context) error {
			if asked.Add(1) == 3 {
				<-ctx.Done()
			}
			return ctx.Err()
		})
		if err != nil || len(w.pauses) != 1 || w.sends["a/"+digest([]byte("body"))] != 2 || len(w.places) != 0 {
			t.Errorf("%v after %v, %d places taken", err, w.sends, len(w.places))
		}
	})
}

// Two commands are asked whether they are still allowed, and don't say. Nobody else waits for them longer than 2 s.
func TestAQuestionHasTwoSeconds(t *testing.T) {
	for name, c := range map[string]struct {
		hang func(context.Context) error
		took time.Duration
		want error
	}{
		"heeds its context": {func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, 2 * time.Second, ErrNoDecision},
		"refuses too late":  {func(context.Context) error { time.Sleep(time.Hour); return errors.New("no") }, 2 * time.Second, ErrNoDecision},
		"allows it late":    {func(context.Context) error { time.Sleep(3 * time.Second); return nil }, 2 * time.Second, ErrNoDecision},
		"is left alone":     {func(context.Context) error { time.Sleep(time.Hour); return nil }, time.Second, context.Canceled},
		"panics":            {func(context.Context) error { panic("x") }, 0, nil},
	} {
		for hangs := range 3 { // before the round, before the first send, and before the second
			synctest.Test(t, func(t *testing.T) {
				w, u := newWorld()
				third, sends := []byte("third"), hangs/2
				told, one := u.OnPause, sync.Mutex{}
				u.OnPause = func(digest string, why error, until time.Time) { // the next command waits for a round that has sent
					one.Lock()
					defer one.Unlock()
					if told(digest, why, until); !strings.HasPrefix(why.Error(), "the command that sent it has ended: ") || time.Until(until) != firstPause {
						t.Errorf("%s at question %d: a pause of %v: %v", name, hangs+1, time.Until(until), why)
					}
				}
				w.fails = func(key string, _ time.Duration) int { return map[bool]int{false: 503}[key == "a/"+digest(third)] }
				var done sync.WaitGroup
				for i := range 2 {
					done.Go(func() {
						ctx, leave := context.WithCancel(t.Context())
						defer leave()
						var asked, from atomic.Int64
						_, err := u.Put(ctx, "x", fmt.Append(nil, i), func(ctx context.Context) error {
							if _, limited := ctx.Deadline(); asked.Add(1) <= int64(hangs) || !limited {
								return nil
							}
							if from.Store(int64(time.Since(w.start))); c.want == context.Canceled {
								time.AfterFunc(c.took, leave)
							}
							return c.hang(ctx)
						})
						if took := time.Since(w.start) - time.Duration(from.Load()); err == nil || c.want != nil && !errors.Is(err, c.want) || took != c.took || asked.Load() != int64(hangs)+1 {
							t.Errorf("%s at question %d: %v after %v", name, hangs+1, err, took)
						}
					})
				}
				synctest.Wait()
				leave, err := (&room{world: w}).Place(t.Context()) // another client's write
				leave()
				if _, err2 := u.Put(t.Context(), "x", third, yes); err != nil || err2 != nil || time.Since(w.start) > c.took+200*time.Millisecond {
					t.Errorf("%s at question %d: the others after %v: %v, %v", name, hangs+1, time.Since(w.start), err, err2)
				}
				if done.Wait(); len(w.places)+w.open != 0 || len(w.told) != 2*sends {
					t.Errorf("%s at question %d: %d places taken, %d open, told %v", name, hangs+1, len(w.places), w.open, w.told)
				}
				w.fails = func(string, time.Duration) int { return 0 }
				for i := range 2 {
					key, at := "a/"+digest(fmt.Append(nil, i)), time.Now()
					if _, err := u.Put(t.Context(), "x", fmt.Append(nil, i), yes); err != nil || w.sends[key] != sends+1 || i == 0 && (time.Since(at) < time.Second) != (sends == 0) || sends == 0 && w.asked[len(w.asked)-1] != "4 4 4" {
						t.Errorf("%s at question %d: the next: %v after %v, reserved %q", name, hangs+1, err, time.Since(at), w.asked)
					}
				}
				time.Sleep(time.Hour) // until the questions end
			})
		}
	}
}

// The first send arrived, its answer was lost, and the second never starts. Nobody may take that for "not stored".
func TestAnErrorBetweenTwoSendsSaysNothingOfTheFirst(t *testing.T) {
	for _, place := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			w, u := newWorld()
			no, body, asked := fmt.Errorf("no: %w, %w", storage.ErrRanOut, storage.ErrFinal), []byte("body"), 0 // also if it looks like the storage's
			w.lost = 1
			if place {
				w.noPlace = no
			}
			_, err := u.Put(t.Context(), "x", body, func(context.Context) error {
				if asked++; asked == 3 && !place {
					return no
				}
				return nil
			})
			key := "a/" + digest(body)
			if err != no || w.sends[key] != 1 || w.holds != nil {
				t.Errorf("%v after %d sends", err, w.sends[key])
			}
			w.noPlace = nil
			if _, err := u.Put(t.Context(), "x", body, yes); err != nil || w.sends[key] != 2 || time.Since(w.start) < 30*time.Second || len(w.places) != 0 || w.open != 0 {
				t.Errorf("another command: %v after %d sends and %v", err, w.sends[key], time.Since(w.start))
			}
		})
	}
}

func TestAnArtifactIsReadWholeOrNotAtAll(t *testing.T) {
	for name, c := range map[string]struct {
		body                      string
		status, size, fails, sent int
		err                       error
	}{
		"a brief failure":     {"evidence", 200, 8, 2, 3, nil},
		"a byte changed":      {"evidencE", 200, 8, 0, 1, storage.ErrOtherBytes},
		"one more":            {"evidence!", 200, 8, 0, 1, storage.ErrOtherBytes},
		"one less":            {"evidenc", 200, 8, 0, 1, storage.ErrOtherBytes},
		"another size stated": {"evidence", 200, 9, 0, 1, storage.ErrOtherBytes},
		"below zero":          {"evidence", 200, -1, 0, 0, storage.ErrOtherBytes},
		"no possible size":    {"evidence", 200, math.MaxInt, 0, 0, storage.ErrOtherBytes},
		"nothing there":       {"", 404, 8, 0, 1, storage.ErrMissing},
		"away":                {"evidence", 200, 8, 99, storage.Sends, storage.ErrRanOut},
		"refused":             {"", 403, 8, 0, 1, storage.ErrFinal},
	} {
		synctest.Test(t, func(t *testing.T) {
			w, _ := newWorld()
			sent, of := 0, digest([]byte("evidence"))
			w.reads = func(q storage.Request) storage.Answer {
				if sent++; q.Key != "a/"+of || q.Limit != int64(c.size)+1 || w.asked[0] != "0 0 4" {
					t.Errorf("%s: asked %+v, reserved %v", name, q, w.asked)
				}
				if sent <= c.fails {
					return storage.Answer{Status: 503}
				}
				return storage.Answer{Status: c.status, Body: []byte(c.body)}
			}
			b, err := Read(t.Context(), w, "a/", of, int64(c.size))
			ends := errors.Is(err, storage.ErrOtherBytes) || errors.Is(err, storage.ErrMissing)
			if !errors.Is(err, c.err) || ends != (c.err == storage.ErrOtherBytes || c.err == storage.ErrMissing) || (err == nil) != (string(b) == "evidence") || sent != c.sent || w.open != 0 {
				t.Errorf("%s: %q, %v, sent %d times, %d open", name, b, err, sent, w.open)
			}
			w.granting = errors.New("the grant is over")
			if _, err := Read(t.Context(), w, "a/", of, 8); err != w.granting {
				t.Errorf("without a grant: %v", err)
			}
		})
	}
}
