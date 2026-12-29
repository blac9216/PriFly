package r2transport

import "net/http"

// connection is the client that requests go out with, over via, which must be new. An answer is passed on as it came. It
// speaks HTTP/1.1 only, because over HTTP/2 net/http can repeat an empty write by itself, uncharged. Over HTTP/1.1 it still
// repeats a read whose reused connection broke, unless the read has a body that it can't get again: the sender sees to that.
func connection(via *http.Transport) *http.Client {
	via.DisableCompression, via.Protocols = true, new(http.Protocols)
	via.Protocols.SetHTTP1(true)
	return &http.Client{Transport: via, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
