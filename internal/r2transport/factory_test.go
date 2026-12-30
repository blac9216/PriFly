package r2transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/storage"
)

func TestFactoryStoresAndReadsThroughTheTransport(t *testing.T) {
	w := newWorld(t)
	stored := ""
	w.answer = func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET":
			io.WriteString(rw, stored)
			rw.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond) // so that its end comes later
		case r.Header.Get("If-Match") == `"t"` && r.Header.Get("If-None-Match") == "" && r.Header.Get("Content-Type") == "x/y":
			stored = w.bodies[len(w.bodies)-1]
			rw.Header().Set("ETag", `"u"`)
		case r.Header.Get("If-None-Match") != "*" || r.Header.Get("Content-Type") != "x/y" || stored != "":
			rw.WriteHeader(412)
			io.WriteString(rw, "<Code>PreconditionFailed</Code>")
		default:
			stored = w.bodies[len(w.bodies)-1]
		}
	}
	f := w.For("factory")
	for range 2 { // the second time it is there already
		if err := storage.Create(t.Context(), f, "a/x", "x/y", []byte("body"), 1); err != nil || stored != "body" {
			t.Fatalf("%v, stored %q", err, stored)
		}
	}
	if err := storage.Create(t.Context(), f, "a/x", "x/y", []byte("bod"), 1); !errors.Is(err, storage.ErrOtherBytes) || slices.ContainsFunc(w.records, func(r Record) bool { return r.Err != nil }) {
		t.Errorf("a longer object is there: %v, recorded %+v", err, w.records)
	}
	for limit, want := range map[int64]string{2: "bo", 4: "body", 9: "body"} {
		a, err := f.Send(t.Context(), storage.Request{Key: "a/x", Limit: limit})
		if last := w.records[len(w.records)-1]; err != nil || a.Err != nil || a.Status != 200 || string(a.Body) != want || (last.Err == nil) != (limit >= 4) {
			t.Errorf("limit %d: %+v, %v, recorded %+v", limit, a, err, last)
		}
	}
	for on, want := range map[string]error{`"t"`: nil, `"x"`: storage.ErrLost} {
		tag, err := (&storage.Update{Key: "a/x", MediaType: "x/y", Body: []byte("new"), On: on}).Round(t.Context(), f)
		if !errors.Is(err, want) || (tag == `"u"`) != (want == nil) {
			t.Errorf("on %s: %q, %v", on, tag, err)
		}
	}
	for _, cut := range []bool{false, true} { // no answer, and half of one
		w.answer = func(rw http.ResponseWriter, _ *http.Request) {
			if cut {
				rw.(http.Flusher).Flush()
			}
			panic(http.ErrAbortHandler)
		}
		if a, err := f.Send(t.Context(), storage.Request{Key: "a/x", Limit: 9}); err != nil || a.Err == nil {
			t.Errorf("an answer that breaks off: %+v, %v", a, err)
		}
	}
	w.full = errors.New("no room")
	if _, err := f.Send(t.Context(), storage.Request{Key: "a/x", Limit: 9}); !errors.Is(err, w.full) {
		t.Errorf("no room: %v", err)
	}
	if _, err := f.Place(t.Context()); err != nil || len(w.free) != 1 {
		t.Errorf("%v, %d places taken", err, len(w.free))
	}
	_, err := f.Place(t.Context())
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	_, err2 := f.Send(gone, storage.Request{Key: "a/x", Limit: 9})
	if _, err3 := f.Place(gone); err != nil || !errors.Is(err2, context.Canceled) || !errors.Is(err3, context.Canceled) {
		t.Errorf("for a caller who has left: %v, %v, %v", err, err2, err3)
	}
}
