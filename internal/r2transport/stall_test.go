package r2transport

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// drip gives one byte every 40 s, and after its last one nothing until ctx ends.
type drip struct {
	ctx  context.Context
	left int
}

func (d *drip) Read(p []byte) (int, error) {
	if d.left--; d.left < 0 {
		<-d.ctx.Done()
		return 0, d.ctx.Err()
	}
	return slow{d.ctx}.Read(p)
}

func TestASendEndsAfter60SecondsWithoutProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var took []time.Duration
		w := New(Transport{Storage: &url.URL{Scheme: "http", Host: "r2"}, Bucket: "b", Clients: map[string]Client{"f": {Prefix: "a/"}},
			Charge: func(string, Request) (func(Record), error) { return func(Record) {}, nil }, Done: func(r Record) {
				if took = append(took, r.Took); r.Err == nil || !strings.Contains(r.Err.Error(), "no progress") {
					t.Errorf("recorded %+v", r)
				}
			}}, &http.Transport{})
		w.http.Transport = wire(func(r *http.Request) (*http.Response, error) {
			if r.Method == "PUT" { // it takes the body slowly, and never answers
				for p := make([]byte, 1); ; time.Sleep(40 * time.Second) {
					if _, err := r.Body.Read(p); err != nil {
						break
					}
				}
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			if r.Method == "HEAD" { // nothing at all
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(&drip{r.Context(), 3})}, nil
		})
		if _, err := w.Send(t.Context(), "f", Request{Method: "PUT", Key: "a/x", Body: []byte("abc")}); err == nil {
			t.Error("a write that hangs has an answer")
		}
		resp, err := w.Send(t.Context(), "f", Request{Method: "GET", Key: "a/x"})
		if err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(resp.Body); string(b) != "xxx" || err == nil {
			t.Errorf("read %q, %v", b, err)
		}
		if _, err := w.Send(t.Context(), "f", Request{Method: "HEAD", Key: "a/x"}); err == nil {
			t.Error("a read that hangs has an answer")
		}
		if !slices.Equal(took, []time.Duration{140 * time.Second, 180 * time.Second, 60 * time.Second}) {
			t.Errorf("they took %v", took)
		}
	})
}
