package r2transport

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestTwoPlaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, start := NewPlaces(), time.Now()
		var under, most atomic.Int32
		var done sync.WaitGroup
		for range 5 {
			done.Go(func() {
				leave, err := p.Place(t.Context())
				if err != nil {
					t.Error(err)
					return
				}
				defer leave()
				defer leave() // which gives back nobody else's
				if n := under.Add(1); n > most.Load() {
					most.Store(n)
				}
				time.Sleep(time.Second)
				under.Add(-1)
			})
		}
		done.Wait()
		if most.Load() != 2 || time.Since(start) != 3*time.Second || len(p.free) != 0 {
			t.Errorf("%d at a time, after %v, %d taken", most.Load(), time.Since(start), len(p.free))
		}
		p.Place(t.Context())
		p.Place(t.Context())
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := p.Place(ctx); !errors.Is(err, context.DeadlineExceeded) || len(p.free) != 2 {
			t.Errorf("gave up waiting: %v, %d taken", err, len(p.free))
		}
	})
}

func TestAThirdWriteIsRefusedAtOnce(t *testing.T) {
	p := NewPlaces()
	one, err := p.Enter(true)
	_, err2 := p.Enter(true)
	read, err4 := p.Enter(false)
	read() // which gives back no write's
	if _, err3 := p.Enter(true); err != nil || err2 != nil || !errors.Is(err3, ErrNoPlace) || err4 != nil {
		t.Fatalf("%v, %v, %v, %v", err, err2, err3, err4)
	}
	one()
	one()
	if _, err := p.Enter(true); err != nil {
		t.Errorf("after one ended: %v", err)
	}
	if _, err := p.Enter(true); !errors.Is(err, ErrNoPlace) {
		t.Errorf("one that ended twice left two places: %v", err)
	}
}
