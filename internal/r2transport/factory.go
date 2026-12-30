package r2transport

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/blac9216/PriFly/internal/storage"
)

// For is the transport as a client inside Factory uses it, with the function that repeats a request.
func (t *Transport) For(client string) storage.Transport { return inside{t, client} }

type inside struct {
	t      *Transport
	client string
}

func (i inside) Place(ctx context.Context) (func(), error) { return i.t.Place(ctx) }

func (i inside) Send(ctx context.Context, r storage.Request) (storage.Answer, error) {
	out, limit := Request{Method: "GET", Key: r.Key}, r.Limit
	if r.Create || r.On != "" {
		out.Method, out.Body, limit = "PUT", r.Body, Largest
		out.Header = http.Header{"Content-Type": {r.MediaType}, "If-Match": {r.On}}
		if r.Create {
			out.Header = http.Header{"Content-Type": {r.MediaType}, "If-None-Match": {"*"}}
		}
	}
	resp, err := i.t.Send(ctx, i.client, out)
	if errors.Is(err, ErrNoAnswer) {
		return storage.Answer{Err: err}, nil
	} else if err != nil {
		return storage.Answer{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1)) // one more, to see the end of one that just fits
	return storage.Answer{Status: resp.StatusCode, Tag: resp.Header.Get("ETag"), Body: body[:min(int64(len(body)), limit)], Err: err}, nil
}
