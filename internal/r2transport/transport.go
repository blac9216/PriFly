package r2transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Transport sends admitted requests to one bucket.
type Transport struct {
	Storage *url.URL // where the bucket is
	Bucket  string
	Region  string
	Key     Key
	Clients map[string]Client
	// Charge is asked before each send, with the whole length of a write's body. Its error means that nothing was sent.
	// What it returns is told once how the request ended, also if Send panics.
	Charge func(client string, r Request) (ended func(Record), err error)
	Done   func(Record)
	// Whoever sends a write waits for one of these first, and holds it until its answer is there.
	Places

	http *http.Client
}

// New completes t, and takes via over, which must be new.
func New(t Transport, via *http.Transport) *Transport {
	t.http = connection(via)
	t.Places = NewPlaces()
	return &t
}

// ErrNoAnswer says that a request was sent, and that what came of it is not known.
var ErrNoAnswer = errors.New("the storage did not answer")

// Send sends r once, for a client that is known to be client. Only an error that wraps ErrNoAnswer says that r was sent,
// or may have been. After any other, nothing was. The answer's body must be read to its end or closed. Then Done is told.
// A panic inside Send is an error too, so that no place stays taken when somebody above goes on.
func (t *Transport) Send(ctx context.Context, client string, r Request) (resp *http.Response, err error) {
	if err := allowed(t.Clients, client, r); err != nil {
		return nil, err
	}
	sent := false // or it may be
	leave, err := t.Enter(r.Method == "PUT")
	if err != nil {
		return nil, err
	}
	end := func(error) { leave() }
	caught := func() {
		if p := recover(); p != nil {
			resp, err = nil, fmt.Errorf("the send panicked: %v", p)
			if sent {
				err = fmt.Errorf("%w: %w", ErrNoAnswer, err)
			}
			end(err)
		}
	}
	defer caught() // twice, because Done can panic as well when the first tells it
	defer caught()
	var ended func(Record)
	if err = ctx.Err(); err == nil { // nobody is charged for a caller who has left
		ended, err = t.Charge(client, r)
	}
	if err != nil {
		leave()
		return nil, err
	}
	end = func(err error) { leave(); ended(Record{Err: err}) }
	ctx, cancel := context.WithCancelCause(ctx)
	timer := time.AfterFunc(stall, func() { cancel(errors.New("no progress for 60 s")) })
	out := r.at(*t.Storage, t.Bucket).WithContext(ctx)
	// A body that can't be got again keeps net/http from sending a read a second time by itself, uncharged. An empty
	// write has none, or it would be sent in chunks, with no length.
	if r.Method == "PUT" && len(r.Body) == 0 {
		out.Body = http.NoBody
	} else {
		out.Body = struct {
			io.Reader
			io.Closer
		}{&watched{bytes.NewReader(r.Body), timer}, http.NoBody}
	}
	sign(out, hexSum(r.Body), t.Key, t.Region, time.Now())
	rec := Record{Client: client, Method: r.Method, Key: r.Key, Sent: int64(len(r.Body))}
	start := time.Now()
	sent, end = true, func(err error) {
		end = func(error) {} // so that Done is told once, also if it panics
		timer.Stop()
		if cause := context.Cause(ctx); err != nil && cause != nil {
			err = cause
		}
		rec.Took, rec.Err = time.Since(start), err
		cancel(nil)
		leave()
		ended(rec)
		t.Done(rec)
	}
	resp, err = t.http.Do(out)
	if err == nil {
		timer.Reset(stall) // the head of an answer is progress too
		rec.Status, rec.ETag, rec.ID = resp.StatusCode, resp.Header.Get("Etag"), resp.Header.Get("X-Amz-Request-Id")
		if resp.ContentLength > Largest {
			resp.Body.Close()
			err = errors.New("the answer is over the limit")
		}
	}
	if err != nil {
		end(err)
		return nil, fmt.Errorf("%w: %w", ErrNoAnswer, rec.Err)
	}
	resp.Body = &answer{watched: watched{Reader: resp.Body, timer: timer}, body: resp.Body, rec: &rec, end: end}
	return resp, nil
}
