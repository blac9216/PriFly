package r2transport

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// answered are the headers of an answer that a client gets.
var answered = []string{"Accept-Ranges", "Cache-Control", "Content-Encoding", "Content-Length", "Content-Range", "Content-Type", "Date", "Etag", "Last-Modified", "Retry-After", "X-Amz-Meta-Litestream-Timestamp", "X-Amz-Request-Id"}

// errUnsure doesn't say which of the two it was. Whether to send again is the client's to decide: the first write may have
// been stored, and a second one without a condition replaces it.
var errUnsure = errors.New("not sent, or not answered")

// ServeHTTP is the way for a client that speaks S3 itself, which is Litestream. It signs with its own secret, which opens
// nothing but this transport.
func (t *Transport) ServeHTTP(w http.ResponseWriter, in *http.Request) {
	query, err := url.ParseQuery(in.URL.RawQuery)
	key, bucket := strings.CutPrefix(in.URL.Path, "/"+t.Bucket+"/")
	if err != nil || !bucket && in.URL.Path != "/"+t.Bucket {
		refuse(w, http.StatusForbidden, "AccessDenied", ErrNotAllowed)
		return
	}
	if !bucket {
		key = ""
	}
	client, digest, err := authenticate(in, query, t.Clients, t.Region, time.Now())
	if err != nil {
		refuse(w, http.StatusForbidden, "SignatureDoesNotMatch", err)
		return
	}
	r := Request{Method: in.Method, Key: key, Query: query, Header: in.Header}
	if err = allowed(t.Clients, client, r); err == nil && (in.ContentLength < 0 || in.ContentLength > Largest || in.Method != "PUT" && in.ContentLength > 0) {
		err = fmt.Errorf("%w: a body of unknown length, or over the limit", ErrNotAllowed)
	}
	if err != nil {
		refuse(w, http.StatusForbidden, "AccessDenied", err)
		return
	}
	if r.Body, err = io.ReadAll(in.Body); err != nil || hexSum(r.Body) != digest {
		refuse(w, http.StatusBadRequest, "XAmzContentSHA256Mismatch", errors.New("the body is not the one that was signed"))
		return
	}
	if in.Method == "PUT" {
		leave, err := t.Place(in.Context()) // its body has been read, so this ends when the client goes away
		if err != nil {
			refuse(w, http.StatusServiceUnavailable, "SlowDown", errUnsure)
			return
		}
		defer leave()
	}
	resp, err := t.Send(in.Context(), client, r)
	if err != nil {
		refuse(w, http.StatusServiceUnavailable, "SlowDown", errUnsure)
		return
	}
	defer resp.Body.Close()
	for _, h := range answered {
		w.Header()[h] = resp.Header.Values(h) // none at all, too, or net/http would make up a Content-Type
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		panic(http.ErrAbortHandler) // the client must not take what it has for the whole
	}
}

func refuse(w http.ResponseWriter, status int, code string, why error) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<Error><Code>%s</Code><Message>", code)
	xml.EscapeText(w, []byte(why.Error())) // it can repeat a name that the client chose
	io.WriteString(w, "</Message></Error>")
}
