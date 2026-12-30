package r2transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/storage"
)

func TestAnUploadWaitsForAGrant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &Meter{}
		u := Uploads{&Transport{}, m, "factory"}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if _, err := u.Reserve(ctx, 1, 1, 4); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("without a grant: %v", err)
		}
		small := opened(t, func(g *Grant) { g.Room = Room{10, 10, 14} })
		m.Use("factory", small)
		first, err := u.Reserve(t.Context(), 6, 2, 4)
		step, err2 := small.Reserve(Room{4, 1, 4}, 1) // another client's
		if err := errors.Join(err, err2); err != nil || small.left != (Room{0, 7, 4}) {
			t.Fatalf("%v, left %+v", err, small.left)
		}
		start, got := time.Now(), make(chan time.Duration)
		wait := func(bytes int64) {
			if _, err := u.Reserve(t.Context(), bytes, 2, 1); err != nil {
				t.Error(err)
			}
			got <- time.Since(start)
		}
		go wait(4)
		go wait(6)
		for i, release := range []func(){func() { step.Release(); m.Wake() }, first.Release} {
			time.Sleep(time.Second)
			release()
			if d := <-got; d != time.Duration(i+1)*time.Second {
				t.Errorf("room that came back: after %v", d)
			}
		}
		go wait(6)
		time.Sleep(grantLife)
		big := opened(t, func(*Grant) {})
		m.Use("factory", big)
		m.Wake()
		if d := <-got; d != grantLife+2*time.Second || big.left != most[Ordinary].less(Room{6, 2, 3}) || small.left != (Room{0, 6, 8}) {
			t.Errorf("a renewal: after %v, left %+v and %+v", d, big.left, small.left)
		}
		big.short = func(*Account, Room) bool { return false }
		if _, err := u.Reserve(t.Context(), 1<<30, 1, 1); !errors.Is(err, ErrTooLarge) {
			t.Errorf("more than a grant has beside its renewal: %v", err)
		}
		held, _ := big.Reserve(big.left, 0)
		big.short = func(*Account, Room) bool { held.Release(); m.Wake(); return true } // after the refusal, before the wait
		go wait(1)
		<-got
	})
}

func TestAnUploadIsChargedToItsReservation(t *testing.T) {
	w := newWorld(t)
	w.answer = func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(503) }
	m, grant := &Meter{}, opened(t, func(*Grant) {})
	m.Use("factory", grant)
	r, err := Uploads{w.Transport, m, "factory"}.Reserve(t.Context(), 8, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	m.Use("factory", nil) // the grant is replaced meanwhile
	for i := range 3 {
		if a, err := r.Send(t.Context(), storage.Request{Create: true, Key: "a/x", MediaType: "x/y", Body: []byte("body")}); (err == nil) != (i < 2) || err == nil && a.Status != 503 {
			t.Errorf("send %d: %+v, %v", i, a, err)
		}
	}
	if _, _, _, err := w.send(t, "litestream", put("db/1/x", 1)); err != nil || len(w.records) != 3 || len(w.charged) != 1 {
		t.Errorf("%v, recorded %v, charged elsewhere %v", err, w.records, w.charged)
	}
	if r.Release(); grant.left != most[Ordinary].less(Room{8, 2, 2}) {
		t.Errorf("left %+v", grant.left)
	}
}

// A grant that ends between two rounds holds the next one until the renewal.
func TestAnUploadGoesOnAfterARenewal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start, m := time.Now(), &Meter{}
		var puts []time.Duration
		tr := New(Transport{Storage: &url.URL{Scheme: "http", Host: "r2"}, Bucket: "b", Clients: map[string]Client{"factory": {Prefix: "a/"}}, Charge: m.Charge, Done: func(Record) {}}, &http.Transport{})
		tr.http.Transport = wire(func(r *http.Request) (*http.Response, error) {
			if r.Method == "PUT" {
				puts = append(puts, time.Since(start))
			}
			return &http.Response{StatusCode: map[bool]int{true: 200, false: 503}[len(puts) > storage.Sends], ContentLength: -1, Body: io.NopCloser(strings.NewReader("body"))}, nil
		})
		m.Use("factory", opened(t, func(g *Grant) { g.Until = time.Now().Add(20 * time.Second) }))
		time.AfterFunc(5*time.Minute, func() { m.Use("factory", opened(t, func(*Grant) {})); m.Wake() })
		up := &artifacts.Uploads{Prefix: "a/", Grants: Uploads{tr, m, "factory"}, OnPause: func(string, error, time.Time) {}}
		if _, err := up.Put(t.Context(), "x/y", []byte("body"), func(context.Context) error { return nil }); err != nil || len(puts) != storage.Sends+1 || puts[storage.Sends] != 5*time.Minute {
			t.Errorf("%v, sent after %v", err, puts)
		}
	})
}
