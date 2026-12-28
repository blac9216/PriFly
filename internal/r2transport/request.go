// Package r2transport holds the rules of the transport between Factory and its storage: how a request is signed, whose
// signature counts, and which few kinds of S3 request a known client may send (persistence-and-durability.md, "Bounded
// transport permits").
package r2transport

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Largest is the most bytes of one object, or of one answer (P12b).
const Largest = 128 << 20

// Client is one user of the transport. It reaches only objects whose key starts with its prefix.
type Client struct {
	Secret Secret
	Prefix string
}

// Request is one request to the storage. A listing has no Key, and its Query says what to list.
type Request struct {
	Method, Key string
	Query       url.Values
	Header      http.Header
	Body        []byte
}

// ErrNotAllowed says that a request is not one that the transport sends.
var ErrNotAllowed = errors.New("the storage transport doesn't send this")

var (
	// passed are the headers of a request that are sent on.
	passed = []string{"Cache-Control", "Content-Disposition", "Content-Encoding", "Content-Md5", "Content-Type", "If-Match", "If-None-Match", "Range", "X-Amz-Meta-Litestream-Timestamp"}
	// own are the headers that a client's signature needs. The transport makes its own.
	own     = []string{"X-Amz-Content-Sha256", "X-Amz-Date"}
	listing = []string{"continuation-token", "delimiter", "encoding-type", "fetch-owner", "list-type", "max-keys", "prefix", "start-after", "x-id"}
	object  = map[string]string{"GET": "GetObject", "HEAD": "HeadObject", "PUT": "PutObject"}
)

// allowed says why r is not one of the requests that this client may send.
func allowed(clients map[string]Client, client string, r Request) error {
	no := func(what string) error { return fmt.Errorf("%w: %s", ErrNotAllowed, what) }
	c, known := clients[client]
	name := object[r.Method]
	switch {
	case !known || c.Prefix == "":
		return no("an unknown client")
	case name == "":
		return no("method")
	case r.Method != "PUT" && len(r.Body) > 0:
		return no("a read with a body")
	case len(r.Body) > Largest:
		return no("a body over the limit")
	}
	for h, v := range r.Header {
		if len(v) != 1 || h != http.CanonicalHeaderKey(h) || (strings.HasPrefix(h, "X-Amz-") || strings.HasPrefix(h, "If-")) && !slices.Contains(passed, h) && !slices.Contains(own, h) {
			return no("header " + h)
		}
		if slices.Contains(passed, h) && strings.TrimSpace(v[0]) == "" {
			return no("a blank " + h) // a condition that got lost would leave a write without one
		}
	}
	for k, v := range r.Query {
		if len(v) != 1 || r.Key == "" && !slices.Contains(listing, k) || r.Key != "" && (k != "x-id" || v[0] != name) {
			return no("query " + k)
		}
	}
	if r.Key == "" && (r.Method != "GET" || r.Query.Get("list-type") != "2" || !strings.HasPrefix(r.Query.Get("prefix"), c.Prefix)) {
		return no("a request to the bucket that doesn't list below the client's prefix")
	}
	if r.Key != "" && !strings.HasPrefix(r.Key, c.Prefix) || slices.ContainsFunc(strings.Split(r.Key, "/"), func(s string) bool { return s == "." || s == ".." }) {
		return no("an object outside the client's prefix")
	}
	return nil
}

// at returns r as it is sent to a bucket of this storage, with the headers that are passed on, and still without its
// body and signature.
func (r Request) at(storage url.URL, bucket string) *http.Request {
	storage.Path = strings.TrimSuffix(storage.Path, "/") + "/" + bucket
	if r.Key != "" {
		storage.Path += "/" + r.Key
	}
	storage.RawPath, storage.RawQuery = canonicalPath(storage.Path), canonicalQuery(r.Query)
	out := &http.Request{Method: r.Method, URL: &storage, Header: http.Header{}, ContentLength: int64(len(r.Body))}
	for _, h := range passed {
		if v := r.Header.Values(h); len(v) > 0 {
			out.Header[h] = v
		}
	}
	return out
}
