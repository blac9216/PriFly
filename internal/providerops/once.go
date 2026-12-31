package providerops

import (
	"net/http"
	"time"
)

// Client is what a profile sends with. Go's own repeats some requests by itself: on a connection that the other side has
// closed meanwhile, over HTTP/2, and after a redirect. This one sends each once, on a connection of its own.
func Client(timeout time.Duration) *http.Client {
	via := &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, Protocols: new(http.Protocols)}
	via.Protocols.SetHTTP1(true)
	return &http.Client{Timeout: timeout, Transport: via, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
