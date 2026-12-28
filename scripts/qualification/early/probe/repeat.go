package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"time"
)

// The probe sends its own storage requests again after a temporary failure (persistence-and-durability.md, "Repeating a
// storage request"; the bounds are P4's). A send counts from its start: the next one starts repeatAfter later, plus up
// to repeatJitter, and none starts more than repeatWindow after the first.
var (
	repeatAfter  = []time.Duration{1100 * time.Millisecond, 2200 * time.Millisecond, 4400 * time.Millisecond}
	repeatJitter = 500 * time.Millisecond
	repeatWindow = 10 * time.Second
)

// answer is what one request got back: an HTTP answer with its whole body, or err.
type answer struct {
	code    int
	refused bool // by the probe's own gateway, which sent nothing
	etag    string
	body    []byte
	err     error
}

// temporary reports whether the same request may succeed later, and whether it was applied is unknown.
func (a answer) temporary() bool {
	return a.err != nil || !a.refused && (a.code == http.StatusRequestTimeout || a.code == http.StatusTooManyRequests || a.code >= 500)
}

func (a answer) failure(what string) error {
	return fmt.Errorf("%s: status %d %v", what, a.code, a.err)
}

// do sends one request, once.
func (o objects) do(method, key string, body []byte, hdr map[string]string) (a answer) {
	req := o.request(method, key, body)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := gatewayClient.Do(req)
	if err != nil {
		return answer{err: err}
	}
	defer resp.Body.Close()
	a = answer{code: resp.StatusCode, refused: resp.Header.Get(refusedHeader) != "", etag: resp.Header.Get("ETag")}
	a.body, a.err = io.ReadAll(io.LimitReader(resp.Body, maxObject+1))
	return a
}

// repeat calls send until it returns an answer that is not temporary, or no send is left, and returns the last answer.
func repeat(what string, send func(n int) answer) answer {
	first := time.Now()
	for n := 0; ; n++ {
		start := time.Now()
		a := send(n)
		if !a.temporary() {
			return a
		}
		fmt.Fprintln(os.Stderr, a.failure(fmt.Sprintf("send %d of %s", n+1, what)))
		if n == len(repeatAfter) {
			return a
		}
		next := start.Add(repeatAfter[n] + rand.N(repeatJitter))
		if last := first.Add(repeatWindow); next.After(last) || time.Now().After(last) {
			return a
		}
		time.Sleep(time.Until(next))
	}
}

func (o objects) get(key string) (body []byte, etag string, err error) {
	what := "GET " + key
	a := repeat(what, func(int) answer { return o.do(http.MethodGet, key, nil, nil) })
	if a.err != nil || a.code != http.StatusOK {
		err = a.failure(what)
	}
	return a.body, a.etag, err
}

// create makes key hold body, never over another object, and returns nil only once a read-back has given exactly those
// bytes. An object that is there already counts if it holds them, whoever sent it.
func (o objects) create(key string, body []byte, kind string) error {
	what := "create " + key
	a := repeat(what, func(int) answer {
		return o.do(http.MethodPut, key, body, map[string]string{"If-None-Match": "*", "Content-Type": kind})
	})
	var back []byte
	switch {
	case a.temporary(): // no send is left, but one may have arrived: look once
		b := o.do(http.MethodGet, key, nil, nil)
		if b.err != nil || b.code != http.StatusOK {
			return a.failure(what)
		}
		back = b.body
	case a.code == http.StatusOK || a.code == http.StatusPreconditionFailed:
		var err error
		if back, _, err = o.get(key); err != nil {
			return err
		}
	default:
		return a.failure(what)
	}
	if !bytes.Equal(back, body) {
		return fmt.Errorf("%s: read-back differs from the upload", what)
	}
	return nil
}

// errUnsettled is an update whose outcome this step can't tell. It may have been applied, even if the record now holds
// something else, because a successor may have built on it.
var errUnsettled = errors.New("the update's outcome is unknown")

// replace makes the one conditional update of key from the object with etag to body. Once a send's fate is unknown it
// reads the object before it sends again, and once after the last send: its own bytes settle it, and only the unchanged
// etag allows another send of the same bytes.
func (o objects) replace(key string, body []byte, etag string) error {
	what, unknown, won := "update "+key, false, false
	last := time.Now().Add(repeatWindow)
	done := func(a answer) bool { return a.err == nil && a.code == http.StatusOK && bytes.Equal(a.body, body) }
	a := repeat(what, func(int) answer {
		if unknown {
			now := o.do(http.MethodGet, key, nil, nil)
			if now.temporary() || done(now) || now.code != http.StatusOK || now.etag != etag || time.Now().After(last) {
				return now
			}
		}
		a := o.do(http.MethodPut, key, body, map[string]string{"If-Match": etag, "Content-Type": "application/json"})
		unknown, won = unknown || a.temporary(), a.err == nil && a.code == http.StatusOK
		return a
	})
	switch {
	case won || done(a):
		return nil
	case !unknown: // its only send was answered, so it was not applied
		return a.failure(what)
	}
	if done(o.do(http.MethodGet, key, nil, nil)) {
		return nil
	}
	return fmt.Errorf("%w: %w", errUnsettled, a.failure(what))
}
